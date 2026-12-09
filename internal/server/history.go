package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

const (
	hiDir          = "history"
	hiPreviewChars = 80
	hiMaxIDs       = 50 // per download/delete call
	hiDefaultPage  = 20
)

type historyIn struct {
	Action        string   `json:"action" jsonschema:"list, get, download or delete"`
	IDs           []string `json:"ids,omitempty" jsonschema:"history item ids (get, download, delete; up to 50)"`
	PageSize      int      `json:"page_size,omitempty" jsonschema:"list: items per page, 1-1000 (default 20)"`
	Cursor        string   `json:"cursor,omitempty" jsonschema:"list: next_cursor from the previous page"`
	VoiceID       string   `json:"voice_id,omitempty" jsonschema:"list: only this voice"`
	ModelID       string   `json:"model_id,omitempty" jsonschema:"list: only this model"`
	Search        string   `json:"search,omitempty" jsonschema:"list: text search"`
	Source        string   `json:"source,omitempty" jsonschema:"list: TTS, STS or Flows"`
	SortDirection string   `json:"sort_direction,omitempty" jsonschema:"list: desc (newest first, default) or asc"`
	After         string   `json:"after,omitempty" jsonschema:"list: on or after this date (YYYY-MM-DD or RFC 3339)"`
	Before        string   `json:"before,omitempty" jsonschema:"list: before this date (YYYY-MM-DD or RFC 3339)"`
	OutputDir     string   `json:"output_dir,omitempty" jsonschema:"download: folder (default <output>/history)"`
	Confirm       bool     `json:"confirm,omitempty" jsonschema:"delete: required; deleting cannot be undone"`
}

// historyRow is a compact history item.
type historyRow struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	Voice  string `json:"voice,omitempty"`
	Model  string `json:"model,omitempty"`
	Source string `json:"source,omitempty"`
	Chars  int    `json:"chars"`
	Text   string `json:"text,omitempty"`
}

// historyDetail is the get action's view of one item.
type historyDetail struct {
	historyRow
	VoiceID      string         `json:"voice_id,omitempty"`
	State        string         `json:"state,omitempty"`
	ContentType  string         `json:"content_type,omitempty"`
	OutputFormat string         `json:"output_format,omitempty"`
	Settings     map[string]any `json:"settings,omitempty"`
	FullText     string         `json:"full_text,omitempty"`
}

type historyFile struct {
	ID   string `json:"id"`
	File string `json:"file"`
}

type historyFail struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

type historyOut struct {
	Status     string          `json:"status"`
	Items      []historyRow    `json:"items,omitempty"`
	Details    []historyDetail `json:"details,omitempty"`
	Files      []historyFile   `json:"files,omitempty"`
	Deleted    []string        `json:"deleted,omitempty"`
	Failed     []historyFail   `json:"failed,omitempty"`
	HasMore    bool            `json:"has_more,omitempty"`
	NextCursor string          `json:"next_cursor,omitempty"`
	Note       string          `json:"note,omitempty"`
}

func hiDate(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).Local().Format("2006-01-02 15:04")
}

func hiPreview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func hiRow(h eleven.HistoryItem) historyRow {
	return historyRow{ID: h.ID, Date: hiDate(h.DateUnix), Voice: h.Voice(), Model: h.ModelID, Source: h.Source,
		Chars: h.Characters(), Text: hiPreview(h.FullText(), hiPreviewChars)}
}

// hiParseDate reads YYYY-MM-DD (local midnight) or RFC 3339 as unix seconds; "" is 0.
func hiParseDate(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Unix(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix(), nil
	}
	return 0, fmt.Errorf("date %q: use YYYY-MM-DD or RFC 3339", s)
}

// hiIDs trims, de-duplicates and bounds the ids.
func hiIDs(ids []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("ids is required")
	}
	if len(out) > hiMaxIDs {
		return nil, fmt.Errorf("at most %d ids per call, got %d", hiMaxIDs, len(out))
	}
	return out, nil
}

// hiFileStem is "YYYY-MM-DD_HHMMSS_voice_text-slug" for a downloaded item.
func hiFileStem(h eleven.HistoryItem) string {
	parts := []string{}
	if h.DateUnix > 0 {
		parts = append(parts, time.Unix(h.DateUnix, 0).Local().Format("2006-01-02_150405"))
	}
	for _, s := range []string{hiSlug(h.Voice(), 24), hiSlug(h.FullText(), 40)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) < 2 {
		parts = append(parts, hiSlug(h.ID, 40))
	}
	return nameOr(strings.Join(parts, "_"), "history")
}

// hiSlug lowercases s to [a-z0-9_], at most n bytes, without the timestamp slug() adds.
func hiSlug(s string, n int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if b.Len() >= n {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "_"):
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// hiWriteNew writes b to dir/stem+ext, or stem_2, stem_3… if taken; never overwrites (O_EXCL).
func hiWriteNew(dir, stem, ext string, b []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for i := 1; i < 1000; i++ {
		name := stem
		if i > 1 {
			name = fmt.Sprintf("%s_%d", stem, i)
		}
		p := filepath.Join(dir, name+ext)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(b); err != nil {
			f.Close()
			_ = os.Remove(p)
			return "", fmt.Errorf("saving %s: %w", p, err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(p)
			return "", fmt.Errorf("saving %s: %w", p, err)
		}
		return p, nil
	}
	return "", fmt.Errorf("no free file name for %s in %s", stem+ext, dir)
}

func (a *App) history(ctx context.Context, in historyIn) (*historyOut, error) {
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "list":
		return a.historyList(ctx, in)
	case "get":
		return a.historyGet(ctx, in)
	case "download":
		return a.historyDownload(ctx, in)
	case "delete":
		return a.historyDelete(ctx, in)
	}
	return nil, fmt.Errorf("unknown action %q: use list, get, download or delete", in.Action)
}

func (a *App) historyList(ctx context.Context, in historyIn) (*historyOut, error) {
	after, err := hiParseDate(in.After)
	if err != nil {
		return nil, err
	}
	before, err := hiParseDate(in.Before)
	if err != nil {
		return nil, err
	}
	q := eleven.HistoryQuery{PageSize: in.PageSize, StartAfter: in.Cursor, VoiceID: in.VoiceID, ModelID: in.ModelID,
		Search: in.Search, Source: in.Source, SortDirection: in.SortDirection, DateAfter: after, DateBefore: before}
	if q.PageSize == 0 {
		q.PageSize = hiDefaultPage
	}
	p, err := a.Client.ListHistory(ctx, q)
	if err != nil {
		return nil, err
	}
	out := &historyOut{Status: "ok", Items: make([]historyRow, 0, len(p.History)), HasMore: p.HasMore}
	for _, h := range p.History {
		out.Items = append(out.Items, hiRow(h))
	}
	if p.HasMore {
		out.NextCursor = p.LastHistoryItemID
		if out.NextCursor == "" && len(p.History) > 0 {
			out.NextCursor = p.History[len(p.History)-1].ID
		}
	}
	if len(out.Items) == 0 {
		out.Note = "no history items match"
	}
	return out, nil
}

func (a *App) historyGet(ctx context.Context, in historyIn) (*historyOut, error) {
	ids, err := hiIDs(in.IDs)
	if err != nil {
		return nil, err
	}
	out := &historyOut{Status: "ok"}
	for _, id := range ids {
		h, err := a.Client.GetHistoryItem(ctx, id)
		if err != nil {
			out.Failed = append(out.Failed, historyFail{id, err.Error()})
			continue
		}
		out.Details = append(out.Details, historyDetail{historyRow: hiRow(*h), VoiceID: h.VoiceID, State: h.State,
			ContentType: h.ContentType, OutputFormat: h.OutputFormat, Settings: h.Settings, FullText: h.FullText()})
	}
	if len(out.Details) == 0 {
		out.Status = "failed"
	}
	return out, nil
}

func (a *App) historyDownload(ctx context.Context, in historyIn) (*historyOut, error) {
	ids, err := hiIDs(in.IDs)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(a.Cfg.OutputDir, hiDir)
	if in.OutputDir != "" {
		dir = a.dir(in.OutputDir)
	}
	out := &historyOut{Status: "ok"}
	for _, id := range ids {
		if ctx.Err() != nil {
			out.Status, out.Note = "cancelled", "Cancelled part-way; the items listed were already done."
			break
		}
		h, err := a.Client.GetHistoryItem(ctx, id)
		if err != nil {
			out.Failed = append(out.Failed, historyFail{id, err.Error()})
			continue
		}
		b, err := a.Client.HistoryAudio(ctx, id)
		if err != nil {
			out.Failed = append(out.Failed, historyFail{id, err.Error()})
			continue
		}
		p, err := hiWriteNew(dir, hiFileStem(*h), h.AudioExt(), b)
		if err != nil {
			out.Failed = append(out.Failed, historyFail{id, err.Error()})
			continue
		}
		out.Files = append(out.Files, historyFile{id, p})
	}
	switch {
	case len(out.Files) == 0:
		out.Status = "failed"
	case len(out.Failed) > 0:
		out.Status = "partial"
	}
	return out, nil
}

func (a *App) historyDelete(ctx context.Context, in historyIn) (*historyOut, error) {
	ids, err := hiIDs(in.IDs)
	if err != nil {
		return nil, err
	}
	if !in.Confirm {
		out := &historyOut{Status: "needs_confirm"}
		for _, id := range ids {
			h, err := a.Client.GetHistoryItem(ctx, id)
			if err != nil {
				out.Failed = append(out.Failed, historyFail{id, err.Error()})
				continue
			}
			out.Items = append(out.Items, hiRow(*h))
		}
		if len(out.Items) == 0 {
			out.Status = "failed"
			out.Note = "none of these history items could be found; nothing to delete"
			return out, nil
		}
		out.Note = fmt.Sprintf("Nothing deleted yet. Call again with confirm:true to permanently delete these %d history item(s) and their audio; this cannot be undone.", len(out.Items))
		return out, nil
	}
	out := &historyOut{Status: "ok"}
	for _, id := range ids {
		if ctx.Err() != nil {
			out.Status, out.Note = "cancelled", "Cancelled part-way; the items listed were already done."
			break
		}
		if err := a.Client.DeleteHistoryItem(ctx, id); err != nil {
			out.Failed = append(out.Failed, historyFail{id, err.Error()})
			continue
		}
		out.Deleted = append(out.Deleted, id)
	}
	switch {
	case len(out.Deleted) == 0:
		out.Status = "failed"
	case len(out.Failed) > 0:
		out.Status = "partial"
	}
	return out, nil
}

// addHistoryTools registers history.
func (a *App) addHistoryTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "history", Description: "Your ElevenLabs speech generation history. action list (filters; returns id, date, voice, model, chars, text preview and next_cursor), get (details by ids), download (saves the audio of ids under <output>/history, never overwrites), delete (by ids; needs confirm:true, cannot be undone). Nothing here is billed."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, *historyOut, error) {
			out, err := a.history(ctx, in)
			return nil, out, err
		})
}
