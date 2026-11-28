package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// VoiceRemixRequest asks for variations of an existing voice (VoiceRemixRequestModel).
type VoiceRemixRequest struct {
	Description        string   `json:"voice_description"`
	Text               string   `json:"text,omitempty"`
	AutoText           bool     `json:"auto_generate_text,omitempty"`
	Loudness           *float64 `json:"loudness,omitempty"`
	Seed               *int64   `json:"seed,omitempty"`
	GuidanceScale      *float64 `json:"guidance_scale,omitempty"`
	PromptStrength     *float64 `json:"prompt_strength,omitempty"`
	SessionID          string   `json:"remixing_session_id,omitempty"`
	SessionIterationID string   `json:"remixing_session_iteration_id,omitempty"`
}

// RemixVoice returns previews of voiceID changed as described, plus the text they speak.
// The response is the same VoicePreviewsResponseModel as DesignVoice; previews are kept
// with SaveDesignedVoice (POST /v1/text-to-voice).
func (c *Client) RemixVoice(ctx context.Context, voiceID string, req VoiceRemixRequest, cache bool) ([]VoicePreview, string, bool, error) {
	if voiceID == "" {
		return nil, "", false, errors.New("voice_id is required")
	}
	r, err := c.Do(ctx, http.MethodPost, "/v1/text-to-voice/"+url.PathEscape(voiceID)+"/remix", url.Values{"output_format": {DefaultFormat}}, req, cache)
	if err != nil {
		return nil, "", false, err
	}
	var out struct {
		Previews []VoicePreview `json:"previews"`
		Text     string         `json:"text"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		return nil, "", false, err
	}
	return out.Previews, out.Text, r.Cached, nil
}
