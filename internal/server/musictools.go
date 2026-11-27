package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

// PlanOut is the result of plan_music.
type PlanOut struct {
	Status string              `json:"status"`
	File   string              `json:"file,omitempty" jsonschema:"plan JSON: pass its contents to generate_music as composition_plan"`
	Cached bool                `json:"cached,omitempty"`
	Plan   *eleven.PlanSummary `json:"plan,omitempty"`
	Note   string              `json:"note,omitempty"`
}

// StemFile is one extracted stem.
type StemFile struct {
	File string  `json:"file"`
	MB   float64 `json:"mb"`
}

// StemsOut is the result of separate_stems.
type StemsOut struct {
	Status string     `json:"status"`
	Dir    string     `json:"dir,omitempty"`
	Stems  []StemFile `json:"stems,omitempty"`
	Cached bool       `json:"cached,omitempty"`
	Note   string     `json:"note,omitempty"`
}

// ScoreOut is the result of score_video.
type ScoreOut struct {
	Status  string     `json:"status"`
	File    string     `json:"file,omitempty"`
	Files   []StemFile `json:"files,omitempty" jsonschema:"separate music/SFX tracks when separate_tracks"`
	Kind    string     `json:"kind,omitempty" jsonschema:"mp3, zip, mp4, ... as detected from the response"`
	Seconds float64    `json:"seconds,omitempty"`
	Cached  bool       `json:"cached,omitempty"`
	Note    string     `json:"note,omitempty"`
}

var stemAliases = map[string]string{"": "", "2": "two_stems_v1", "two": "two_stems_v1", "6": "six_stems_v1", "six": "six_stems_v1"}

// addMusicTools registers plan_music, separate_stems and score_video.
func (a *App) addMusicTools(s *mcp.Server) {
	type planIn struct {
		Prompt     string          `json:"prompt" jsonschema:"genre, mood, structure, lyrics ideas"`
		LengthSec  float64         `json:"length_sec,omitempty" jsonschema:"3-600; omit to let the model decide"`
		Model      string          `json:"model,omitempty" jsonschema:"music_v1 (default; plan has sections), music_v2 or music_v2_5 (plan has chunks)"`
		SourcePlan json.RawMessage `json:"source_plan,omitempty" jsonschema:"an earlier plan to revise"`
		Confirm    bool            `json:"confirm,omitempty" jsonschema:"required to send"`
		Filename   string          `json:"filename,omitempty"`
		OutputDir  string          `json:"output_dir,omitempty" jsonschema:"default <output>/music"`
		Fresh      bool            `json:"fresh,omitempty"`
	}
	addTool(s, &mcp.Tool{Name: "plan_music", Description: "Turn a prompt into an editable composition plan (sections, styles, durations) saved as JSON; pass the plan, edited or not, to generate_music as composition_plan. The API does not document whether planning is billed, so the first call without confirm:true only returns what would be sent."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in planIn) (*mcp.CallToolResult, *PlanOut, error) {
			if strings.TrimSpace(in.Prompt) == "" {
				return nil, nil, errors.New("prompt is required")
			}
			if len(in.Prompt) > 4100 {
				return nil, nil, errors.New("prompt is over 4100 characters")
			}
			req := eleven.PlanRequest{Prompt: in.Prompt, ModelID: in.Model, SourceCompositionPlan: in.SourcePlan}
			if in.Model != "" && !slices.Contains(eleven.MusicModels, in.Model) {
				return nil, nil, fmt.Errorf("model %q: use %s", in.Model, strings.Join(eleven.MusicModels, ", "))
			}
			if len(in.SourcePlan) > 0 && !json.Valid(in.SourcePlan) {
				return nil, nil, errors.New("source_plan is not valid JSON")
			}
			if in.LengthSec > 0 {
				req.MusicLengthMS = int(math.Min(600, math.Max(3, in.LengthSec)) * 1000)
			}
			if !in.Confirm {
				parts := []string{"prompt=" + musicClip(in.Prompt, 80), "model=" + def(in.Model, "music_v1")}
				if req.MusicLengthMS > 0 {
					parts = append(parts, fmt.Sprintf("length=%ds", req.MusicLengthMS/1000))
				}
				if len(in.SourcePlan) > 0 {
					parts = append(parts, "source_plan=yes")
				}
				return nil, &PlanOut{Status: "not_sent", Note: "Would send to /v1/music/plan: " + strings.Join(parts, ", ") + ". Call again with confirm:true."}, nil
			}
			res, err := a.Client.MusicPlan(ctx, req, !in.Fresh)
			if err != nil {
				return nil, nil, err
			}
			sum, err := eleven.SummarizePlan(res.Body)
			if err != nil {
				return nil, nil, err
			}
			dir := a.musicSubdir(in.OutputDir, "music")
			p := filepath.Join(dir, strings.TrimSuffix(nameOr(in.Filename, "plan_"+slug(in.Prompt)), ".json")+".json")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, nil, err
			}
			if err := os.WriteFile(p, res.Body, 0o644); err != nil {
				return nil, nil, err
			}
			return nil, &PlanOut{Status: "done", File: p, Cached: res.Cached, Plan: sum}, nil
		})

	type stemsIn struct {
		File      string `json:"file" jsonschema:"local audio file (mp3, wav, m4a, flac, ogg, ...)"`
		Stems     string `json:"stems,omitempty" jsonschema:"six (default: vocals, drums, bass, guitar, piano, other) or two (vocals + accompaniment)"`
		Format    string `json:"format,omitempty" jsonschema:"output_format, default mp3_44100_128"`
		SignC2PA  bool   `json:"sign_c2pa,omitempty" jsonschema:"C2PA-sign mp3 stems"`
		Confirm   bool   `json:"confirm,omitempty" jsonschema:"required to send (billed)"`
		Name      string `json:"name,omitempty" jsonschema:"folder name"`
		OutputDir string `json:"output_dir,omitempty" jsonschema:"default <output>/stems"`
		Fresh     bool   `json:"fresh,omitempty"`
	}
	addTool(s, &mcp.Tool{Name: "separate_stems", Description: "Split a local song into stems (six: vocals, drums, bass, guitar, piano, other; or two) saved as separate files in one folder. Billed: the first call without confirm:true only returns what would be sent."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in stemsIn) (*mcp.CallToolResult, *StemsOut, error) {
			abs, size, err := eleven.CheckUpload(config.ExpandHome(in.File), eleven.MaxStemUploadBytes, eleven.StemAudioExts...)
			if err != nil {
				return nil, nil, err
			}
			v, ok := stemAliases[strings.ToLower(strings.TrimSpace(in.Stems))]
			if !ok {
				v = in.Stems
				if !slices.Contains(eleven.StemVariations, v) {
					return nil, nil, fmt.Errorf("stems %q: use six or two", in.Stems)
				}
			}
			if in.Format != "" && !slices.Contains(eleven.MusicOutputFormats, in.Format) {
				return nil, nil, fmt.Errorf("format %q is not an ElevenLabs output_format (e.g. mp3_44100_128, pcm_44100)", in.Format)
			}
			variation := def(v, "six_stems_v1")
			stemName := func(digest string) string {
				return nameOr(in.Name, musicFileStem(abs)+digest+"_"+strings.TrimSuffix(variation, "_stems_v1"))
			}
			dir := filepath.Join(a.musicSubdir(in.OutputDir, "stems"), stemName(""))
			if !in.Confirm {
				return nil, &StemsOut{Status: "not_sent", Dir: dir, Note: fmt.Sprintf("Stem separation uses credits. Would send %s (%.1f MB), stems=%s, format=%s. Call again with confirm:true.",
					filepath.Base(abs), float64(size)/1e6, variation, def(in.Format, eleven.DefaultFormat))}, nil
			}
			dir = filepath.Join(a.musicSubdir(in.OutputDir, "stems"), stemName("_"+eleven.UploadDigest(abs)))
			res, err := a.Client.SeparateStems(ctx, eleven.StemRequest{File: abs, Variation: v, OutputFormat: in.Format, SignWithC2PA: in.SignC2PA}, !in.Fresh)
			if err != nil {
				return nil, nil, err
			}
			files, err := eleven.ExtractZip(res.Body, dir, 0)
			if err != nil {
				a.Client.Drop(res)
				return nil, nil, err
			}
			return nil, &StemsOut{Status: "done", Dir: dir, Stems: musicFileList(files), Cached: res.Cached}, nil
		})

	type scoreIn struct {
		Video          string   `json:"video" jsonschema:"local video file (mp4, mov, webm, mkv)"`
		MoreVideos     []string `json:"more_videos,omitempty" jsonschema:"further videos joined after it in order (max 10 total, 200 MB combined, 600 s)"`
		Description    string   `json:"description,omitempty" jsonschema:"the music you want"`
		Tags           []string `json:"tags,omitempty" jsonschema:"up to 10 style tags, e.g. cinematic, upbeat"`
		Model          string   `json:"model,omitempty" jsonschema:"music_v1 (default), music_v2, music_v2_5"`
		AddSFX         bool     `json:"add_sfx,omitempty" jsonschema:"add SFX cues from the video"`
		SeparateTracks bool     `json:"separate_tracks,omitempty" jsonschema:"music and SFX as separate files"`
		UseVideoAudio  bool     `json:"use_video_audio,omitempty" jsonschema:"use the video's own audio (genre, BPM, mood) as reference"`
		SignC2PA       bool     `json:"sign_c2pa,omitempty"`
		Confirm        bool     `json:"confirm,omitempty" jsonschema:"required to generate (billed)"`
		Filename       string   `json:"filename,omitempty"`
		OutputDir      string   `json:"output_dir,omitempty"`
		Fresh          bool     `json:"fresh,omitempty"`
	}
	addTool(s, &mcp.Tool{Name: "score_video", Description: "Compose background music that fits a local video (optionally with SFX cues) and save it as MP3. Billed: the first call without confirm:true only returns what would be sent."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in scoreIn) (*mcp.CallToolResult, *ScoreOut, error) {
			videos := append([]string{in.Video}, in.MoreVideos...)
			for i, v := range videos {
				videos[i] = config.ExpandHome(v)
			}
			total, err := eleven.CheckVideos(videos)
			if err != nil {
				return nil, nil, err
			}
			if in.Model != "" && !slices.Contains(eleven.MusicModels, in.Model) {
				return nil, nil, fmt.Errorf("model %q: use %s", in.Model, strings.Join(eleven.MusicModels, ", "))
			}
			if len(in.Tags) > 10 {
				return nil, nil, fmt.Errorf("%d tags: the limit is 10", len(in.Tags))
			}
			if len(in.Description) > 4100 {
				return nil, nil, errors.New("description is over 4100 characters")
			}
			if !in.Confirm {
				parts := []string{fmt.Sprintf("%d video(s), %.1f MB", len(videos), float64(total)/1e6), "model=" + def(in.Model, "music_v1")}
				if in.Description != "" {
					parts = append(parts, "description="+musicClip(in.Description, 80))
				}
				if len(in.Tags) > 0 {
					parts = append(parts, "tags="+strings.Join(in.Tags, "/"))
				}
				for _, f := range []struct {
					k string
					v bool
				}{{"add_sfx", in.AddSFX}, {"separate_tracks", in.SeparateTracks}, {"use_video_audio", in.UseVideoAudio}} {
					if f.v {
						parts = append(parts, f.k)
					}
				}
				return nil, &ScoreOut{Status: "not_sent", Note: "Video-to-music uses credits. Would send " + strings.Join(parts, ", ") + ". Call again with confirm:true."}, nil
			}
			abs, _ := filepath.Abs(config.ExpandHome(in.Video))
			req := eleven.VideoMusicRequest{Videos: videos, Description: in.Description, Tags: in.Tags, ModelID: in.Model,
				AddSFX: in.AddSFX, SeparateTracks: in.SeparateTracks, UseAudioAsReference: in.UseVideoAudio, SignWithC2PA: in.SignC2PA}
			res, err := a.Client.VideoToMusic(ctx, req, !in.Fresh)
			if err != nil {
				return nil, nil, err
			}
			name := nameOr(in.Filename, "score_"+slug(musicFileStem(abs)))
			kind := eleven.SniffKind(res.Body)
			switch kind {
			case "mp3":
				f, err := a.writeRaw(res, in.OutputDir, name)
				if err != nil {
					return nil, nil, err
				}
				return nil, &ScoreOut{Status: "done", File: f.File, Kind: kind, Seconds: f.Seconds, Cached: f.Cached}, nil
			case "zip":
				dir := filepath.Join(a.dir(in.OutputDir), name)
				files, err := eleven.ExtractZip(res.Body, dir, 0)
				if err != nil {
					a.Client.Drop(res)
					return nil, nil, err
				}
				return nil, &ScoreOut{Status: "done", File: dir, Files: musicFileList(files), Kind: kind, Cached: res.Cached}, nil
			}
			ext := def(kind, "bin")
			p := filepath.Join(a.dir(in.OutputDir), name+"."+ext)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, nil, err
			}
			if err := os.WriteFile(p, res.Body, 0o644); err != nil {
				return nil, nil, err
			}
			out := &ScoreOut{Status: "done", File: p, Kind: kind, Cached: res.Cached}
			switch kind {
			case "mp4", "webm":
				out.Note = "The API returned a video (the score muxed onto it), not audio; saved as ." + ext + "."
			case "":
				out.Note = "Unrecognised response format; saved as .bin."
			default:
				out.Note = "The API returned " + kind + " audio, not MP3."
			}
			return nil, out, nil
		})
}

// musicSubdir is output_dir when given, else <output>/<sub>.
func (a *App) musicSubdir(outputDir, sub string) string {
	if outputDir != "" {
		return a.dir(outputDir)
	}
	return filepath.Join(a.Cfg.OutputDir, sub)
}

func musicFileList(files []eleven.ExtractedFile) []StemFile {
	out := make([]StemFile, len(files))
	for i, f := range files {
		out[i] = StemFile{File: f.Path, MB: r2(float64(f.Bytes) / 1e6)}
	}
	return out
}

// musicFileStem is a filesystem-safe lowercase base name without extension (no timestamp).
func musicFileStem(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "_"):
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	return def(strings.Trim(b.String(), "_"), "audio")
}

func musicClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
