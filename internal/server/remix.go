package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

type remixIn struct {
	Speaker        string   `json:"speaker" jsonschema:"voice to remix: cast name, library voice name or voice_id"`
	Description    string   `json:"description" jsonschema:"the change, e.g. 'same voice but 30 years older and hoarse' (5-1000 chars)"`
	Text           string   `json:"text,omitempty" jsonschema:"100-1000 chars for the previews to speak; omit to auto-generate"`
	Loudness       *float64 `json:"loudness,omitempty" jsonschema:"-1 quiet .. 1 loud (default 0.5)"`
	Seed           *int64   `json:"seed,omitempty" jsonschema:"same seed + inputs = same result"`
	GuidanceScale  *float64 `json:"guidance_scale,omitempty" jsonschema:"0-100, how strictly to follow the description (default 2)"`
	PromptStrength *float64 `json:"prompt_strength,omitempty" jsonschema:"0 keep source voice .. 1 follow description"`
	SessionID      string   `json:"remixing_session_id,omitempty" jsonschema:"continue a remixing session"`
	IterationID    string   `json:"remixing_session_iteration_id,omitempty" jsonschema:"attach to this session iteration"`
	Play           int      `json:"play,omitempty" jsonschema:"play preview N (1-based) right away on the Mac"`
	Fresh          bool     `json:"fresh,omitempty" jsonschema:"new candidates"`
}

type remixPreview struct {
	N                int     `json:"n"`
	GeneratedVoiceID string  `json:"generated_voice_id"`
	File             string  `json:"file"`
	Seconds          float64 `json:"seconds"`
}

type remixOut struct {
	SourceVoiceID string         `json:"source_voice_id"`
	Previews      []remixPreview `json:"previews"`
	Text          string         `json:"text"`
	Cached        bool           `json:"cached,omitempty"`
	Note          string         `json:"note"`
}

// addRemixTools registers remix_voice.
func (a *App) addRemixTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "remix_voice", Description: "Make variations of an existing voice (cast character, library voice or voice_id) from a description of the change. Returns MP3 previews; keep one with save_designed_voice (which can also give it to a cast character)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in remixIn) (*mcp.CallToolResult, *remixOut, error) {
			out, err := a.remixVoice(ctx, in)
			return nil, out, err
		})
}

var remixVoiceIDRe = regexp.MustCompile(`^[A-Za-z0-9]{20}$`)

// remixSource turns a cast name, library voice name or voice_id into a voice_id,
// in the same order render_scene uses: cast, then voice_id, then library names.
func (a *App) remixSource(ctx context.Context, sp string) (string, error) {
	sp = strings.TrimSpace(sp)
	if sp == "" {
		return "", errors.New("speaker is required")
	}
	if a.Cast != nil {
		if id, ok := a.Cast.Lookup(sp); ok && id != "" {
			return id, nil
		}
	}
	if remixVoiceIDRe.MatchString(sp) {
		return sp, nil
	}
	vs, err := a.Client.Voices(ctx, sp, "", 20)
	if err != nil {
		return "", fmt.Errorf("speaker %q is not in the cast and voice library lookup failed: %w", sp, err)
	}
	k := strings.ToLower(sp)
	for _, v := range vs {
		n := strings.ToLower(v.Name)
		if n == k || strings.HasSuffix(n, " - "+k) || strings.HasPrefix(n, k+" - ") {
			return v.VoiceID, nil
		}
	}
	return "", fmt.Errorf("no voice for speaker %q: add it with manage_cast or use search_voices to find a voice_id", sp)
}

func (a *App) remixVoice(ctx context.Context, in remixIn) (*remixOut, error) {
	if n := len(strings.TrimSpace(in.Description)); n < 5 || n > 1000 {
		return nil, errors.New("description is required (5-1000 characters)")
	}
	if n := len(in.Text); n > 0 && (n < 100 || n > 1000) {
		return nil, fmt.Errorf("text must be 100-1000 characters (got %d), or omit it to auto-generate", n)
	}
	id, err := a.remixSource(ctx, in.Speaker)
	if err != nil {
		return nil, err
	}
	req := eleven.VoiceRemixRequest{Description: in.Description, Text: in.Text, AutoText: in.Text == "",
		Loudness: in.Loudness, Seed: in.Seed, GuidanceScale: in.GuidanceScale, PromptStrength: in.PromptStrength,
		SessionID: in.SessionID, SessionIterationID: in.IterationID}
	ps, text, cached, err := a.Client.RemixVoice(ctx, id, req, !in.Fresh)
	if err != nil {
		return nil, err
	}
	out := &remixOut{SourceVoiceID: id, Text: text, Cached: cached,
		Note: "previews only, no voice was saved: keep one with save_designed_voice and its generated_voice_id (cast_as assigns it to a character)"}
	dir := filepath.Join(a.Cfg.OutputDir, "voice_previews")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	base := "remix_" + slug(in.Speaker+" "+in.Description)
	for i, p := range ps {
		b, err := base64.StdEncoding.DecodeString(p.AudioBase64)
		if err != nil {
			return nil, err
		}
		f := filepath.Join(dir, fmt.Sprintf("%s_%d.mp3", base, i+1))
		if err := os.WriteFile(f, b, 0o644); err != nil {
			return nil, err
		}
		out.Previews = append(out.Previews, remixPreview{i + 1, p.GeneratedVoiceID, f, r2(p.Duration)})
	}
	if in.Play > 0 && in.Play <= len(out.Previews) {
		a.play(out.Previews[in.Play-1].File)
	}
	return out, nil
}
