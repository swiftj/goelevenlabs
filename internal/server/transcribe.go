package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

// Upload limits. The API documents <5 GB for STT and <1 GB for alignment; CheckUpload caps
// every upload at 1 GB anyway.
const (
	trSTTLimit      = 1 << 30
	trAlignLimit    = 1 << 30
	trConfirmBytes  = 50 << 20 // larger files need confirm:true
	trConfirmSecs   = 30 * 60  // longer (known) durations need confirm:true
	trCueMaxSecs    = 7.0
	trCueMaxChars   = 84
	trCueGapSecs    = 1.5
	trParaGapSecs   = 2.0
	trParaSoftChars = 400 // a paragraph ends at the first sentence end past this
	trParaMaxChars  = 1200
	trPreviewChars  = 500
	trAlignTextMax  = 2 << 20
	trDir           = "transcripts"
)

var (
	trAudioExts = []string{".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aiff", ".aif"}
	trMediaExts = append(append([]string{}, trAudioExts...), ".mp4", ".mov", ".webm", ".mkv")
)

// trWord is a timed token shared by transcription and alignment output.
type trWord struct {
	Text       string
	Start, End float64
	Speaker    string
}

// trCue is one subtitle (or paragraph) of grouped words.
type trCue struct {
	Start, End float64
	Speaker    string
	Text       string
}

func trSentenceEnd(s string) bool {
	s = strings.TrimRight(s, `"')]»”’`)
	return strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "…")
}

// trGroup joins words into cues. A new cue starts on a speaker change, a pause longer than
// gap, or before the cue would exceed maxSecs or maxChars; a cue closes at a sentence end
// once it holds at least soft characters.
func trGroup(words []trWord, maxSecs float64, maxChars, soft int, gap float64) []trCue {
	var out []trCue
	var cur *trCue
	for _, w := range words {
		t := strings.TrimSpace(w.Text)
		if t == "" {
			continue
		}
		if cur != nil && (w.Speaker != cur.Speaker || w.Start-cur.End > gap ||
			w.End-cur.Start > maxSecs || utf8.RuneCountInString(cur.Text)+1+utf8.RuneCountInString(t) > maxChars) {
			out = append(out, *cur)
			cur = nil
		}
		if cur == nil {
			cur = &trCue{Start: w.Start, End: w.End, Speaker: w.Speaker, Text: t}
		} else {
			cur.Text += " " + t
			cur.End = math.Max(cur.End, w.End)
		}
		if trSentenceEnd(t) && utf8.RuneCountInString(cur.Text) >= soft {
			out = append(out, *cur)
			cur = nil
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func trSRTTime(s float64) string {
	ms := int(math.Round(math.Max(0, s) * 1000))
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func trClock(s float64) string {
	t := int(math.Max(0, s))
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%02d:%02d", t/60, t%60)
}

func trSRT(cues []trCue, labels bool) string {
	var b strings.Builder
	for i, c := range cues {
		text := c.Text
		if labels && c.Speaker != "" {
			text = c.Speaker + ": " + text
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, trSRTTime(c.Start), trSRTTime(c.End), text)
	}
	return b.String()
}

// trSpeaker turns "speaker_0" into "Speaker 1"; other ids (e.g. "agent") are kept.
func trSpeaker(id string) string {
	var n int
	if _, err := fmt.Sscanf(id, "speaker_%d", &n); err == nil {
		return fmt.Sprintf("Speaker %d", n+1)
	}
	return id
}

// trSTTWords converts API tokens to timed words; ok is false when timestamps are missing.
func trSTTWords(r *eleven.STTResult, diarized bool) (ws []trWord, ok bool) {
	ok = true
	for _, w := range r.Words {
		if w.Type == "spacing" {
			continue
		}
		if w.Start == nil || w.End == nil {
			ok = false
			continue
		}
		sp := ""
		if diarized {
			sp = trSpeaker(w.SpeakerID)
		}
		ws = append(ws, trWord{Text: w.Text, Start: *w.Start, End: *w.End, Speaker: sp})
	}
	return ws, ok && len(ws) > 0
}

func trMarkdown(title, meta string, paras []trCue, plain string, diarized bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", title, meta)
	if len(paras) == 0 {
		b.WriteString(strings.TrimSpace(plain) + "\n")
		return b.String()
	}
	for _, p := range paras {
		if diarized && p.Speaker != "" {
			fmt.Fprintf(&b, "**[%s] %s:** %s\n\n", trClock(p.Start), p.Speaker, p.Text)
		} else {
			fmt.Fprintf(&b, "[%s] %s\n\n", trClock(p.Start), p.Text)
		}
	}
	return b.String()
}

func trPreview(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= trPreviewChars {
		return s
	}
	return string(r[:trPreviewChars]) + "…"
}

// trWAVSeconds reads a WAV header's duration cheaply; 0 if unknown or not WAV.
func trWAVSeconds(p string) float64 {
	f, err := os.Open(p)
	if err != nil {
		return 0
	}
	defer f.Close()
	var hdr [12]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return 0
	}
	var byteRate uint32
	for i := 0; i < 64; i++ {
		var ch [8]byte
		if _, err := io.ReadFull(f, ch[:]); err != nil {
			return 0
		}
		id, size := string(ch[0:4]), int64(binary.LittleEndian.Uint32(ch[4:8]))
		switch id {
		case "fmt ":
			if size < 16 {
				return 0
			}
			var fm [16]byte
			if _, err := io.ReadFull(f, fm[:]); err != nil {
				return 0
			}
			byteRate = binary.LittleEndian.Uint32(fm[8:12])
			size -= 16
		case "data":
			if byteRate == 0 {
				return 0
			}
			return float64(size) / float64(byteRate)
		}
		if _, err := f.Seek(size+size%2, io.SeekCurrent); err != nil {
			return 0
		}
	}
	return 0
}

// trWritePrivate writes a file readable only by the user (transcripts can hold personal data).
func trWritePrivate(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600) // WriteFile keeps the mode of an existing file
}

func (a *App) trPath(outDir, name, ext string) string {
	d := filepath.Join(a.Cfg.OutputDir, trDir)
	if outDir != "" {
		d = config.ExpandHome(outDir)
	}
	return filepath.Join(d, name+ext)
}

// trUnknownLongBytes: when a file's duration can't be read from its headers (m4a, flac, video…),
// files bigger than this count as long. ~20 MB is about 20 minutes of 128 kbps audio.
const trUnknownLongBytes = 20 << 20

// trIsLong reports whether a recording needs confirm:true before a billed upload.
func trIsLong(abs string, size int64) (bool, string, float64) {
	desc := fmt.Sprintf("%.0f MB", float64(size)/1e6)
	if size > trConfirmBytes {
		return true, desc, 0 // big enough to gate without scanning the whole file for its duration
	}
	secs, known := audioSeconds(abs)
	if !known {
		secs = trWAVSeconds(abs)
		known = secs > 0
	}
	long := secs > trConfirmSecs || (!known && size > trUnknownLongBytes)
	if secs > 0 {
		desc += ", " + trClock(secs)
	}
	return long, desc, secs
}

// trFreeName returns name, or name_HHMMSS(_n) when any of its output files already exists,
// so a transcript never overwrites an existing file.
func (a *App) trFreeName(outDir, name string, exts ...string) string {
	taken := func(n string) bool {
		for _, e := range exts {
			if _, err := os.Stat(a.trPath(outDir, n, e)); err == nil {
				return true
			}
		}
		return false
	}
	if !taken(name) {
		return name
	}
	base := name + "_" + time.Now().Format("150405")
	n := base
	for i := 2; taken(n); i++ {
		n = fmt.Sprintf("%s_%d", base, i)
	}
	return n
}

func trBase(p string) string {
	return strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
}

type transcribeIn struct {
	File           string `json:"file" jsonschema:"local audio or video file"`
	Model          string `json:"model_id,omitempty" jsonschema:"scribe_v2 (default), scribe_v3, scribe_v2_medical"`
	LanguageCode   string `json:"language_code,omitempty" jsonschema:"ISO-639 code; omit to auto-detect"`
	Diarize        bool   `json:"diarize,omitempty" jsonschema:"label speakers"`
	NumSpeakers    int    `json:"num_speakers,omitempty" jsonschema:"max speakers, 1-32"`
	TagAudioEvents *bool  `json:"tag_audio_events,omitempty" jsonschema:"tag (laughter) etc.; default true"`
	Timestamps     string `json:"timestamps,omitempty" jsonschema:"word (default), character, or none (no .srt)"`
	KeepJSON       bool   `json:"keep_json,omitempty" jsonschema:"also save the raw API response"`
	Filename       string `json:"filename,omitempty"`
	OutputDir      string `json:"output_dir,omitempty"`
	Confirm        bool   `json:"confirm,omitempty" jsonschema:"required for files over 50 MB or 30 min (billed)"`
	Fresh          bool   `json:"fresh,omitempty"`
}

type transcribeOut struct {
	Status   string  `json:"status"`
	Markdown string  `json:"markdown,omitempty"`
	SRT      string  `json:"srt,omitempty"`
	JSON     string  `json:"json,omitempty"`
	Seconds  float64 `json:"seconds,omitempty"`
	Language string  `json:"language,omitempty"`
	Speakers int     `json:"speakers,omitempty"`
	Preview  string  `json:"preview,omitempty"`
	Cached   bool    `json:"cached,omitempty"`
	Note     string  `json:"note,omitempty"`
}

func (a *App) transcribe(ctx context.Context, in transcribeIn) (*transcribeOut, error) {
	abs, size, err := eleven.CheckUpload(config.ExpandHome(in.File), trSTTLimit, trMediaExts...)
	if err != nil {
		return nil, err
	}
	req := eleven.STTRequest{File: abs, ModelID: in.Model, LanguageCode: in.LanguageCode, Diarize: in.Diarize,
		NumSpeakers: in.NumSpeakers, TagAudioEvents: in.TagAudioEvents, TimestampsGranularity: in.Timestamps}
	if _, err := req.Fields(); err != nil {
		return nil, err
	}
	if !in.Confirm {
		if long, desc, secs := trIsLong(abs, size); long {
			return &transcribeOut{Status: "not_sent", Seconds: r2(secs),
				Note: "Long recording (" + desc + "): transcription uses credits. Call again with confirm:true to transcribe."}, nil
		}
	}
	res, raw, err := a.Client.Transcribe(ctx, req, !in.Fresh)
	if err != nil {
		return nil, err
	}

	name := a.trFreeName(in.OutputDir, nameOr(in.Filename, trBase(abs)), ".md", ".srt", ".json")
	out := &transcribeOut{Status: "done", Language: res.LanguageCode, Cached: raw.Cached, Preview: trPreview(res.Text)}
	words, timed := trSTTWords(res, in.Diarize)
	if res.AudioDurationSecs != nil {
		out.Seconds = r2(*res.AudioDurationSecs)
	} else if timed {
		out.Seconds = r2(words[len(words)-1].End)
	}
	speakers := map[string]bool{}
	for _, w := range words {
		if w.Speaker != "" {
			speakers[w.Speaker] = true
		}
	}
	out.Speakers = len(speakers)

	meta := fmt.Sprintf("Source: %s · Language: %s · Duration: %s", filepath.Base(abs), res.LanguageCode, trClock(out.Seconds))
	if in.Diarize {
		meta += fmt.Sprintf(" · Speakers: %d", out.Speakers)
	}
	var paras []trCue
	if timed {
		paras = trGroup(words, math.Inf(1), trParaMaxChars, trParaSoftChars, trParaGapSecs)
	}
	out.Markdown = a.trPath(in.OutputDir, name, ".md")
	if err := trWritePrivate(out.Markdown, []byte(trMarkdown("Transcript: "+trBase(abs), meta, paras, res.Text, in.Diarize))); err != nil {
		return nil, err
	}
	if timed {
		out.SRT = a.trPath(in.OutputDir, name, ".srt")
		cues := trGroup(words, trCueMaxSecs, trCueMaxChars, 0, trCueGapSecs)
		if err := trWritePrivate(out.SRT, []byte(trSRT(cues, in.Diarize))); err != nil {
			return nil, err
		}
	} else {
		out.Note = "no timestamps in the response, so no .srt was written"
	}
	if in.KeepJSON {
		out.JSON = a.trPath(in.OutputDir, name, ".json")
		if err := trWritePrivate(out.JSON, raw.Body); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type alignIn struct {
	File      string `json:"file" jsonschema:"local audio file"`
	Text      string `json:"text,omitempty" jsonschema:"the known transcript"`
	TextFile  string `json:"text_file,omitempty" jsonschema:"path to a .txt/.md transcript, instead of text"`
	KeepJSON  bool   `json:"keep_json,omitempty" jsonschema:"also save word timings as .json"`
	Filename  string `json:"filename,omitempty"`
	OutputDir string `json:"output_dir,omitempty"`
	Confirm   bool   `json:"confirm,omitempty" jsonschema:"required for files over 50 MB or 30 min (billed)"`
	Fresh     bool   `json:"fresh,omitempty"`
}

type alignOut struct {
	SRT     string  `json:"srt"`
	JSON    string  `json:"json,omitempty"`
	Words   int     `json:"words"`
	Cues    int     `json:"cues"`
	Seconds float64 `json:"seconds"`
	Loss    float64 `json:"loss" jsonschema:"average alignment loss; lower is better"`
	Cached  bool    `json:"cached,omitempty"`
	Status  string  `json:"status,omitempty"`
	Note    string  `json:"note,omitempty"`
}

func (a *App) align(ctx context.Context, in alignIn) (*alignOut, error) {
	abs, size, err := eleven.CheckUpload(config.ExpandHome(in.File), trAlignLimit, trAudioExts...)
	if err != nil {
		return nil, err
	}
	if !in.Confirm {
		if long, desc, _ := trIsLong(abs, size); long {
			return &alignOut{Status: "not_sent", Note: "Long recording (" + desc + "): alignment uses credits. Call again with confirm:true to align."}, nil
		}
	}
	text := in.Text
	if in.TextFile != "" {
		if strings.TrimSpace(text) != "" {
			return nil, errors.New("give text or text_file, not both")
		}
		tp, _, err := eleven.CheckUpload(config.ExpandHome(in.TextFile), trAlignTextMax, ".txt", ".md")
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(tp)
		if err != nil {
			return nil, err
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("text or text_file is required")
	}
	res, raw, err := a.Client.Align(ctx, abs, text, !in.Fresh)
	if err != nil {
		return nil, err
	}
	words := make([]trWord, 0, len(res.Words))
	for _, w := range res.Words {
		words = append(words, trWord{Text: w.Text, Start: w.Start, End: w.End})
	}
	cues := trGroup(words, trCueMaxSecs, trCueMaxChars, 0, trCueGapSecs)
	name := a.trFreeName(in.OutputDir, nameOr(in.Filename, trBase(abs)+"_aligned"), ".srt", ".json")
	out := &alignOut{SRT: a.trPath(in.OutputDir, name, ".srt"), Words: len(res.Words), Cues: len(cues), Loss: r2(res.Loss), Cached: raw.Cached}
	if n := len(res.Words); n > 0 {
		out.Seconds = r2(res.Words[n-1].End)
	}
	if err := trWritePrivate(out.SRT, []byte(trSRT(cues, false))); err != nil {
		return nil, err
	}
	if in.KeepJSON {
		b, err := json.MarshalIndent(res.Words, "", " ")
		if err != nil {
			return nil, err
		}
		out.JSON = a.trPath(in.OutputDir, name, ".json")
		if err := trWritePrivate(out.JSON, b); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// addTranscribeTools registers transcribe and align_transcript.
func (a *App) addTranscribeTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "transcribe", Description: "Transcribe a local audio/video file (Scribe) to a readable .md (speaker-labelled with diarize:true) and .srt in the transcripts folder. Returns paths and a short preview; files over 50 MB or 30 min need confirm:true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in transcribeIn) (*mcp.CallToolResult, *transcribeOut, error) {
			out, err := a.transcribe(ctx, in)
			return nil, out, err
		})
	addTool(s, &mcp.Tool{Name: "align_transcript", Description: "Force-align known text (text or text_file) to a local audio file and write an accurate .srt."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in alignIn) (*mcp.CallToolResult, *alignOut, error) {
			out, err := a.align(ctx, in)
			return nil, out, err
		})
}
