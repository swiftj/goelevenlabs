package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

const (
	dubDir      = "dubs"
	dubLimit    = 1 << 30 // API documents up to 1 GB per file
	dubMaxLangs = 10
	dubMaxWait  = 60 * time.Second
)

// dubPollEvery is how often status polls while waiting (a var so tests can shorten it).
var dubPollEvery = 5 * time.Second

type dubIn struct {
	Action string `json:"action" jsonschema:"start | status | download | list | delete"`

	// start
	File                string   `json:"file,omitempty" jsonschema:"start: local audio/video file"`
	SourceURL           string   `json:"source_url,omitempty" jsonschema:"start: public URL of the media instead of file (e.g. YouTube)"`
	TargetLangs         []string `json:"target_langs,omitempty" jsonschema:"start: ISO-639 codes to dub into, e.g. [\"es\",\"fr\"]; one billed dub per language"`
	SourceLang          string   `json:"source_lang,omitempty" jsonschema:"start: source language code; default auto-detect"`
	Name                string   `json:"name,omitempty" jsonschema:"start: project name"`
	NumSpeakers         int      `json:"num_speakers,omitempty" jsonschema:"start: speakers, 0 = auto-detect"`
	StartSec            *int     `json:"start_sec,omitempty" jsonschema:"start: dub only from this second"`
	EndSec              *int     `json:"end_sec,omitempty" jsonschema:"start: dub only up to this second"`
	Watermark           bool     `json:"watermark,omitempty" jsonschema:"start: watermark the output video"`
	HighestResolution   bool     `json:"highest_resolution,omitempty" jsonschema:"start: keep the highest video resolution"`
	DropBackgroundAudio bool     `json:"drop_background_audio,omitempty" jsonschema:"start: drop music/ambience (speeches, monologues)"`
	DisableVoiceCloning bool     `json:"disable_voice_cloning,omitempty" jsonschema:"start: use similar library voices instead of cloning the speakers"`

	// status / download / delete
	DubbingID string   `json:"dubbing_id,omitempty"`
	WaitSec   int      `json:"wait_sec,omitempty" jsonschema:"status: wait up to this many seconds (max 60) for the dub to finish"`
	Languages []string `json:"languages,omitempty" jsonschema:"download: languages to fetch; default all of the dub's targets"`
	NoSRT     bool     `json:"no_srt,omitempty" jsonschema:"download: skip the .srt subtitles"`
	Filename  string   `json:"filename,omitempty" jsonschema:"download: base file name"`
	OutputDir string   `json:"output_dir,omitempty"`

	// list
	Status   string `json:"status,omitempty" jsonschema:"list: filter dubbing | dubbed | failed"`
	PageSize int    `json:"page_size,omitempty" jsonschema:"list: default 20, max 200"`
	Cursor   string `json:"cursor,omitempty" jsonschema:"list: next_cursor from a previous list"`

	Confirm bool `json:"confirm,omitempty" jsonschema:"start: required to spend credits; delete: required to delete"`
}

type dubRow struct {
	DubbingID       string   `json:"dubbing_id"`
	Name            string   `json:"name,omitempty"`
	Status          string   `json:"status"`
	SourceLanguage  string   `json:"source_language,omitempty"`
	TargetLanguages []string `json:"target_languages,omitempty"`
	Seconds         float64  `json:"seconds,omitempty"`
	ContentType     string   `json:"content_type,omitempty"`
	CreatedAt       string   `json:"created_at,omitempty"`
	Error           string   `json:"error,omitempty"`
}

type dubStarted struct {
	Language    string  `json:"language"`
	DubbingID   string  `json:"dubbing_id,omitempty"`
	ExpectedSec float64 `json:"expected_sec,omitempty" jsonschema:"expected processing time"`
	Error       string  `json:"error,omitempty"`
}

type dubFile struct {
	Language string `json:"language"`
	File     string `json:"file,omitempty"`
	SRT      string `json:"srt,omitempty"`
	Error    string `json:"error,omitempty"`
}

type dubOut struct {
	Status  string       `json:"status"`
	Source  string       `json:"source,omitempty"`
	Size    string       `json:"size,omitempty"`
	Seconds float64      `json:"seconds,omitempty" jsonschema:"source duration, when known"`
	Started []dubStarted `json:"started,omitempty"`
	Dub     *dubRow      `json:"dub,omitempty"`
	Files   []dubFile    `json:"files,omitempty"`
	Dubs    []dubRow     `json:"dubs,omitempty"`
	Next    string       `json:"next_cursor,omitempty"`
	Note    string       `json:"note,omitempty"`
	Langs   []string     `json:"target_langs,omitempty"`
}

func dubRowOf(d *eleven.Dub) *dubRow {
	r := &dubRow{DubbingID: d.DubbingID, Name: d.Name, Status: d.Status, TargetLanguages: d.TargetLanguages, CreatedAt: d.CreatedAt}
	if d.SourceLanguage != nil {
		r.SourceLanguage = *d.SourceLanguage
	}
	if d.MediaMetadata != nil {
		r.Seconds = r2(d.MediaMetadata.Duration)
		r.ContentType = d.MediaMetadata.ContentType
	}
	if d.Error != nil {
		r.Error = *d.Error
	}
	return r
}

// dubLangs normalises, de-duplicates and bounds a language list.
func dubLangs(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, l := range in {
		l = strings.TrimSpace(l)
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		seen[strings.ToLower(l)] = true
		out = append(out, l)
	}
	if len(out) > dubMaxLangs {
		return nil, fmt.Errorf("at most %d target languages per call", dubMaxLangs)
	}
	return out, nil
}

func (a *App) dub(ctx context.Context, in dubIn) (*dubOut, error) {
	switch in.Action {
	case "start":
		return a.dubStart(ctx, in)
	case "status":
		return a.dubStatus(ctx, in)
	case "download":
		return a.dubDownload(ctx, in)
	case "list":
		return a.dubList(ctx, in)
	case "delete":
		return a.dubDelete(ctx, in)
	}
	return nil, fmt.Errorf("action must be start, status, download, list or delete, got %q", in.Action)
}

func (a *App) dubStart(ctx context.Context, in dubIn) (*dubOut, error) {
	langs, err := dubLangs(in.TargetLangs)
	if err != nil {
		return nil, err
	}
	if len(langs) == 0 {
		return nil, errors.New("target_langs is required, e.g. [\"es\"]")
	}
	base := eleven.DubRequest{SourceURL: strings.TrimSpace(in.SourceURL), SourceLang: in.SourceLang, Name: in.Name,
		NumSpeakers: in.NumSpeakers, Watermark: in.Watermark, HighestResolution: in.HighestResolution,
		DropBackgroundAudio: in.DropBackgroundAudio, DisableVoiceCloning: in.DisableVoiceCloning,
		StartTime: in.StartSec, EndTime: in.EndSec}
	out := &dubOut{Langs: langs}
	if strings.TrimSpace(in.File) != "" {
		if base.SourceURL != "" {
			return nil, errors.New("give file or source_url, not both")
		}
		abs, size, err := eleven.CheckUpload(config.ExpandHome(in.File), dubLimit, trMediaExts...)
		if err != nil {
			return nil, err
		}
		base.File = abs
		out.Source = abs
		out.Size = fmt.Sprintf("%.1f MB", float64(size)/1e6)
		if secs, ok := audioSeconds(abs); ok {
			out.Seconds = r2(secs)
		}
		if base.Name == "" {
			base.Name = trBase(abs)
		}
	} else {
		out.Source = base.SourceURL
	}
	for _, l := range langs { // validate everything before spending anything
		r := base
		r.TargetLang = l
		if _, err := r.Fields(); err != nil {
			return nil, err
		}
	}
	if !in.Confirm {
		dur := "unknown duration"
		if out.Seconds > 0 {
			dur = trClock(out.Seconds)
		}
		span := ""
		if in.StartSec != nil || in.EndSec != nil {
			span = " (only the requested start/end span)"
		}
		out.Status = "needs_confirm"
		out.Note = fmt.Sprintf("Dubbing is billed per minute of source%s for EACH target language: %d dub(s) [%s] of %s (%s). Nothing was sent. Call again with confirm:true to start.",
			span, len(langs), strings.Join(langs, ", "), def(out.Size, "remote URL"), dur)
		return out, nil
	}
	failed := 0
	for _, l := range langs {
		r := base
		r.TargetLang = l
		s := dubStarted{Language: l}
		res, err := a.Client.StartDub(ctx, r)
		if err != nil {
			s.Error = err.Error()
			failed++
		} else {
			s.DubbingID, s.ExpectedSec = res.DubbingID, r2(res.ExpectedDurationSec)
		}
		out.Started = append(out.Started, s)
		if ctx.Err() != nil {
			break
		}
	}
	switch {
	case failed == 0:
		out.Status = "started"
	case failed == len(out.Started):
		out.Status = "failed"
		out.Note = "No dub started; see each language's error. A timeout may still have started (and billed) a dub: check action:list before retrying."
		return out, nil
	default:
		out.Status = "partly_started"
	}
	out.Note = "Dubbing runs in the background. Check with action:status (wait_sec up to 60), then action:download with each dubbing_id."
	return out, nil
}

func dubDone(s string) bool { return s == "dubbed" || s == "failed" }

// dubLangTag makes a language code safe for a file name ("pt-BR" stays "pt-BR").
func dubLangTag(l string) string {
	t := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, strings.TrimSpace(l))
	return def(t, "lang")
}

func (a *App) dubStatus(ctx context.Context, in dubIn) (*dubOut, error) {
	d, err := a.Client.GetDub(ctx, in.DubbingID)
	if err != nil {
		return nil, err
	}
	wait := min(time.Duration(max(in.WaitSec, 0))*time.Second, dubMaxWait)
	deadline := time.Now().Add(wait)
	for !dubDone(d.Status) && !time.Now().Add(dubPollEvery).After(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(dubPollEvery):
		}
		if d, err = a.Client.GetDub(ctx, in.DubbingID); err != nil {
			return nil, err
		}
	}
	out := &dubOut{Status: d.Status, Dub: dubRowOf(d)}
	switch d.Status {
	case "dubbed":
		out.Note = "Ready: call action:download to save the dubbed file(s) and subtitles."
	case "failed":
		out.Note = "The dub failed" + func() string {
			if d.Error != nil && *d.Error != "" {
				return ": " + *d.Error
			}
			return "."
		}()
	default:
		out.Note = "Still processing; check again later."
	}
	return out, nil
}

func (a *App) dubPath(outDir, name, ext string) string {
	d := filepath.Join(a.Cfg.OutputDir, dubDir)
	if outDir != "" {
		d = config.ExpandHome(outDir)
	}
	return filepath.Join(d, name+ext)
}

// dubSave streams one language's dub into a private temp file, picks the extension from
// its first bytes, then links it to the first free name (never overwriting, even when two
// downloads race).
func (a *App) dubSave(ctx context.Context, outDir, stem, id, lang string) (string, error) {
	dir := filepath.Dir(a.dubPath(outDir, stem, ""))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".dub-*.part")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = a.Client.StreamDub(ctx, id, lang, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	head := make([]byte, 512)
	if f, err := os.Open(tmp.Name()); err == nil {
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		f.Close()
	}
	ext := eleven.MediaExt(head)
	for i := 1; i < 1000; i++ {
		name := stem
		if i > 1 {
			name = fmt.Sprintf("%s_%d", stem, i)
		}
		p := filepath.Join(dir, name+ext)
		if err := os.Link(tmp.Name(), p); err == nil {
			return p, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free file name for %s in %s", stem, dir)
}

func (a *App) dubDownload(ctx context.Context, in dubIn) (*dubOut, error) {
	d, err := a.Client.GetDub(ctx, in.DubbingID)
	if err != nil {
		return nil, err
	}
	out := &dubOut{Status: d.Status, Dub: dubRowOf(d)}
	if d.Status != "dubbed" {
		out.Note = "Not ready (status " + d.Status + "); nothing downloaded. Use action:status with wait_sec to wait."
		return out, nil
	}
	langs, err := dubLangs(in.Languages)
	if err != nil {
		return nil, err
	}
	if len(langs) == 0 {
		langs = d.TargetLanguages
	}
	if len(langs) == 0 {
		return nil, errors.New("this dub lists no target languages; pass languages")
	}
	base := nameOr(in.Filename, nameOr(d.Name, "dub_"+d.DubbingID))
	errs := 0
	var firstErr error
	for _, l := range langs {
		f := dubFile{Language: l}
		p, err := a.dubSave(ctx, in.OutputDir, base+"_"+dubLangTag(l), d.DubbingID, l)
		if err == nil {
			f.File = p
		}
		if err != nil {
			f.Error = err.Error()
			errs++
			if firstErr == nil {
				firstErr = err
			}
		}
		if !in.NoSRT && f.File != "" {
			srt, err := a.Client.DubSRT(ctx, d.DubbingID, l)
			if err == nil {
				var p string
				p, err = hiWriteNew(filepath.Dir(f.File), strings.TrimSuffix(filepath.Base(f.File), filepath.Ext(f.File)), ".srt", []byte(srt))
				if err == nil {
					f.SRT = p
				}
			}
			if err != nil {
				f.Error = "subtitles: " + err.Error()
			}
		}
		out.Files = append(out.Files, f)
	}
	if errs == len(langs) {
		var ae *eleven.APIError
		if errors.As(firstErr, &ae) && ae.Status == http.StatusTooEarly {
			out.Status = "not_ready"
		}
		out.Note = "No files were downloaded; see errors."
	}
	return out, nil
}

func (a *App) dubList(ctx context.Context, in dubIn) (*dubOut, error) {
	ps := in.PageSize
	if ps <= 0 {
		ps = 20
	}
	p, err := a.Client.ListDubs(ctx, ps, in.Cursor, in.Status)
	if err != nil {
		return nil, err
	}
	out := &dubOut{Status: "ok", Dubs: []dubRow{}}
	for i := range p.Dubs {
		out.Dubs = append(out.Dubs, *dubRowOf(&p.Dubs[i]))
	}
	if p.HasMore && p.NextCursor != nil {
		out.Next = *p.NextCursor
	}
	return out, nil
}

func (a *App) dubDelete(ctx context.Context, in dubIn) (*dubOut, error) {
	d, err := a.Client.GetDub(ctx, in.DubbingID)
	if err != nil {
		return nil, err
	}
	out := &dubOut{Dub: dubRowOf(d)}
	if !in.Confirm {
		out.Status = "needs_confirm"
		out.Note = fmt.Sprintf("This permanently deletes the dubbing project %q (%s, languages %s) from your ElevenLabs account, including its dubbed media; it cannot be undone. Files already downloaded stay. Call again with confirm:true to delete.",
			d.Name, d.DubbingID, strings.Join(d.TargetLanguages, ", "))
		return out, nil
	}
	if err := a.Client.DeleteDub(ctx, d.DubbingID); err != nil {
		return nil, err
	}
	out.Status = "deleted"
	return out, nil
}

// addDubbingTools registers the dub tool.
func (a *App) addDubbingTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "dub", Description: "Dub a local audio/video file or public URL into other languages (ElevenLabs Dubbing). " +
		"action:start (billed per source minute per language; needs confirm:true, returns one dubbing_id per language), " +
		"status (wait_sec<=60), download (saves .mp3/.mp4 + .srt to the dubs folder), list, delete (confirm:true, permanent)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in dubIn) (*mcp.CallToolResult, *dubOut, error) {
			out, err := a.dub(ctx, in)
			return nil, out, err
		})
}
