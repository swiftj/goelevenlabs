package eleven

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HistoryDialogueLine is one voice/text pair of a dialogue history item.
type HistoryDialogueLine struct {
	Text      string `json:"text"`
	VoiceID   string `json:"voice_id"`
	VoiceName string `json:"voice_name"`
}

// HistoryItem is a speech history item (SpeechHistoryItemResponseModel).
type HistoryItem struct {
	ID            string                `json:"history_item_id"`
	RequestID     string                `json:"request_id,omitempty"`
	VoiceID       string                `json:"voice_id,omitempty"`
	VoiceName     string                `json:"voice_name,omitempty"`
	VoiceCategory string                `json:"voice_category,omitempty"`
	ModelID       string                `json:"model_id,omitempty"`
	Text          string                `json:"text,omitempty"`
	DateUnix      int64                 `json:"date_unix"`
	CharsFrom     int                   `json:"character_count_change_from"`
	CharsTo       int                   `json:"character_count_change_to"`
	ContentType   string                `json:"content_type,omitempty"`
	State         string                `json:"state,omitempty"`
	Settings      map[string]any        `json:"settings,omitempty"`
	Source        string                `json:"source,omitempty"`
	OutputFormat  string                `json:"output_format,omitempty"`
	Dialogue      []HistoryDialogueLine `json:"dialogue,omitempty"`
}

// Characters is the character count this item used.
func (h HistoryItem) Characters() int {
	if d := h.CharsTo - h.CharsFrom; d > 0 {
		return d
	}
	return 0
}

// Voice is the voice name, or the distinct dialogue voices joined with " + ".
func (h HistoryItem) Voice() string {
	if h.VoiceName != "" || len(h.Dialogue) == 0 {
		return h.VoiceName
	}
	var names []string
	seen := map[string]bool{}
	for _, d := range h.Dialogue {
		if d.VoiceName != "" && !seen[d.VoiceName] {
			seen[d.VoiceName] = true
			names = append(names, d.VoiceName)
		}
	}
	return strings.Join(names, " + ")
}

// FullText is the text, or the dialogue lines as "Voice: text" joined by newlines.
func (h HistoryItem) FullText() string {
	if h.Text != "" || len(h.Dialogue) == 0 {
		return h.Text
	}
	lines := make([]string, 0, len(h.Dialogue))
	for _, d := range h.Dialogue {
		if d.VoiceName != "" {
			lines = append(lines, d.VoiceName+": "+d.Text)
		} else {
			lines = append(lines, d.Text)
		}
	}
	return strings.Join(lines, "\n")
}

// AudioExt guesses the audio file extension from the content type and output format.
func (h HistoryItem) AudioExt() string {
	ct := strings.ToLower(h.ContentType)
	of := strings.ToLower(h.OutputFormat)
	switch {
	case strings.Contains(ct, "mpeg"), strings.Contains(ct, "mp3"), strings.HasPrefix(of, "mp3"):
		return ".mp3"
	case strings.Contains(ct, "wav"), strings.HasPrefix(of, "wav"):
		return ".wav"
	case strings.Contains(ct, "opus"), strings.HasPrefix(of, "opus"):
		return ".opus"
	case strings.Contains(ct, "ogg"):
		return ".ogg"
	case strings.HasPrefix(of, "pcm"), strings.Contains(ct, "pcm"):
		return ".pcm"
	case strings.HasPrefix(of, "ulaw"), strings.Contains(ct, "basic"):
		return ".ulaw"
	case strings.HasPrefix(of, "alaw"):
		return ".alaw"
	}
	return ".mp3"
}

// HistoryPage is GET /v1/history's response.
type HistoryPage struct {
	History           []HistoryItem `json:"history"`
	LastHistoryItemID string        `json:"last_history_item_id,omitempty"`
	HasMore           bool          `json:"has_more"`
	ScannedUntil      *int64        `json:"scanned_until,omitempty"`
}

// HistoryQuery filters GET /v1/history. Zero values are omitted.
type HistoryQuery struct {
	PageSize      int    // 1-1000; API default 100
	StartAfter    string // start_after_history_item_id (pagination cursor)
	VoiceID       string
	ModelID       string
	Search        string
	Source        string // TTS | STS | Flows
	SortDirection string // asc | desc
	DateAfter     int64  // unix seconds, inclusive
	DateBefore    int64  // unix seconds, exclusive
}

// Values validates the query and returns its URL parameters.
func (q HistoryQuery) Values() (url.Values, error) {
	v := url.Values{}
	if q.PageSize != 0 {
		if q.PageSize < 1 || q.PageSize > 1000 {
			return nil, fmt.Errorf("page_size must be 1-1000, got %d", q.PageSize)
		}
		v.Set("page_size", strconv.Itoa(q.PageSize))
	}
	set := func(k, s string) {
		if s = strings.TrimSpace(s); s != "" {
			v.Set(k, s)
		}
	}
	set("start_after_history_item_id", q.StartAfter)
	set("voice_id", q.VoiceID)
	set("model_id", q.ModelID)
	set("search", q.Search)
	if s := strings.TrimSpace(q.Source); s != "" {
		switch strings.ToLower(s) {
		case "tts":
			s = "TTS"
		case "sts":
			s = "STS"
		case "flows":
			s = "Flows"
		default:
			return nil, fmt.Errorf("source must be TTS, STS or Flows, got %q", s)
		}
		v.Set("source", s)
	}
	if s := strings.ToLower(strings.TrimSpace(q.SortDirection)); s != "" {
		if s != "asc" && s != "desc" {
			return nil, fmt.Errorf("sort_direction must be asc or desc, got %q", q.SortDirection)
		}
		v.Set("sort_direction", s)
	}
	if q.DateAfter > 0 {
		v.Set("date_after_unix", strconv.FormatInt(q.DateAfter, 10))
	}
	if q.DateBefore > 0 {
		v.Set("date_before_unix", strconv.FormatInt(q.DateBefore, 10))
	}
	return v, nil
}

func historyPath(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("history item id is empty")
	}
	return "/v1/history/" + url.PathEscape(id), nil
}

// ListHistory fetches one page of speech history (never cached).
func (c *Client) ListHistory(ctx context.Context, q HistoryQuery) (*HistoryPage, error) {
	v, err := q.Values()
	if err != nil {
		return nil, err
	}
	var p HistoryPage
	if err := c.GetJSON(ctx, "/v1/history", v, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// GetHistoryItem fetches one history item's details (never cached).
func (c *Client) GetHistoryItem(ctx context.Context, id string) (*HistoryItem, error) {
	p, err := historyPath(id)
	if err != nil {
		return nil, err
	}
	var h HistoryItem
	if err := c.GetJSON(ctx, p, nil, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// HistoryAudio downloads a history item's audio (free; never cached).
func (c *Client) HistoryAudio(ctx context.Context, id string) ([]byte, error) {
	p, err := historyPath(id)
	if err != nil {
		return nil, err
	}
	r, err := c.Do(ctx, http.MethodGet, p+"/audio", nil, nil, false)
	if err != nil {
		return nil, err
	}
	if len(r.Body) == 0 {
		return nil, fmt.Errorf("history item %s returned no audio", id)
	}
	return r.Body, nil
}

// DeleteHistoryItem permanently deletes a history item.
func (c *Client) DeleteHistoryItem(ctx context.Context, id string) error {
	p, err := historyPath(id)
	if err != nil {
		return err
	}
	r, err := c.Do(ctx, http.MethodDelete, p, nil, nil, false)
	if err != nil {
		return err
	}
	var st struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(r.Body, &st) == nil && st.Status != "" && st.Status != "ok" {
		return fmt.Errorf("deleting history item %s: status %q", id, st.Status)
	}
	return nil
}
