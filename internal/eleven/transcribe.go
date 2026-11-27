package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// DefaultSTTModel is the speech-to-text model used when none is given.
const DefaultSTTModel = "scribe_v2"

// STTRequest is a synchronous POST /v1/speech-to-text for a local file.
type STTRequest struct {
	File                  string // local audio or video file
	ModelID               string // default DefaultSTTModel
	LanguageCode          string // ISO-639-1/3; empty = auto-detect
	Diarize               bool
	NumSpeakers           int    // 1-32; 0 = model maximum
	TagAudioEvents        *bool  // nil = API default (true)
	TimestampsGranularity string // none | word | character; empty = API default (word)
}

// STTWord is one token of a transcript: a word, a spacing or an audio event.
type STTWord struct {
	Text      string   `json:"text"`
	Start     *float64 `json:"start,omitempty"`
	End       *float64 `json:"end,omitempty"`
	Type      string   `json:"type"`
	SpeakerID string   `json:"speaker_id,omitempty"`
}

// STTResult is the single-channel transcript response.
type STTResult struct {
	LanguageCode        string    `json:"language_code"`
	LanguageProbability float64   `json:"language_probability"`
	Text                string    `json:"text"`
	Words               []STTWord `json:"words"`
	AudioDurationSecs   *float64  `json:"audio_duration_secs,omitempty"`
	TranscriptionID     string    `json:"transcription_id,omitempty"`
}

// Fields returns the multipart form fields for the request (always synchronous).
func (r STTRequest) Fields() (map[string]string, error) {
	f := map[string]string{"model_id": r.ModelID, "webhook": "false"}
	if f["model_id"] == "" {
		f["model_id"] = DefaultSTTModel
	}
	if r.LanguageCode != "" {
		f["language_code"] = r.LanguageCode
	}
	if r.Diarize {
		f["diarize"] = "true"
	}
	if r.NumSpeakers != 0 {
		if r.NumSpeakers < 1 || r.NumSpeakers > 32 {
			return nil, fmt.Errorf("num_speakers must be 1-32, got %d", r.NumSpeakers)
		}
		f["num_speakers"] = strconv.Itoa(r.NumSpeakers)
	}
	if r.TagAudioEvents != nil {
		f["tag_audio_events"] = strconv.FormatBool(*r.TagAudioEvents)
	}
	switch r.TimestampsGranularity {
	case "":
	case "none", "word", "character":
		f["timestamps_granularity"] = r.TimestampsGranularity
	default:
		return nil, fmt.Errorf("timestamps must be none, word or character, got %q", r.TimestampsGranularity)
	}
	return f, nil
}

// Transcribe sends a local file for synchronous transcription. The raw response is
// returned too so callers can keep it.
func (c *Client) Transcribe(ctx context.Context, r STTRequest, cacheable bool) (*STTResult, *Response, error) {
	fields, err := r.Fields()
	if err != nil {
		return nil, nil, err
	}
	resp, err := c.DoMultipart(ctx, "/v1/speech-to-text", nil, fields, []FilePart{{Field: "file", Path: r.File}}, cacheable)
	if err != nil {
		return nil, nil, err
	}
	var probe struct {
		Transcripts json.RawMessage `json:"transcripts"`
		Words       json.RawMessage `json:"words"`
	}
	if err := json.Unmarshal(resp.Body, &probe); err != nil {
		c.Drop(resp)
		return nil, nil, fmt.Errorf("speech-to-text: unexpected response: %w", err)
	}
	if len(probe.Transcripts) > 0 {
		c.Drop(resp)
		return nil, nil, errors.New("speech-to-text returned a multichannel response, which is not supported")
	}
	if len(probe.Words) == 0 {
		c.Drop(resp)
		return nil, nil, errors.New("speech-to-text returned no transcript (asynchronous/webhook response?)")
	}
	var out STTResult
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		c.Drop(resp)
		return nil, nil, fmt.Errorf("speech-to-text: %w", err)
	}
	return &out, resp, nil
}

// AlignWord is one word of a forced alignment.
type AlignWord struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Loss  float64 `json:"loss"`
}

// AlignResult is the forced-alignment response (characters omitted).
type AlignResult struct {
	Words []AlignWord `json:"words"`
	Loss  float64     `json:"loss"`
}

// Align force-aligns known text to a local audio file (POST /v1/forced-alignment).
func (c *Client) Align(ctx context.Context, file, text string, cacheable bool) (*AlignResult, *Response, error) {
	if text == "" {
		return nil, nil, errors.New("no text to align")
	}
	resp, err := c.DoMultipart(ctx, "/v1/forced-alignment", nil, map[string]string{"text": text}, []FilePart{{Field: "file", Path: file}}, cacheable)
	if err != nil {
		return nil, nil, err
	}
	var out AlignResult
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		c.Drop(resp)
		return nil, nil, fmt.Errorf("forced-alignment: unexpected response: %w", err)
	}
	return &out, resp, nil
}
