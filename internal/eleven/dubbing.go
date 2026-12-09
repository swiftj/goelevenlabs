package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// DubRequest is one POST /v1/dubbing job: a local file or a public URL dubbed into one language.
type DubRequest struct {
	File                string // local audio/video file (or SourceURL)
	SourceURL           string
	TargetLang          string // ISO-639-1/3, required
	SourceLang          string // default "auto"
	Name                string
	NumSpeakers         int // 0 = auto-detect
	Watermark           bool
	HighestResolution   bool
	DropBackgroundAudio bool
	DisableVoiceCloning bool
	StartTime           *int // seconds into the source
	EndTime             *int
}

// Fields returns the multipart form fields and validates the request.
func (r DubRequest) Fields() (map[string]string, error) {
	if (r.File == "") == (r.SourceURL == "") {
		return nil, errors.New("give exactly one of file or source_url")
	}
	if r.SourceURL != "" {
		u, err := url.Parse(r.SourceURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("source_url must be an http(s) URL, got %q", r.SourceURL)
		}
	}
	if strings.TrimSpace(r.TargetLang) == "" {
		return nil, errors.New("a target language is required")
	}
	if r.NumSpeakers < 0 || r.NumSpeakers > 32 {
		return nil, fmt.Errorf("num_speakers must be 0 (auto) to 32, got %d", r.NumSpeakers)
	}
	if r.StartTime != nil && *r.StartTime < 0 || r.EndTime != nil && *r.EndTime <= 0 {
		return nil, errors.New("start/end times must be positive seconds")
	}
	if r.StartTime != nil && r.EndTime != nil && *r.EndTime <= *r.StartTime {
		return nil, errors.New("end time must be after start time")
	}
	f := map[string]string{
		"target_lang": strings.TrimSpace(r.TargetLang),
		"source_lang": "auto",
		"mode":        "automatic",
	}
	if s := strings.TrimSpace(r.SourceLang); s != "" {
		f["source_lang"] = s
	}
	if r.SourceURL != "" {
		f["source_url"] = r.SourceURL
	}
	if r.Name != "" {
		f["name"] = r.Name
	}
	if r.NumSpeakers > 0 {
		f["num_speakers"] = strconv.Itoa(r.NumSpeakers)
	}
	setBool := func(k string, v bool) {
		if v {
			f[k] = "true"
		}
	}
	setBool("watermark", r.Watermark)
	setBool("highest_resolution", r.HighestResolution)
	setBool("drop_background_audio", r.DropBackgroundAudio)
	setBool("disable_voice_cloning", r.DisableVoiceCloning)
	if r.StartTime != nil {
		f["start_time"] = strconv.Itoa(*r.StartTime)
	}
	if r.EndTime != nil {
		f["end_time"] = strconv.Itoa(*r.EndTime)
	}
	return f, nil
}

// DubStarted is the POST /v1/dubbing response.
type DubStarted struct {
	DubbingID           string  `json:"dubbing_id"`
	ExpectedDurationSec float64 `json:"expected_duration_sec"`
}

// StartDub creates a dubbing job. It is billed and never cached or retried after a
// timeout/5xx (DoMultipart is a billed request).
func (c *Client) StartDub(ctx context.Context, r DubRequest) (*DubStarted, error) {
	fields, err := r.Fields()
	if err != nil {
		return nil, err
	}
	var files []FilePart
	if r.File != "" {
		files = []FilePart{{Field: "file", Path: r.File}}
	}
	resp, err := c.DoMultipart(ctx, "/v1/dubbing", nil, fields, files, false)
	if err != nil {
		return nil, err
	}
	var out DubStarted
	if err := json.Unmarshal(resp.Body, &out); err != nil || out.DubbingID == "" {
		return nil, fmt.Errorf("dubbing: unexpected response (the job may still have started; check dub list): %.300s", resp.Body)
	}
	return &out, nil
}

// DubMedia is the media metadata of a dub.
type DubMedia struct {
	ContentType string  `json:"content_type"`
	Duration    float64 `json:"duration"`
}

// Dub is GET /v1/dubbing/{id} (also one row of the list).
type Dub struct {
	DubbingID       string    `json:"dubbing_id"`
	Name            string    `json:"name"`
	Status          string    `json:"status"`
	SourceLanguage  *string   `json:"source_language"`
	TargetLanguages []string  `json:"target_languages"`
	Editable        bool      `json:"editable"`
	CreatedAt       string    `json:"created_at"`
	MediaMetadata   *DubMedia `json:"media_metadata"`
	Error           *string   `json:"error"`
}

// DubPage is GET /v1/dubbing.
type DubPage struct {
	Dubs       []Dub   `json:"dubs"`
	NextCursor *string `json:"next_cursor"`
	HasMore    bool    `json:"has_more"`
}

func dubPath(id string, rest ...string) string {
	p := "/v1/dubbing/" + url.PathEscape(id)
	for _, s := range rest {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// GetDub fetches a dub's status.
func (c *Client) GetDub(ctx context.Context, id string) (*Dub, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("dubbing_id is required")
	}
	var d Dub
	if err := c.GetJSON(ctx, dubPath(id), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// ListDubs lists dubs, newest first. status may be "", dubbing, dubbed or failed.
func (c *Client) ListDubs(ctx context.Context, pageSize int, cursor, status string) (*DubPage, error) {
	q := url.Values{}
	if pageSize > 0 {
		q.Set("page_size", strconv.Itoa(min(pageSize, 200)))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	switch status {
	case "":
	case "dubbing", "dubbed", "failed":
		q.Set("dubbing_status", status)
	default:
		return nil, fmt.Errorf("status filter must be dubbing, dubbed or failed, got %q", status)
	}
	var p DubPage
	if err := c.GetJSON(ctx, "/v1/dubbing", q, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// DeleteDub deletes a dubbing project.
func (c *Client) DeleteDub(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("dubbing_id is required")
	}
	_, err := c.Do(ctx, http.MethodDelete, dubPath(id), nil, nil, false)
	return err
}

// StreamDub streams the dubbed audio (MP3) or video (MP4) for one language to w, without
// holding it in memory and without retries (the caller can ask again).
func (c *Client) StreamDub(ctx context.Context, id, lang string, w io.Writer) (int64, error) {
	return c.streamTo(ctx, http.MethodGet, dubPath(id, "audio", lang), nil, w)
}

// DubFile downloads the dubbed audio (MP3) or video (MP4) for one language. Never cached.
func (c *Client) DubFile(ctx context.Context, id, lang string) ([]byte, error) {
	r, err := c.Do(ctx, http.MethodGet, dubPath(id, "audio", lang), nil, nil, false)
	if err != nil {
		return nil, err
	}
	return r.Body, nil
}

// DubSRT fetches the SRT subtitles for one language ("source" for the original). It uses
// the current transcripts endpoint and falls back to the deprecated one on 404/405.
func (c *Client) DubSRT(ctx context.Context, id, lang string) (string, error) {
	r, err := c.Do(ctx, http.MethodGet, dubPath(id, "transcripts", lang, "format", "srt"), nil, nil, false)
	if err == nil {
		var t struct {
			SRT *string `json:"srt"`
		}
		if json.Unmarshal(r.Body, &t) == nil && t.SRT != nil {
			return *t.SRT, nil
		}
		return "", errors.New("transcript response had no srt")
	}
	var ae *APIError
	if !errors.As(err, &ae) || (ae.Status != http.StatusNotFound && ae.Status != http.StatusMethodNotAllowed) {
		return "", err
	}
	r, err2 := c.Do(ctx, http.MethodGet, dubPath(id, "transcript", lang), url.Values{"format_type": {"srt"}}, nil, false)
	if err2 != nil {
		return "", err
	}
	var s string
	if json.Unmarshal(r.Body, &s) == nil { // a JSON-encoded string
		return s, nil
	}
	return string(r.Body), nil
}

// MediaExt guesses a file extension from the first bytes of a downloaded dub.
func MediaExt(b []byte) string {
	switch {
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		return ".mp4"
	case len(b) >= 4 && string(b[:4]) == "\x1a\x45\xdf\xa3":
		return ".webm"
	case len(b) >= 3 && string(b[:3]) == "ID3", len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0:
		return ".mp3"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return ".wav"
	}
	return ".bin"
}
