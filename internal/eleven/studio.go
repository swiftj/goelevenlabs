package eleven

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
)

// StudioCreationMeta is the progress of an asynchronous project creation (podcasts, imports).
type StudioCreationMeta struct {
	CreationProgress float64 `json:"creation_progress"`
	Status           string  `json:"status"` // draft | pending | creating | finished | failed
	Type             string  `json:"type"`
}

// StudioChapterStats counts converted and unconverted text in a chapter.
type StudioChapterStats struct {
	CharactersUnconverted  int  `json:"characters_unconverted"`
	CharactersConverted    int  `json:"characters_converted"`
	ParagraphsConverted    int  `json:"paragraphs_converted"`
	ParagraphsUnconverted  int  `json:"paragraphs_unconverted"`
	CreditsNeededToConvert *int `json:"credits_needed_to_convert,omitempty"`
}

// StudioChapter is one chapter of a Studio project (subset of ChapterResponseModel).
type StudioChapter struct {
	ChapterID           string              `json:"chapter_id"`
	Name                string              `json:"name"`
	State               string              `json:"state"` // default | converting
	ConversionProgress  *float64            `json:"conversion_progress,omitempty"`
	CanBeDownloaded     bool                `json:"can_be_downloaded"`
	LastConversionDate  *int64              `json:"last_conversion_date_unix,omitempty"`
	LastConversionError *string             `json:"last_conversion_error,omitempty"`
	Statistics          *StudioChapterStats `json:"statistics,omitempty"`
}

// StudioProject is a Studio project (subset of ProjectResponseModel / ProjectExtendedResponseModel).
type StudioProject struct {
	ProjectID          string              `json:"project_id"`
	Name               string              `json:"name"`
	State              string              `json:"state"` // creating | default | converting | in_queue
	CreateDate         int64               `json:"create_date_unix"`
	LastConversionDate *int64              `json:"last_conversion_date_unix,omitempty"`
	CanBeDownloaded    bool                `json:"can_be_downloaded"`
	DefaultModelID     string              `json:"default_model_id"`
	QualityPreset      string              `json:"quality_preset,omitempty"`
	SourceType         *string             `json:"source_type,omitempty"`
	Language           *string             `json:"language,omitempty"`
	CreationMeta       *StudioCreationMeta `json:"creation_meta,omitempty"`
	Chapters           []StudioChapter     `json:"chapters,omitempty"`
}

// StudioSnapshot is a rendered version of a project's audio.
type StudioSnapshot struct {
	ProjectSnapshotID string `json:"project_snapshot_id"`
	ProjectID         string `json:"project_id"`
	CreatedAt         int64  `json:"created_at_unix"`
	Name              string `json:"name"`
}

// StudioCreate is POST /v1/studio/projects (multipart). At most one of Document and URL.
type StudioCreate struct {
	Name                string
	Document            string // local file for from_document
	URL                 string // from_url
	TitleVoiceID        string
	ParagraphVoiceID    string
	ModelID             string
	QualityPreset       string // standard | high | ultra | ultra_lossless
	Language            string // ISO 639-1
	AutoConvert         bool
	VolumeNormalization bool
}

// QualityPresets are the values the Studio API accepts for quality_preset.
var QualityPresets = []string{"standard", "high", "ultra", "ultra_lossless"}

func validQuality(q string) error {
	if q == "" {
		return nil
	}
	for _, v := range QualityPresets {
		if q == v {
			return nil
		}
	}
	return fmt.Errorf("quality_preset must be one of standard, high, ultra, ultra_lossless; got %q", q)
}

// Fields returns the multipart form fields (files are added separately).
func (r StudioCreate) Fields() (map[string]string, error) {
	if r.Name == "" {
		return nil, errors.New("name is required")
	}
	if r.Document != "" && r.URL != "" {
		return nil, errors.New("give from_document or from_url, not both")
	}
	if err := validQuality(r.QualityPreset); err != nil {
		return nil, err
	}
	if r.Language != "" && len(r.Language) != 2 {
		return nil, fmt.Errorf("language must be a two-letter ISO 639-1 code, got %q", r.Language)
	}
	f := map[string]string{"name": r.Name, "auto_convert": fmt.Sprint(r.AutoConvert)}
	set := func(k, v string) {
		if v != "" {
			f[k] = v
		}
	}
	set("from_url", r.URL)
	set("default_title_voice_id", r.TitleVoiceID)
	set("default_paragraph_voice_id", r.ParagraphVoiceID)
	set("default_model_id", r.ModelID)
	set("quality_preset", r.QualityPreset)
	set("language", r.Language)
	if r.VolumeNormalization {
		f["volume_normalization"] = "true"
	}
	return f, nil
}

// CreateStudioProject creates a project. With AutoConvert the conversion is billed. Never
// cached, and never retried after a timeout or 5xx (a duplicate project could result).
func (c *Client) CreateStudioProject(ctx context.Context, r StudioCreate) (*StudioProject, error) {
	fields, err := r.Fields()
	if err != nil {
		return nil, err
	}
	var files []FilePart
	if r.Document != "" {
		files = []FilePart{{Field: "from_document", Path: r.Document}}
	}
	resp, err := c.DoMultipart(ctx, "/v1/studio/projects", nil, fields, files, false)
	if err != nil {
		return nil, err
	}
	return decodeProjectEnvelope(resp.Body, "create project")
}

// StudioPodcast is POST /v1/studio/podcasts. Exactly one of Text and URL.
type StudioPodcast struct {
	ModelID       string
	Mode          string // conversation | bulletin
	HostVoiceID   string
	GuestVoiceID  string // conversation only
	Text          string
	URL           string
	QualityPreset string
	DurationScale string // short | default | long
	Language      string
	Intro         string
	Outro         string
	Instructions  string
}

// Body builds the JSON request body.
func (r StudioPodcast) Body() (map[string]any, error) {
	if r.ModelID == "" {
		return nil, errors.New("model_id is required")
	}
	if r.HostVoiceID == "" {
		return nil, errors.New("a host voice is required")
	}
	var mode map[string]any
	switch r.Mode {
	case "", "conversation":
		if r.GuestVoiceID == "" {
			return nil, errors.New("conversation mode needs a guest voice (or use mode bulletin for a monologue)")
		}
		mode = map[string]any{"type": "conversation", "conversation": map[string]string{"host_voice_id": r.HostVoiceID, "guest_voice_id": r.GuestVoiceID}}
	case "bulletin":
		mode = map[string]any{"type": "bulletin", "bulletin": map[string]string{"host_voice_id": r.HostVoiceID}}
	default:
		return nil, fmt.Errorf("mode must be conversation or bulletin, got %q", r.Mode)
	}
	var source map[string]string
	switch {
	case r.Text != "" && r.URL != "":
		return nil, errors.New("give text or from_url for the podcast source, not both")
	case r.Text != "":
		source = map[string]string{"type": "text", "text": r.Text}
	case r.URL != "":
		source = map[string]string{"type": "url", "url": r.URL}
	default:
		return nil, errors.New("a podcast needs text, text_file or from_url as its source")
	}
	if err := validQuality(r.QualityPreset); err != nil {
		return nil, err
	}
	b := map[string]any{"model_id": r.ModelID, "mode": mode, "source": source}
	switch r.DurationScale {
	case "":
	case "short", "default", "long":
		b["duration_scale"] = r.DurationScale
	default:
		return nil, fmt.Errorf("duration must be short, default or long, got %q", r.DurationScale)
	}
	for k, v := range map[string]string{"quality_preset": r.QualityPreset, "language": r.Language, "intro": r.Intro, "outro": r.Outro, "instructions_prompt": r.Instructions} {
		if v != "" {
			b[k] = v
		}
	}
	return b, nil
}

// CreatePodcast creates and auto-converts a podcast project (billed; never retried after 5xx).
func (c *Client) CreatePodcast(ctx context.Context, r StudioPodcast) (*StudioProject, error) {
	body, err := r.Body()
	if err != nil {
		return nil, err
	}
	resp, err := c.billedJSON(ctx, http.MethodPost, "/v1/studio/podcasts", body)
	if err != nil {
		return nil, err
	}
	return decodeProjectEnvelope(resp.Body, "create podcast")
}

// billedJSON sends a POST that spends credits: not cached, and not retried after a
// timeout or 5xx because the work may already have started.
func (c *Client) billedJSON(ctx context.Context, method, path string, body any) (*Response, error) {
	if c.key == "" {
		return nil, errNoKey
	}
	var b []byte
	ct := ""
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return nil, err
		}
		ct = "application/json"
	}
	return c.send(ctx, method, path, nil, b, ct, false, true)
}

func decodeProjectEnvelope(b []byte, what string) (*StudioProject, error) {
	var env struct {
		Project *StudioProject `json:"project"`
	}
	if err := json.Unmarshal(b, &env); err != nil || env.Project == nil || env.Project.ProjectID == "" {
		return nil, fmt.Errorf("%s: unexpected response", what)
	}
	return env.Project, nil
}

func studioPath(projectID string, rest ...string) string {
	p := "/v1/studio/projects/" + url.PathEscape(projectID)
	for _, r := range rest {
		p += "/" + url.PathEscape(r)
	}
	return p
}

// StudioProjects lists the account's Studio projects.
func (c *Client) StudioProjects(ctx context.Context) ([]StudioProject, error) {
	var out struct {
		Projects []StudioProject `json:"projects"`
	}
	if err := c.GetJSON(ctx, "/v1/studio/projects", nil, &out); err != nil {
		return nil, err
	}
	return out.Projects, nil
}

// StudioProject fetches one project with its chapters.
func (c *Client) StudioProject(ctx context.Context, id string) (*StudioProject, error) {
	if id == "" {
		return nil, errors.New("project_id is required")
	}
	var p StudioProject
	if err := c.GetJSON(ctx, studioPath(id), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ConvertStudio starts converting a whole project, or one chapter when chapterID is set (billed).
func (c *Client) ConvertStudio(ctx context.Context, projectID, chapterID string) (string, error) {
	if projectID == "" {
		return "", errors.New("project_id is required")
	}
	p := studioPath(projectID, "convert")
	if chapterID != "" {
		p = studioPath(projectID, "chapters", chapterID, "convert")
	}
	resp, err := c.billedJSON(ctx, http.MethodPost, p, nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	return out.Status, nil
}

// DeleteStudioProject permanently deletes a project.
func (c *Client) DeleteStudioProject(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", errors.New("project_id is required")
	}
	resp, err := c.Do(ctx, http.MethodDelete, studioPath(id), nil, nil, false)
	if err != nil {
		return "", err
	}
	var out struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	return out.Status, nil
}

// StudioSnapshots lists a project's snapshots, newest first.
func (c *Client) StudioSnapshots(ctx context.Context, id string) ([]StudioSnapshot, error) {
	var out struct {
		Snapshots []StudioSnapshot `json:"snapshots"`
	}
	if err := c.GetJSON(ctx, studioPath(id, "snapshots"), nil, &out); err != nil {
		return nil, err
	}
	sort.SliceStable(out.Snapshots, func(i, j int) bool { return out.Snapshots[i].CreatedAt > out.Snapshots[j].CreatedAt })
	return out.Snapshots, nil
}

// StreamStudioSnapshot writes a snapshot to w: an MP3 of the whole project, or (zip true)
// a ZIP archive of per-chapter audio. The body is streamed, never held in memory.
func (c *Client) StreamStudioSnapshot(ctx context.Context, projectID, snapshotID string, zip bool, w io.Writer) (int64, error) {
	if zip {
		return c.streamTo(ctx, http.MethodPost, studioPath(projectID, "snapshots", snapshotID, "archive"), nil, w)
	}
	return c.streamTo(ctx, http.MethodPost, studioPath(projectID, "snapshots", snapshotID, "stream"), map[string]bool{"convert_to_mpeg": true}, w)
}

// streamTo performs one request (no retries: the caller can simply ask again) and copies
// a successful response body to w.
func (c *Client) streamTo(ctx context.Context, method, path string, jsonBody any, w io.Writer) (int64, error) {
	if c.key == "" {
		return 0, errNoKey
	}
	var body []byte
	if jsonBody != nil {
		var err error
		if body, err = json.Marshal(jsonBody); err != nil {
			return 0, err
		}
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	defer func() { <-c.sem }()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("xi-api-key", c.key)
	req.Header.Set("User-Agent", "goelevenlabs-mcp/1.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.long.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return 0, &APIError{res.StatusCode, method, path, string(b)}
	}
	return io.Copy(w, res.Body)
}
