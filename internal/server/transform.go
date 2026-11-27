package server

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	gomp3 "github.com/hajimehoshi/go-mp3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

// longInputSec is the input length above which voice_changer / isolate_audio need confirm:true.
const longInputSec = 300

// sizeProxyBytes stands in for 5 minutes when a file's duration cannot be read
// (formats other than MP3/WAV): about 5 minutes of 128 kbps MP3.
const sizeProxyBytes = 5 << 20

var stsVoiceIDRe = regexp.MustCompile(`^[A-Za-z0-9]{20}$`)

type voiceChangeIn struct {
	Audio                 string   `json:"audio" jsonschema:"local recording to re-voice"`
	Speaker               string   `json:"speaker" jsonschema:"target voice: cast name, library voice name or voice_id"`
	Model                 string   `json:"model,omitempty" jsonschema:"eleven_multilingual_sts_v2 or eleven_english_sts_v2 (API default)"`
	Stability             *float64 `json:"stability,omitempty" jsonschema:"0-1"`
	Similarity            *float64 `json:"similarity,omitempty" jsonschema:"0-1, closeness to the target voice"`
	Style                 *float64 `json:"style,omitempty" jsonschema:"0-1 style exaggeration"`
	SpeakerBoost          *bool    `json:"speaker_boost,omitempty"`
	RemoveBackgroundNoise bool     `json:"remove_background_noise,omitempty"`
	Seed                  *int64   `json:"seed,omitempty"`
	Confirm               bool     `json:"confirm,omitempty" jsonschema:"required for inputs over 5 minutes"`
	Filename              string   `json:"filename,omitempty"`
	OutputDir             string   `json:"output_dir,omitempty"`
	Fresh                 bool     `json:"fresh,omitempty"`
}

type isolateIn struct {
	Audio     string `json:"audio" jsonschema:"local recording"`
	Confirm   bool   `json:"confirm,omitempty" jsonschema:"required for inputs over 5 minutes"`
	Filename  string `json:"filename,omitempty"`
	OutputDir string `json:"output_dir,omitempty"`
	Fresh     bool   `json:"fresh,omitempty"`
}

// transformOut is a saved result, or a not_sent summary when confirm is needed.
type transformOut struct {
	Status       string  `json:"status,omitempty"`
	File         string  `json:"file,omitempty"`
	Seconds      float64 `json:"seconds,omitempty"`
	Cached       bool    `json:"cached,omitempty"`
	VoiceID      string  `json:"voice_id,omitempty"`
	InputSeconds float64 `json:"input_seconds,omitempty"`
	Note         string  `json:"note,omitempty"`
}

// addTransformTools registers voice_changer and isolate_audio.
func (a *App) addTransformTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "voice_changer", Description: "Re-voice a local recording in another voice (speech-to-speech), keeping its timing and emotion. Saves MP3."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in voiceChangeIn) (*mcp.CallToolResult, *transformOut, error) {
			out, err := a.voiceChange(ctx, in)
			return nil, out, err
		})
	addTool(s, &mcp.Tool{Name: "isolate_audio", Description: "Strip background noise and music from a local recording, keeping the voice. Saves MP3."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in isolateIn) (*mcp.CallToolResult, *transformOut, error) {
			out, err := a.isolate(ctx, in)
			return nil, out, err
		})
}

func (a *App) voiceChange(ctx context.Context, in voiceChangeIn) (*transformOut, error) {
	if strings.TrimSpace(in.Speaker) == "" {
		return nil, errors.New("speaker is required (cast name, library voice name or voice_id)")
	}
	for _, v := range []*float64{in.Stability, in.Similarity, in.Style} {
		if v != nil && (*v < 0 || *v > 1) {
			return nil, errors.New("stability, similarity and style must be between 0 and 1")
		}
	}
	abs, secs, gate, err := checkTransformInput(in.Audio, in.Confirm)
	if err != nil || gate != nil {
		return gate, err
	}
	voiceID, err := a.resolveSpeaker(ctx, in.Speaker)
	if err != nil {
		return nil, err
	}
	req := eleven.VoiceChangeRequest{Audio: abs, ModelID: in.Model, Seed: in.Seed, RemoveBackgroundNoise: in.RemoveBackgroundNoise,
		Settings: eleven.STSVoiceSettings{Stability: in.Stability, SimilarityBoost: in.Similarity, Style: in.Style, UseSpeakerBoost: in.SpeakerBoost}}
	res, err := a.Client.VoiceChange(ctx, voiceID, req, !in.Fresh)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	f, err := a.writeRaw(res, a.transformDir(in.OutputDir, "voice_changer"), nameOr(in.Filename, "vc_"+slug(base+" "+in.Speaker)))
	return &transformOut{File: f.File, Seconds: f.Seconds, Cached: f.Cached, VoiceID: voiceID, InputSeconds: r2(secs)}, nil
}

func (a *App) isolate(ctx context.Context, in isolateIn) (*transformOut, error) {
	abs, secs, gate, err := checkTransformInput(in.Audio, in.Confirm)
	if err != nil || gate != nil {
		return gate, err
	}
	res, err := a.Client.IsolateAudio(ctx, abs, !in.Fresh)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	f, err := a.writeRaw(res, a.transformDir(in.OutputDir, "isolated"), nameOr(in.Filename, "isolated_"+slug(base)))
	return &transformOut{File: f.File, Seconds: f.Seconds, Cached: f.Cached, InputSeconds: r2(secs)}, nil
}

// transformDir is output_dir when given, else <OutputDir>/<sub>.
func (a *App) transformDir(d, sub string) string {
	if d != "" {
		return d
	}
	return filepath.Join(a.Cfg.OutputDir, sub)
}

// checkTransformInput validates the upload and applies the confirm gate. It returns a
// non-nil not_sent summary (and no error) when a long input lacks confirm:true.
func checkTransformInput(p string, confirm bool) (string, float64, *transformOut, error) {
	if strings.TrimSpace(p) == "" {
		return "", 0, nil, errors.New("audio is required (path to a local recording)")
	}
	abs, size, err := eleven.CheckUpload(config.ExpandHome(p), eleven.TransformMaxBytes, eleven.TransformExts...)
	if err != nil {
		return "", 0, nil, err
	}
	secs, known := audioSeconds(abs)
	long := secs > longInputSec
	if !known {
		long = size > sizeProxyBytes
	}
	if long && !confirm {
		what := fmt.Sprintf("%.1f minutes", secs/60)
		if !known {
			what = fmt.Sprintf("%.1f MB (duration unreadable; treated as over 5 minutes)", float64(size)/1e6)
		}
		return "", secs, &transformOut{Status: "not_sent", InputSeconds: r2(secs),
			Note: "Input is " + what + "; long inputs use more credits. Call again with confirm:true to send it."}, nil
	}
	return abs, secs, nil, nil
}

// audioSeconds reads the duration of an MP3 or WAV file from its headers without decoding
// the audio. known is false for other formats or unreadable files.
func audioSeconds(p string) (secs float64, known bool) {
	f, err := os.Open(p)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	switch strings.ToLower(filepath.Ext(p)) {
	case ".mp3":
		d, err := gomp3.NewDecoder(f)
		if err != nil || d.SampleRate() == 0 || d.Length() <= 0 {
			return 0, false
		}
		return float64(d.Length()) / 4 / float64(d.SampleRate()), true // 16-bit stereo output
	case ".wav":
		return wavSeconds(f)
	}
	return 0, false
}

func wavSeconds(r io.Reader) (float64, bool) {
	hdr := make([]byte, 12)
	if _, err := io.ReadFull(r, hdr); err != nil || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return 0, false
	}
	var byteRate uint32
	ch := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, ch); err != nil {
			return 0, false
		}
		id, sz := string(ch[0:4]), binary.LittleEndian.Uint32(ch[4:])
		switch id {
		case "fmt ":
			if sz < 16 {
				return 0, false
			}
			body := make([]byte, sz+sz%2)
			if _, err := io.ReadFull(r, body); err != nil {
				return 0, false
			}
			byteRate = binary.LittleEndian.Uint32(body[8:])
		case "data":
			if byteRate == 0 {
				return 0, false
			}
			return float64(sz) / float64(byteRate), true
		default:
			if _, err := io.CopyN(io.Discard, r, int64(sz+sz%2)); err != nil {
				return 0, false
			}
		}
	}
}

// resolveSpeaker turns a cast name, voice_id or library voice name into a voice_id.
func (a *App) resolveSpeaker(ctx context.Context, speaker string) (string, error) {
	speaker = strings.TrimSpace(speaker)
	if a.Cast != nil {
		if id, ok := a.Cast.Lookup(speaker); ok && id != "" {
			return id, nil
		}
	}
	if stsVoiceIDRe.MatchString(speaker) {
		return speaker, nil
	}
	vs, err := a.Client.Voices(ctx, speaker, "", 20)
	if err != nil {
		return "", fmt.Errorf("speaker %q is not in the cast and the voice library lookup failed: %w", speaker, err)
	}
	k := strings.ToLower(speaker)
	for _, v := range vs {
		n := strings.ToLower(v.Name)
		if n == k || strings.HasSuffix(n, " - "+k) || strings.HasPrefix(n, k+" - ") {
			return v.VoiceID, nil
		}
	}
	return "", fmt.Errorf("no voice for speaker %q: save it with manage_cast or use search_voices to find a voice_id", speaker)
}
