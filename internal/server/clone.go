package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
	"github.com/swiftj/goelevenlabs/internal/scene"
)

// cloneTotalLimit caps the combined size of the samples in one clone request.
const cloneTotalLimit = 100 << 20

const cloneConsent = "Only clone a voice you own or have explicit permission to use."

type cloneIn struct {
	Name                  string            `json:"name" jsonschema:"library name for the new voice, e.g. 'TW - Narrator (John)'"`
	Files                 []string          `json:"files" jsonschema:"1-25 local audio samples of ONE speaker (mp3, wav, m4a, flac, ogg...): clean speech, about 1-2 minutes in total is enough"`
	Description           string            `json:"description,omitempty" jsonschema:"what the voice is (stored with it)"`
	RemoveBackgroundNoise bool              `json:"remove_background_noise,omitempty" jsonschema:"clean noisy samples first; can make clean samples worse"`
	Labels                map[string]string `json:"labels,omitempty" jsonschema:"optional labels: language, accent, gender, age"`
	CastAs                string            `json:"cast_as,omitempty" jsonschema:"also make this the voice of a character in the cast"`
	Group                 string            `json:"group,omitempty" jsonschema:"cast group for cast_as"`
	Effects               *eleven.Effects   `json:"effects,omitempty" jsonschema:"default voice effects for cast_as"`
	Confirm               bool              `json:"confirm,omitempty" jsonschema:"true to create the voice; without it only a summary is returned"`
}

type cloneOut struct {
	Status               string                    `json:"status" jsonschema:"needs_confirm or created"`
	Samples              int                       `json:"samples"`
	TotalMB              float64                   `json:"total_mb"`
	TotalMinutes         float64                   `json:"total_minutes,omitempty" jsonschema:"known only when every sample is MP3 or WAV"`
	VoiceID              string                    `json:"voice_id,omitempty"`
	Name                 string                    `json:"name"`
	RequiresVerification bool                      `json:"requires_verification,omitempty"`
	LibraryVoiceMatch    *eleven.LibraryVoiceMatch `json:"library_voice_match,omitempty"`
	CastAs               string                    `json:"cast_as,omitempty"`
	Note                 string                    `json:"note"`
}

var cloneExts = []string{".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aiff", ".aif", ".webm"}

// addCloneTools registers clone_voice.
func (a *App) addCloneTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "clone_voice", Description: "Instant Voice Clone: create a new voice in your ElevenLabs library from 1-25 local recordings of one speaker, optionally giving it to a cast character (cast_as). Uses a voice slot on the account, so it needs confirm:true (the first call returns a summary). Only clone voices you have the right to use. Professional Voice Cloning needs voice verification and is done in the ElevenLabs website."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cloneIn) (*mcp.CallToolResult, *cloneOut, error) {
			out, err := a.cloneVoice(ctx, in)
			return nil, out, err
		})
}

func (a *App) cloneVoice(ctx context.Context, in cloneIn) (*cloneOut, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("name is required")
	}
	if len(in.Files) == 0 || len(in.Files) > eleven.CloneMaxFiles {
		return nil, fmt.Errorf("files: give 1-%d audio samples (got %d)", eleven.CloneMaxFiles, len(in.Files))
	}
	var (
		paths    []string
		total    int64
		secs     float64
		allKnown = true
		seen     = map[string]bool{}
	)
	for _, f := range in.Files {
		abs, size, err := eleven.CheckUpload(config.ExpandHome(f), cloneTotalLimit, cloneExts...)
		if err != nil {
			return nil, err
		}
		if seen[abs] {
			return nil, fmt.Errorf("%s is listed twice", f)
		}
		seen[abs] = true
		total += size
		if s, ok := audioSeconds(abs); ok {
			secs += s
		} else {
			allKnown = false
		}
		paths = append(paths, abs)
	}
	if total > cloneTotalLimit {
		return nil, fmt.Errorf("samples total %.1f MB; the limit is %.0f MB (about 1-2 minutes of clean speech is enough)", float64(total)/1e6, float64(cloneTotalLimit)/1e6)
	}
	out := &cloneOut{Samples: len(paths), TotalMB: r2(float64(total) / 1e6), Name: in.Name}
	length := "duration unknown (only MP3/WAV are measured)"
	if allKnown {
		out.TotalMinutes = r2(secs / 60)
		length = fmt.Sprintf("%.1f minutes", secs/60)
	} else if secs > 0 {
		length = fmt.Sprintf("at least %.1f minutes (some samples not measured)", secs/60)
	}
	if !in.Confirm {
		out.Status = "needs_confirm"
		cast := ""
		if in.CastAs != "" {
			cast = fmt.Sprintf(" and assign it to %q in the cast", in.CastAs)
			if a.Cast != nil {
				if m, ok := a.Cast.Get(in.CastAs); ok && m.VoiceID != "" {
					cast += fmt.Sprintf(" (replacing its current voice %s)", def(m.Voice, m.VoiceID))
				}
			}
		}
		out.Note = fmt.Sprintf("Will create the Instant Voice Clone %q from %d sample(s), %.1f MB, %s%s. This uses a voice slot on your account. %s Call again with confirm:true to create it.",
			in.Name, len(paths), float64(total)/1e6, length, cast, cloneConsent)
		return out, nil
	}
	res, err := a.Client.CloneVoice(ctx, eleven.CloneRequest{Name: in.Name, Files: paths, RemoveBackgroundNoise: in.RemoveBackgroundNoise,
		Description: in.Description, Labels: in.Labels})
	if err != nil {
		return nil, err
	}
	out.Status, out.VoiceID = "created", res.VoiceID
	out.RequiresVerification, out.LibraryVoiceMatch = res.RequiresVerification, res.LibraryVoiceMatch
	notes := []string{fmt.Sprintf("Created voice %s from %d sample(s) (%s).", res.VoiceID, len(paths), length)}
	if res.RequiresVerification {
		notes = append(notes, "ElevenLabs requires verification before this voice can be used; complete it in the ElevenLabs website.")
	}
	if m := res.LibraryVoiceMatch; m != nil {
		notes = append(notes, fmt.Sprintf("The samples match the protected Voice Library voice %s (owner %s); adding that library voice is the alternative.", m.LibraryVoiceID, m.PublicOwnerID))
	}
	if in.CastAs != "" {
		if err := a.castVoice(in.CastAs, res.VoiceID, in.Name, in.Group, in.Effects); err != nil {
			return nil, fmt.Errorf("voice %s was created but adding it to the cast failed: %w", res.VoiceID, err)
		}
		out.CastAs = in.CastAs
		notes = append(notes, fmt.Sprintf("%q now speaks with it.", in.CastAs))
	}
	notes = append(notes, cloneConsent)
	out.Note = strings.Join(notes, " ")
	return out, nil
}

// castVoice gives a cast character a voice, keeping its other settings, the same way
// save_designed_voice does.
func (a *App) castVoice(name, voiceID, voiceName, group string, fx *eleven.Effects) error {
	if a.Cast == nil {
		return errors.New("no cast available")
	}
	m, ok := a.Cast.Get(name)
	if !ok {
		m = scene.CastMember{Name: name}
	}
	m.VoiceID, m.Voice = voiceID, voiceName
	if group != "" {
		m.Group = group
	}
	if fx != nil {
		m.Effects = fx
	}
	return a.Cast.Set(m)
}
