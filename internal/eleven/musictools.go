package eleven

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// MusicModels are the model ids the music endpoints accept (music_v1 is deprecated but the default).
var MusicModels = []string{"music_v1", "music_v2", "music_v2_5"}

// StemVariations are the stem_variation_id values /v1/music/stem-separation accepts.
var StemVariations = []string{"two_stems_v1", "six_stems_v1"}

// MusicOutputFormats are the output_format values the music endpoints accept.
var MusicOutputFormats = []string{
	"mp3_22050_32", "mp3_24000_48", "mp3_44100_32", "mp3_44100_64", "mp3_44100_96", "mp3_44100_128", "mp3_44100_192",
	"pcm_8000", "pcm_16000", "pcm_22050", "pcm_24000", "pcm_32000", "pcm_44100", "pcm_48000",
	"ulaw_8000", "alaw_8000",
	"opus_48000_32", "opus_48000_64", "opus_48000_96", "opus_48000_128", "opus_48000_192",
}

// StemAudioExts are the audio file types accepted for stem separation.
var StemAudioExts = []string{".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aiff", ".aif"}

// ScoreVideoExts are the video file types accepted for video-to-music.
var ScoreVideoExts = []string{".mp4", ".mov", ".webm", ".mkv"}

// MaxVideoToMusicBytes is the spec's limit on the combined size of the videos.
const MaxVideoToMusicBytes = 200 << 20

// MaxVideoToMusicFiles is the spec's limit on the number of videos.
const MaxVideoToMusicFiles = 10

// MaxStemUploadBytes caps the audio sent for stem separation (the spec gives no limit).
const MaxStemUploadBytes = 200 << 20

// MaxExtractBytes caps the total uncompressed size extracted from a response ZIP.
const MaxExtractBytes int64 = 2 << 30

// PlanRequest is a /v1/music/plan request.
type PlanRequest struct {
	Prompt                string          `json:"prompt"`
	MusicLengthMS         int             `json:"music_length_ms,omitempty"`
	SourceCompositionPlan json.RawMessage `json:"source_composition_plan,omitempty"`
	ModelID               string          `json:"model_id,omitempty"`
}

// MusicPlan turns a prompt into a composition plan (JSON, either a music_v1 MusicPrompt with
// sections or a music_v2 CompositionPlan with chunks).
func (c *Client) MusicPlan(ctx context.Context, req PlanRequest, cache bool) (*Response, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	return c.Do(ctx, http.MethodPost, "/v1/music/plan", nil, req, cache)
}

// PlanSection is one section (music_v1) or chunk (music_v2) of a composition plan.
type PlanSection struct {
	Name    string   `json:"name,omitempty"`
	Seconds float64  `json:"seconds"`
	Styles  []string `json:"styles,omitempty"`
	Avoid   []string `json:"avoid,omitempty"`
	Lines   int      `json:"lines,omitempty" jsonschema:"lyric lines"`
}

// PlanSummary is a compact view of a composition plan.
type PlanSummary struct {
	Kind         string        `json:"kind" jsonschema:"sections (music_v1) or chunks (music_v2/v2.5)"`
	TotalSeconds float64       `json:"total_seconds"`
	GlobalStyles []string      `json:"global_styles,omitempty"`
	GlobalAvoid  []string      `json:"global_avoid,omitempty"`
	Sections     []PlanSection `json:"sections"`
}

// SummarizePlan reads either plan shape.
func SummarizePlan(raw []byte) (*PlanSummary, error) {
	var p struct {
		Pos      []string `json:"positive_global_styles"`
		Neg      []string `json:"negative_global_styles"`
		Sections []struct {
			Name     string   `json:"section_name"`
			Pos      []string `json:"positive_local_styles"`
			Neg      []string `json:"negative_local_styles"`
			Duration int      `json:"duration_ms"`
			Lines    []string `json:"lines"`
		} `json:"sections"`
		Chunks []struct {
			Text     string   `json:"text"`
			Duration int      `json:"duration_ms"`
			Pos      []string `json:"positive_styles"`
			Neg      []string `json:"negative_styles"`
			SongID   string   `json:"song_id"`
			Range    *struct {
				Start int `json:"start_ms"`
				End   int `json:"end_ms"`
			} `json:"range"`
		} `json:"chunks"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("composition plan: %w", err)
	}
	s := &PlanSummary{GlobalStyles: p.Pos, GlobalAvoid: p.Neg, Sections: []PlanSection{}}
	switch {
	case p.Chunks != nil:
		s.Kind = "chunks"
		for _, ch := range p.Chunks {
			sec := PlanSection{Seconds: float64(ch.Duration) / 1000, Styles: ch.Pos, Avoid: ch.Neg}
			text := strings.TrimSpace(ch.Text)
			if strings.HasPrefix(text, "[") {
				if i := strings.Index(text, "]"); i > 0 {
					sec.Name = text[1:i]
					text = strings.TrimSpace(text[i+1:])
				}
			}
			if text != "" {
				sec.Lines = len(strings.Split(text, "\n"))
			}
			if ch.SongID != "" {
				sec.Name = musicDef(sec.Name, "audio ref "+ch.SongID)
				if ch.Range != nil && sec.Seconds == 0 {
					sec.Seconds = float64(ch.Range.End-ch.Range.Start) / 1000
				}
			}
			s.Sections = append(s.Sections, sec)
		}
	case p.Sections != nil:
		s.Kind = "sections"
		for _, se := range p.Sections {
			s.Sections = append(s.Sections, PlanSection{Name: se.Name, Seconds: float64(se.Duration) / 1000, Styles: se.Pos, Avoid: se.Neg, Lines: len(se.Lines)})
		}
	default:
		return nil, errors.New("composition plan has neither sections nor chunks")
	}
	for _, se := range s.Sections {
		s.TotalSeconds += se.Seconds
	}
	return s, nil
}

func musicDef(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// StemRequest is a /v1/music/stem-separation request.
type StemRequest struct {
	File         string // local audio file
	Variation    string // stem_variation_id; empty = API default (six_stems_v1)
	OutputFormat string // empty = DefaultFormat
	SignWithC2PA bool
}

// SeparateStems uploads an audio file and returns the ZIP of stems.
func (c *Client) SeparateStems(ctx context.Context, req StemRequest, cache bool) (*Response, error) {
	if _, _, err := CheckUpload(req.File, MaxStemUploadBytes, StemAudioExts...); err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if req.Variation != "" {
		if !slices.Contains(StemVariations, req.Variation) {
			return nil, fmt.Errorf("stem variation %q: use %s", req.Variation, strings.Join(StemVariations, " or "))
		}
		fields["stem_variation_id"] = req.Variation
	}
	if req.SignWithC2PA {
		fields["sign_with_c2pa"] = "true"
	}
	q, err := musicFormatQuery(req.OutputFormat)
	if err != nil {
		return nil, err
	}
	return c.DoMultipart(ctx, "/v1/music/stem-separation", q, fields, []FilePart{{Field: "file", Path: req.File}}, cache)
}

func musicFormatQuery(f string) (url.Values, error) {
	if f == "" {
		f = DefaultFormat
	}
	if !slices.Contains(MusicOutputFormats, f) {
		return nil, fmt.Errorf("output format %q is not supported", f)
	}
	return url.Values{"output_format": {f}}, nil
}

// VideoMusicRequest is a /v1/music/video-to-music request.
type VideoMusicRequest struct {
	Videos              []string // 1-10 local videos, combined in order
	Description         string
	Tags                []string // up to 10 style tags
	ModelID             string
	AddSFX              bool
	SeparateTracks      bool // response becomes a ZIP with music and SFX tracks
	UseAudioAsReference bool
	SignWithC2PA        bool
	OutputFormat        string // empty = DefaultFormat
}

// CheckVideos validates the videos against the spec's limits and returns their total size.
func CheckVideos(videos []string) (int64, error) {
	if len(videos) == 0 {
		return 0, errors.New("give at least one video")
	}
	if len(videos) > MaxVideoToMusicFiles {
		return 0, fmt.Errorf("%d videos: the limit is %d", len(videos), MaxVideoToMusicFiles)
	}
	var total int64
	for _, v := range videos {
		_, n, err := CheckUpload(v, MaxVideoToMusicBytes, ScoreVideoExts...)
		if err != nil {
			return 0, err
		}
		total += n
	}
	if total > MaxVideoToMusicBytes {
		return 0, fmt.Errorf("videos total %.1f MB; the combined limit is %.0f MB", float64(total)/1e6, float64(MaxVideoToMusicBytes)/1e6)
	}
	return total, nil
}

// VideoToMusic uploads videos and returns the generated audio (or a ZIP when SeparateTracks).
func (c *Client) VideoToMusic(ctx context.Context, req VideoMusicRequest, cache bool) (*Response, error) {
	if _, err := CheckVideos(req.Videos); err != nil {
		return nil, err
	}
	if len(req.Tags) > 10 {
		return nil, fmt.Errorf("%d tags: the limit is 10", len(req.Tags))
	}
	if len(req.Description) > 4100 {
		return nil, errors.New("description is over 4100 characters")
	}
	if req.ModelID != "" && !slices.Contains(MusicModels, req.ModelID) {
		return nil, fmt.Errorf("model %q: use %s", req.ModelID, strings.Join(MusicModels, ", "))
	}
	var fields [][2]string
	add := func(k, v string) { fields = append(fields, [2]string{k, v}) }
	if d := strings.TrimSpace(req.Description); d != "" {
		add("description", d)
	}
	for _, t := range req.Tags {
		if t = strings.TrimSpace(t); t != "" {
			add("tags", t)
		}
	}
	if req.ModelID != "" {
		add("model_id", req.ModelID)
	}
	for k, v := range map[string]bool{"add_sfx": req.AddSFX, "separate_tracks": req.SeparateTracks, "use_audio_as_reference": req.UseAudioAsReference, "sign_with_c2pa": req.SignWithC2PA} {
		if v {
			add(k, "true")
		}
	}
	files := make([]FilePart, len(req.Videos))
	for i, v := range req.Videos {
		files[i] = FilePart{Field: "videos", Path: v}
	}
	q, err := musicFormatQuery(req.OutputFormat)
	if err != nil {
		return nil, err
	}
	return c.doMultipartList(ctx, "/v1/music/video-to-music", q, fields, files, cache)
}

// doMultipartList is DoMultipart with ordered, repeatable text fields (FastAPI list fields
// such as tags arrive as repeated form values). Fields are sorted so identical requests hash
// identically.
func (c *Client) doMultipartList(ctx context.Context, path string, query url.Values, fields [][2]string, files []FilePart, cacheable bool) (*Response, error) {
	if c.key == "" {
		return nil, errNoKey
	}
	sorted := append([][2]string(nil), fields...)
	// Stable sort by key keeps repeated values (tags) in the order given.
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j][0] < sorted[j-1][0]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.SetBoundary("goelevenlabs-boundary-7f3a9c")
	for _, f := range sorted {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		abs, _, err := CheckUpload(f.Path, 0)
		if err != nil {
			return nil, err
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, filepath.Base(abs)))
		ct := mimeByExt[strings.ToLower(filepath.Ext(abs))]
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.Set("Content-Type", ct)
		w, err := mw.CreatePart(h)
		if err != nil {
			return nil, err
		}
		fh, err := os.Open(abs)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(w, fh)
		fh.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return c.send(ctx, http.MethodPost, path, query, buf.Bytes(), mw.FormDataContentType(), cacheable, true)
}

// SniffKind guesses what a binary response is: "zip", "mp3", "wav", "ogg", "flac", "mp4",
// "webm" or "" when unknown.
func SniffKind(b []byte) string {
	switch {
	case len(b) >= 4 && string(b[:4]) == "PK\x03\x04", len(b) >= 4 && string(b[:4]) == "PK\x05\x06":
		return "zip"
	case len(b) >= 3 && string(b[:3]) == "ID3", len(b) >= 2 && b[0] == 0xFF && b[1]&0xE0 == 0xE0:
		return "mp3"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "wav"
	case len(b) >= 4 && string(b[:4]) == "OggS":
		return "ogg"
	case len(b) >= 4 && string(b[:4]) == "fLaC":
		return "flac"
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		brand := string(b[8:12])
		if strings.HasPrefix(brand, "M4A") {
			return "m4a"
		}
		return "mp4"
	case len(b) >= 4 && string(b[:4]) == "\x1a\x45\xdf\xa3":
		return "webm"
	}
	return ""
}

// ExtractedFile is one file written by ExtractZip.
type ExtractedFile struct {
	Path  string
	Bytes int64
}

// ExtractZip writes every regular file in a ZIP archive under dir. The whole archive is
// rejected before anything is written when an entry has an absolute path, a ".." element,
// a backslash or is not a regular file (zip-slip and symlink guards), or when the declared
// total size exceeds limit (0 = MaxExtractBytes). Actual bytes written are capped as well.
func ExtractZip(data []byte, dir string, limit int64) ([]ExtractedFile, error) {
	if limit <= 0 {
		limit = MaxExtractBytes
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("response is not a valid ZIP: %w", err)
	}
	var declared uint64
	var entries []*zip.File
	for _, f := range zr.File {
		name := f.Name
		if strings.HasSuffix(name, "/") && f.FileInfo().IsDir() {
			continue
		}
		if strings.Contains(name, `\`) || strings.HasPrefix(name, "/") || !filepath.IsLocal(filepath.FromSlash(name)) {
			return nil, fmt.Errorf("unsafe path in ZIP: %q", name)
		}
		for _, el := range strings.Split(name, "/") {
			if el == ".." {
				return nil, fmt.Errorf("unsafe path in ZIP: %q", name)
			}
		}
		if !f.Mode().IsRegular() {
			return nil, fmt.Errorf("ZIP entry %q is not a regular file", name)
		}
		declared += f.UncompressedSize64
		if declared > uint64(limit) {
			return nil, fmt.Errorf("ZIP contents exceed %.0f MB", float64(limit)/1e6)
		}
		entries = append(entries, f)
	}
	if len(entries) == 0 {
		return nil, errors.New("ZIP has no files")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var out []ExtractedFile
	remaining := limit
	for _, f := range entries {
		p := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return out, err
		}
		n, err := extractOne(f, p, remaining)
		if err != nil {
			return out, err
		}
		remaining -= n
		out = append(out, ExtractedFile{Path: p, Bytes: n})
	}
	return out, nil
}

func extractOne(f *zip.File, p string, remaining int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(w, io.LimitReader(rc, remaining+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > remaining {
		_ = os.Remove(p)
		return n, errors.New("ZIP contents exceed the extraction limit")
	}
	return n, err
}
