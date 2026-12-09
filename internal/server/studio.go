package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

const (
	stDir          = "studio"
	stDocLimit     = 200 << 20 // local documents for a new project
	stTextMax      = 2 << 20   // podcast source text
	stPodcastModel = "eleven_multilingual_v2"
)

var (
	stDocExts  = []string{".txt", ".md", ".html", ".htm", ".epub", ".pdf", ".docx"}
	stTextExts = []string{".txt", ".md"}
)

type studioIn struct {
	Action string `json:"action" jsonschema:"list | get | create | podcast | convert | download | delete"`

	ProjectID  string `json:"project_id,omitempty" jsonschema:"Studio project id (get, convert, download, delete)"`
	ChapterID  string `json:"chapter_id,omitempty" jsonschema:"convert only this chapter"`
	SnapshotID string `json:"snapshot_id,omitempty" jsonschema:"download this snapshot instead of the latest"`

	Name         string `json:"name,omitempty" jsonschema:"create: project name"`
	FromDocument string `json:"from_document,omitempty" jsonschema:"create: local .txt .md .html .epub .pdf or .docx to import"`
	FromURL      string `json:"from_url,omitempty" jsonschema:"create/podcast: web page to import as the content"`
	Text         string `json:"text,omitempty" jsonschema:"podcast: source text"`
	TextFile     string `json:"text_file,omitempty" jsonschema:"podcast: local .txt/.md file as source text"`

	TitleVoice     string `json:"title_voice,omitempty" jsonschema:"create: default voice for titles (cast name, library voice name or voice_id)"`
	ParagraphVoice string `json:"paragraph_voice,omitempty" jsonschema:"create: default narrator voice for paragraphs (cast name, library voice name or voice_id)"`
	HostVoice      string `json:"host_voice,omitempty" jsonschema:"podcast: host voice (cast name, library voice name or voice_id)"`
	GuestVoice     string `json:"guest_voice,omitempty" jsonschema:"podcast: guest voice, conversation mode only"`
	Mode           string `json:"mode,omitempty" jsonschema:"podcast: conversation (host + guest, default) or bulletin (host monologue)"`
	Duration       string `json:"duration,omitempty" jsonschema:"podcast: short (<3 min), default (3-7 min) or long (>7 min)"`
	Instructions   string `json:"instructions,omitempty" jsonschema:"podcast: style/tone instructions"`
	Intro          string `json:"intro,omitempty" jsonschema:"podcast: text always spoken first"`
	Outro          string `json:"outro,omitempty" jsonschema:"podcast: text always spoken last"`

	Model               string `json:"model_id,omitempty" jsonschema:"TTS model, e.g. eleven_multilingual_v2 (podcast default) or eleven_v3"`
	QualityPreset       string `json:"quality_preset,omitempty" jsonschema:"standard (128 kbps), high (192 kbps), ultra or ultra_lossless; default: best on your plan"`
	Language            string `json:"language,omitempty" jsonschema:"two-letter ISO 639-1 code"`
	AutoConvert         bool   `json:"auto_convert,omitempty" jsonschema:"create: also convert the whole project to audio right away (billed)"`
	VolumeNormalization bool   `json:"volume_normalization,omitempty" jsonschema:"create: audiobook loudness (ACX-style) on download"`

	Format    string `json:"format,omitempty" jsonschema:"download: mp3 (whole project, default) or zip (one file per chapter)"`
	Filename  string `json:"filename,omitempty"`
	OutputDir string `json:"output_dir,omitempty"`
	Confirm   bool   `json:"confirm,omitempty" jsonschema:"required for create, podcast, convert (billed) and delete"`
}

type stChapter struct {
	ID                string   `json:"chapter_id"`
	Name              string   `json:"name"`
	State             string   `json:"state"`
	Progress          *float64 `json:"progress,omitempty"`
	Downloadable      bool     `json:"downloadable"`
	Unconverted       int      `json:"characters_unconverted,omitempty"`
	CreditsToConvert  *int     `json:"credits_to_convert,omitempty"`
	LastConversion    string   `json:"last_conversion,omitempty"`
	LastConversionErr string   `json:"last_error,omitempty"`
}

type stProject struct {
	ID             string      `json:"project_id"`
	Name           string      `json:"name"`
	State          string      `json:"state"`
	Created        string      `json:"created,omitempty"`
	LastConversion string      `json:"last_conversion,omitempty"`
	Downloadable   bool        `json:"downloadable"`
	Model          string      `json:"model_id,omitempty"`
	Quality        string      `json:"quality_preset,omitempty"`
	Creation       string      `json:"creation,omitempty" jsonschema:"status of an asynchronous creation, e.g. podcast generation"`
	Chapters       []stChapter `json:"chapters,omitempty"`
	LatestSnapshot string      `json:"latest_snapshot_id,omitempty"`
	Snapshots      int         `json:"snapshots,omitempty"`
}

type studioOut struct {
	Status   string      `json:"status"`
	Project  *stProject  `json:"project,omitempty"`
	Projects []stProject `json:"projects,omitempty"`
	File     string      `json:"file,omitempty"`
	MB       float64     `json:"mb,omitempty"`
	Snapshot string      `json:"snapshot_id,omitempty"`
	Note     string      `json:"note,omitempty"`
}

func stTime(u int64) string {
	if u <= 0 {
		return ""
	}
	return time.Unix(u, 0).Format("2006-01-02 15:04")
}

func stTimePtr(u *int64) string {
	if u == nil {
		return ""
	}
	return stTime(*u)
}

func stSummary(p *eleven.StudioProject) *stProject {
	s := &stProject{ID: p.ProjectID, Name: p.Name, State: p.State, Created: stTime(p.CreateDate),
		LastConversion: stTimePtr(p.LastConversionDate), Downloadable: p.CanBeDownloaded, Model: p.DefaultModelID, Quality: p.QualityPreset}
	if m := p.CreationMeta; m != nil && m.Status != "" && m.Status != "finished" {
		s.Creation = fmt.Sprintf("%s %s (%.0f%%)", m.Type, m.Status, stPct(m.CreationProgress))
	}
	for _, c := range p.Chapters {
		ch := stChapter{ID: c.ChapterID, Name: c.Name, State: c.State, Downloadable: c.CanBeDownloaded, LastConversion: stTimePtr(c.LastConversionDate)}
		if c.ConversionProgress != nil && c.State == "converting" {
			v := r2(stPct(*c.ConversionProgress))
			ch.Progress = &v
		}
		if c.LastConversionError != nil {
			ch.LastConversionErr = *c.LastConversionError
		}
		if st := c.Statistics; st != nil {
			ch.Unconverted = st.CharactersUnconverted
			ch.CreditsToConvert = st.CreditsNeededToConvert
		}
		s.Chapters = append(s.Chapters, ch)
	}
	return s
}

// stPct accepts progress as a 0-1 fraction or a 0-100 percentage.
func stPct(v float64) float64 {
	if v <= 1 {
		return v * 100
	}
	return v
}

// stPath returns a path under the studio folder that does not exist yet.
func (a *App) stPath(outDir, name, ext string) string {
	d := filepath.Join(a.Cfg.OutputDir, stDir)
	if outDir != "" {
		d = config.ExpandHome(outDir)
	}
	p := filepath.Join(d, name+ext)
	if _, err := os.Stat(p); err != nil {
		return p
	}
	base := name + "_" + time.Now().Format("150405")
	p = filepath.Join(d, base+ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); err != nil {
			return p
		}
		p = filepath.Join(d, fmt.Sprintf("%s_%d%s", base, i, ext))
	}
}

func stURL(u string) error {
	if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return fmt.Errorf("from_url must be an http(s) URL, got %q", u)
	}
	return nil
}

func (a *App) stVoice(ctx context.Context, v string) (string, error) {
	if strings.TrimSpace(v) == "" {
		return "", nil
	}
	return a.resolveSpeaker(ctx, v)
}

func (a *App) studio(ctx context.Context, in studioIn) (*studioOut, error) {
	switch in.Action {
	case "list":
		ps, err := a.Client.StudioProjects(ctx)
		if err != nil {
			return nil, err
		}
		out := &studioOut{Status: "ok", Projects: []stProject{}}
		for i := range ps {
			out.Projects = append(out.Projects, *stSummary(&ps[i]))
		}
		return out, nil
	case "get":
		return a.studioGet(ctx, in)
	case "create":
		return a.studioCreate(ctx, in)
	case "podcast":
		return a.studioPodcast(ctx, in)
	case "convert":
		return a.studioConvert(ctx, in)
	case "download":
		return a.studioDownload(ctx, in)
	case "delete":
		return a.studioDelete(ctx, in)
	case "":
		return nil, errors.New("action is required: list, get, create, podcast, convert, download or delete")
	default:
		return nil, fmt.Errorf("unknown action %q (use list, get, create, podcast, convert, download or delete)", in.Action)
	}
}

func (a *App) studioGet(ctx context.Context, in studioIn) (*studioOut, error) {
	p, err := a.Client.StudioProject(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	s := stSummary(p)
	if snaps, err := a.Client.StudioSnapshots(ctx, p.ProjectID); err == nil && len(snaps) > 0 {
		s.Snapshots, s.LatestSnapshot = len(snaps), snaps[0].ProjectSnapshotID
	}
	out := &studioOut{Status: p.State, Project: s}
	switch {
	case p.CreationMeta != nil && p.CreationMeta.Status == "failed":
		out.Status = "failed"
		out.Note = "Creating this project failed; delete it and try again."
	case s.Creation != "":
		out.Note = "Still being created; check again with action get."
	case p.State == "converting" || p.State == "in_queue":
		out.Note = "Converting; check again with action get, then download."
	case s.LatestSnapshot != "":
		out.Note = "Ready: action download saves the latest snapshot."
	default:
		out.Note = "No audio yet: action convert (billed) renders it."
	}
	return out, nil
}

func (a *App) studioCreate(ctx context.Context, in studioIn) (*studioOut, error) {
	req := eleven.StudioCreate{Name: strings.TrimSpace(in.Name), URL: strings.TrimSpace(in.FromURL), ModelID: in.Model,
		QualityPreset: in.QualityPreset, Language: in.Language, AutoConvert: in.AutoConvert, VolumeNormalization: in.VolumeNormalization}
	if err := stURL(req.URL); err != nil {
		return nil, err
	}
	source := "blank project"
	if in.FromDocument != "" {
		abs, size, err := eleven.CheckUpload(config.ExpandHome(in.FromDocument), stDocLimit, stDocExts...)
		if err != nil {
			return nil, err
		}
		req.Document = abs
		source = fmt.Sprintf("document %s (%.1f MB)", filepath.Base(abs), float64(size)/1e6)
	} else if req.URL != "" {
		source = "URL " + req.URL
	}
	if _, err := req.Fields(); err != nil {
		return nil, err
	}
	var err error
	if req.TitleVoiceID, err = a.stVoice(ctx, in.TitleVoice); err != nil {
		return nil, err
	}
	if req.ParagraphVoiceID, err = a.stVoice(ctx, in.ParagraphVoice); err != nil {
		return nil, err
	}
	if !in.Confirm {
		parts := []string{fmt.Sprintf("Will create Studio project %q from %s", req.Name, source)}
		if req.ParagraphVoiceID != "" || req.TitleVoiceID != "" {
			parts = append(parts, fmt.Sprintf("voices: paragraphs %s, titles %s", def(req.ParagraphVoiceID, "API default"), def(req.TitleVoiceID, "API default")))
		}
		parts = append(parts, "model "+def(req.ModelID, "API default"), "quality "+def(req.QualityPreset, "best on your plan"))
		if req.AutoConvert {
			parts = append(parts, "auto_convert: the whole text is converted to audio right away and billed per character")
		} else {
			parts = append(parts, "no conversion yet (no TTS credits; convert later)")
		}
		return &studioOut{Status: "needs_confirm", Note: strings.Join(parts, "; ") + ". Call again with confirm:true to create it."}, nil
	}
	p, err := a.Client.CreateStudioProject(ctx, req)
	if err != nil {
		return nil, err
	}
	note := "Created. Use action get to see chapters, then convert (billed) and download."
	if req.AutoConvert {
		note = "Created and converting. Check progress with action get, then download."
	}
	return &studioOut{Status: "created", Project: stSummary(p), Note: note}, nil
}

func (a *App) studioPodcast(ctx context.Context, in studioIn) (*studioOut, error) {
	text := in.Text
	if in.TextFile != "" {
		if strings.TrimSpace(text) != "" {
			return nil, errors.New("give text or text_file, not both")
		}
		tp, _, err := eleven.CheckUpload(config.ExpandHome(in.TextFile), stTextMax, stTextExts...)
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(tp)
		if err != nil {
			return nil, err
		}
		text = string(b)
	}
	if len(text) > stTextMax {
		return nil, fmt.Errorf("podcast text is %d bytes; the limit here is %d", len(text), stTextMax)
	}
	req := eleven.StudioPodcast{ModelID: def(in.Model, stPodcastModel), Mode: in.Mode, Text: strings.TrimSpace(text),
		URL: strings.TrimSpace(in.FromURL), QualityPreset: in.QualityPreset, DurationScale: in.Duration, Language: in.Language,
		Intro: in.Intro, Outro: in.Outro, Instructions: in.Instructions}
	if err := stURL(req.URL); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.HostVoice) == "" {
		return nil, errors.New("host_voice is required")
	}
	if req.Mode == "bulletin" && in.GuestVoice != "" {
		return nil, errors.New("bulletin mode has only a host; drop guest_voice or use mode conversation")
	}
	var err error
	if req.HostVoiceID, err = a.stVoice(ctx, in.HostVoice); err != nil {
		return nil, err
	}
	if req.GuestVoiceID, err = a.stVoice(ctx, in.GuestVoice); err != nil {
		return nil, err
	}
	if _, err := req.Body(); err != nil {
		return nil, err
	}
	if !in.Confirm {
		src := fmt.Sprintf("%d characters of text", len([]rune(req.Text)))
		if req.URL != "" {
			src = "URL " + req.URL
		}
		voices := "host " + req.HostVoiceID
		if req.GuestVoiceID != "" {
			voices += ", guest " + req.GuestVoiceID
		}
		return &studioOut{Status: "needs_confirm", Note: fmt.Sprintf("Will generate a %s podcast (%s length) from %s with %s, model %s. "+
			"The script is written and converted to audio automatically; the audio is billed. Call again with confirm:true to generate it.",
			def(req.Mode, "conversation"), def(req.DurationScale, "default"), src, voices, req.ModelID)}, nil
	}
	p, err := a.Client.CreatePodcast(ctx, req)
	if err != nil {
		return nil, err
	}
	return &studioOut{Status: "created", Project: stSummary(p),
		Note: "Podcast is being generated (usually a few minutes). Check with action get, then download."}, nil
}

func (a *App) studioConvert(ctx context.Context, in studioIn) (*studioOut, error) {
	p, err := a.Client.StudioProject(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if p.State == "converting" || p.State == "in_queue" {
		return &studioOut{Status: p.State, Project: stSummary(p), Note: "Already converting; check with action get."}, nil
	}
	what := fmt.Sprintf("project %q (%d chapters)", p.Name, len(p.Chapters))
	unconv, credits, known, missing := 0, 0, false, false
	found := in.ChapterID == ""
	for _, c := range p.Chapters {
		if in.ChapterID != "" && c.ChapterID != in.ChapterID {
			continue
		}
		if in.ChapterID != "" {
			found, what = true, fmt.Sprintf("chapter %q of project %q", c.Name, p.Name)
		}
		if st := c.Statistics; st != nil {
			unconv += st.CharactersUnconverted
			if st.CreditsNeededToConvert != nil {
				credits += *st.CreditsNeededToConvert
				known = true
			} else {
				missing = true
			}
		} else {
			missing = true
		}
	}
	if !found {
		return nil, fmt.Errorf("project %s has no chapter %s (use action get to list chapters)", p.ProjectID, in.ChapterID)
	}
	if !in.Confirm {
		cost := "credits are billed per character converted"
		if known {
			cost = fmt.Sprintf("about %d credits for %d unconverted characters", credits, unconv)
			if missing {
				cost = fmt.Sprintf("at least %d credits (some chapters give no estimate)", credits)
			}
		} else if unconv > 0 {
			cost = fmt.Sprintf("%d unconverted characters, billed per character", unconv)
		}
		return &studioOut{Status: "needs_confirm", Project: stSummary(p),
			Note: fmt.Sprintf("Will convert %s to audio: %s. Call again with confirm:true to start.", what, cost)}, nil
	}
	st, err := a.Client.ConvertStudio(ctx, p.ProjectID, in.ChapterID)
	if err != nil {
		return nil, err
	}
	return &studioOut{Status: def(st, "ok"), Project: &stProject{ID: p.ProjectID, Name: p.Name, State: "converting"},
		Note: "Conversion started for " + what + ". Check with action get, then download."}, nil
}

func (a *App) studioDownload(ctx context.Context, in studioIn) (*studioOut, error) {
	if in.ProjectID == "" {
		return nil, errors.New("project_id is required")
	}
	zip := false
	switch in.Format {
	case "", "mp3":
	case "zip":
		zip = true
	default:
		return nil, fmt.Errorf("format must be mp3 or zip, got %q", in.Format)
	}
	snapID := in.SnapshotID
	name := in.Filename
	if snapID == "" || name == "" {
		snaps, err := a.Client.StudioSnapshots(ctx, in.ProjectID)
		if err != nil {
			return nil, err
		}
		if len(snaps) == 0 {
			return &studioOut{Status: "no_snapshot", Note: "This project has no rendered audio yet: convert it first (billed), wait until action get shows it is done, then download."}, nil
		}
		pick := snaps[0]
		if snapID != "" {
			pick.ProjectSnapshotID = snapID
			for _, s := range snaps {
				if s.ProjectSnapshotID == snapID {
					pick = s
				}
			}
		}
		snapID = pick.ProjectSnapshotID
		if name == "" {
			if p, err := a.Client.StudioProject(ctx, in.ProjectID); err == nil {
				name = p.Name
			}
		}
	}
	ext := ".mp3"
	if zip {
		ext = ".zip"
	}
	name = strings.TrimSuffix(nameOr(name, "studio_"+in.ProjectID), ".zip")
	path := a.stPath(in.OutputDir, name, ext)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("saving %s: %w", path, err)
	}
	n, err := a.Client.StreamStudioSnapshot(ctx, in.ProjectID, snapID, zip, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		err = errors.New("the API returned an empty file")
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return &studioOut{Status: "done", File: path, MB: r2(float64(n) / 1e6), Snapshot: snapID}, nil
}

func (a *App) studioDelete(ctx context.Context, in studioIn) (*studioOut, error) {
	p, err := a.Client.StudioProject(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if !in.Confirm {
		return &studioOut{Status: "needs_confirm", Project: &stProject{ID: p.ProjectID, Name: p.Name, State: p.State},
			Note: fmt.Sprintf("Will permanently delete Studio project %q (%s) with its %d chapters and all rendered audio. This cannot be undone. Call again with confirm:true to delete.",
				p.Name, p.ProjectID, len(p.Chapters))}, nil
	}
	st, err := a.Client.DeleteStudioProject(ctx, p.ProjectID)
	if err != nil {
		return nil, err
	}
	return &studioOut{Status: def(st, "ok"), Project: &stProject{ID: p.ProjectID, Name: p.Name, State: "deleted"},
		Note: fmt.Sprintf("Deleted Studio project %q.", p.Name)}, nil
}

// addStudioTools registers the studio tool.
func (a *App) addStudioTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "studio", Description: "ElevenLabs Studio long-form projects (audiobooks, articles, podcasts). " +
		"list / get (chapters, conversion status) / download (latest render as .mp3 or per-chapter .zip into the studio folder) are free. " +
		"create (from a local document or URL; auto_convert is billed), podcast (AI-written conversation or bulletin from text or URL; billed), " +
		"convert (whole project or one chapter; billed) and delete (permanent) need confirm:true: the first call returns a summary. " +
		"Conversion runs in the background: poll with get, then download."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in studioIn) (*mcp.CallToolResult, *studioOut, error) {
			out, err := a.studio(ctx, in)
			return nil, out, err
		})
}
