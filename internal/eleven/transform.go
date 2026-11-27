package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// TransformMaxBytes caps uploads to voice changer and audio isolation. The API reference
// documents no limit for either endpoint, so this is a conservative local cap.
const TransformMaxBytes = 50 << 20

// TransformExts are the audio file types accepted by voice changer and audio isolation.
var TransformExts = []string{".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aiff", ".aif"}

// STSVoiceSettings overrides a voice's stored settings for one voice-changer request.
type STSVoiceSettings struct {
	Stability       *float64 `json:"stability,omitempty"`
	SimilarityBoost *float64 `json:"similarity_boost,omitempty"`
	Style           *float64 `json:"style,omitempty"`
	UseSpeakerBoost *bool    `json:"use_speaker_boost,omitempty"`
}

// IsZero reports whether no setting is given.
func (s STSVoiceSettings) IsZero() bool {
	return s.Stability == nil && s.SimilarityBoost == nil && s.Style == nil && s.UseSpeakerBoost == nil
}

// VoiceChangeRequest is a speech-to-speech request for POST /v1/voice-changer/{voice_id}.
type VoiceChangeRequest struct {
	Audio                 string // local recording
	ModelID               string // empty = API default (eleven_english_sts_v2)
	Settings              STSVoiceSettings
	Seed                  *int64
	RemoveBackgroundNoise bool
}

// VoiceChange re-voices a recording with voiceID and returns MP3 bytes.
func (c *Client) VoiceChange(ctx context.Context, voiceID string, req VoiceChangeRequest, cache bool) (*Response, error) {
	if strings.TrimSpace(voiceID) == "" {
		return nil, errors.New("no voice_id")
	}
	fields := map[string]string{}
	if req.ModelID != "" {
		fields["model_id"] = req.ModelID
	}
	if !req.Settings.IsZero() {
		b, err := json.Marshal(req.Settings)
		if err != nil {
			return nil, err
		}
		fields["voice_settings"] = string(b)
	}
	if req.Seed != nil {
		if *req.Seed < 0 || *req.Seed > 4294967295 {
			return nil, errors.New("seed must be between 0 and 4294967295")
		}
		fields["seed"] = strconv.FormatInt(*req.Seed, 10)
	}
	if req.RemoveBackgroundNoise {
		fields["remove_background_noise"] = "true"
	}
	q := url.Values{"output_format": {DefaultFormat}}
	return c.DoMultipart(ctx, "/v1/voice-changer/"+url.PathEscape(voiceID), q, fields, []FilePart{{Field: "audio", Path: req.Audio}}, cache)
}

// IsolateAudio strips background noise and music from a recording and returns MP3 bytes.
// The endpoint takes no output_format; it always answers audio/mpeg.
func (c *Client) IsolateAudio(ctx context.Context, audioPath string, cache bool) (*Response, error) {
	return c.DoMultipart(ctx, "/v1/audio-isolation", nil, nil, []FilePart{{Field: "audio", Path: audioPath}}, cache)
}
