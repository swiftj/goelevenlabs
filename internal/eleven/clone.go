package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// CloneMaxFiles is the most samples one Instant Voice Clone request sends.
const CloneMaxFiles = 25

// CloneRequest is POST /v1/voices/add (Instant Voice Cloning) from local samples.
type CloneRequest struct {
	Name                  string
	Files                 []string // local audio samples, sent as repeated "files" parts
	RemoveBackgroundNoise bool
	Description           string
	Labels                map[string]string // e.g. language, accent, gender, age
}

// LibraryVoiceMatch is set when the samples match a protected Voice Library voice.
type LibraryVoiceMatch struct {
	LibraryVoiceID string `json:"library_voice_id"`
	PublicOwnerID  string `json:"public_owner_id"`
}

// CloneResult is AddVoiceIVCResponseModel.
type CloneResult struct {
	VoiceID              string             `json:"voice_id"`
	RequiresVerification bool               `json:"requires_verification"`
	LibraryVoiceMatch    *LibraryVoiceMatch `json:"library_voice_match,omitempty"`
}

// Fields returns the multipart text fields for the request.
func (r CloneRequest) Fields() (map[string]string, error) {
	if strings.TrimSpace(r.Name) == "" {
		return nil, errors.New("name is required")
	}
	f := map[string]string{"name": r.Name, "remove_background_noise": strconv.FormatBool(r.RemoveBackgroundNoise)}
	if r.Description != "" {
		f["description"] = r.Description
	}
	if len(r.Labels) > 0 {
		b, err := json.Marshal(r.Labels)
		if err != nil {
			return nil, err
		}
		f["labels"] = string(b)
	}
	return f, nil
}

// CloneVoice creates an Instant Voice Clone on the account. It is never cached: every call
// creates a new voice.
func (c *Client) CloneVoice(ctx context.Context, r CloneRequest) (*CloneResult, error) {
	fields, err := r.Fields()
	if err != nil {
		return nil, err
	}
	if len(r.Files) == 0 || len(r.Files) > CloneMaxFiles {
		return nil, fmt.Errorf("give 1-%d sample files (got %d)", CloneMaxFiles, len(r.Files))
	}
	parts := make([]FilePart, len(r.Files))
	for i, p := range r.Files {
		parts[i] = FilePart{Field: "files", Path: p}
	}
	resp, err := c.DoMultipart(ctx, "/v1/voices/add", nil, fields, parts, false)
	if err != nil {
		return nil, err
	}
	var out CloneResult
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("voices/add: unexpected response: %w", err)
	}
	if out.VoiceID == "" {
		return nil, errors.New("voices/add returned no voice_id")
	}
	return &out, nil
}
