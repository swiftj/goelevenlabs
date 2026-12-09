package eleven

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStudioCreateFields(t *testing.T) {
	f, err := StudioCreate{Name: "Book", URL: "https://x", ParagraphVoiceID: "v1", ModelID: "eleven_v3", QualityPreset: "high", AutoConvert: true}.Fields()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"name": "Book", "from_url": "https://x", "default_paragraph_voice_id": "v1", "default_model_id": "eleven_v3", "quality_preset": "high", "auto_convert": "true"}
	for k, v := range want {
		if f[k] != v {
			t.Errorf("%s = %q, want %q", k, f[k], v)
		}
	}
	if _, ok := f["default_title_voice_id"]; ok {
		t.Error("empty title voice sent")
	}
	for _, bad := range []StudioCreate{{}, {Name: "a", URL: "u", Document: "d"}, {Name: "a", QualityPreset: "max"}, {Name: "a", Language: "eng"}} {
		if _, err := bad.Fields(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestStudioPodcastBody(t *testing.T) {
	b, err := StudioPodcast{ModelID: "m", HostVoiceID: "h", GuestVoiceID: "g", Text: "hello", DurationScale: "short", Instructions: "fun"}.Body()
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(b)
	for _, s := range []string{`"mode":{"conversation":{"guest_voice_id":"g","host_voice_id":"h"},"type":"conversation"}`, `"source":{"text":"hello","type":"text"}`, `"duration_scale":"short"`, `"instructions_prompt":"fun"`} {
		if !strings.Contains(string(js), s) {
			t.Errorf("body %s lacks %s", js, s)
		}
	}
	b, err = StudioPodcast{ModelID: "m", Mode: "bulletin", HostVoiceID: "h", URL: "https://u"}.Body()
	if err != nil {
		t.Fatal(err)
	}
	js, _ = json.Marshal(b)
	if !strings.Contains(string(js), `"mode":{"bulletin":{"host_voice_id":"h"},"type":"bulletin"}`) || !strings.Contains(string(js), `"source":{"type":"url","url":"https://u"}`) {
		t.Errorf("bulletin body %s", js)
	}
	for _, bad := range []StudioPodcast{
		{ModelID: "m", HostVoiceID: "h", Text: "x"},                             // conversation without guest
		{ModelID: "m", Mode: "bulletin", HostVoiceID: "h"},                      // no source
		{ModelID: "m", Mode: "bulletin", HostVoiceID: "h", Text: "x", URL: "u"}, // two sources
		{ModelID: "m", Mode: "panel", HostVoiceID: "h", Text: "x"},
		{ModelID: "m", Mode: "bulletin", HostVoiceID: "h", Text: "x", DurationScale: "huge"},
	} {
		if _, err := bad.Body(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestStudioClient(t *testing.T) {
	var convertCalls atomic.Int32
	var lastForm map[string][]string
	var lastFile string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/studio/projects":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			lastForm = r.MultipartForm.Value
			if fh := r.MultipartForm.File["from_document"]; len(fh) == 1 {
				lastFile = fh[0].Filename
			}
			_, _ = w.Write([]byte(`{"project":{"project_id":"p1","name":"Book","state":"creating","create_date_unix":1700000000,"can_be_downloaded":false}}`))
		case r.URL.Path == "/v1/studio/projects/p1/convert":
			convertCalls.Add(1)
			w.WriteHeader(502)
		case r.URL.Path == "/v1/studio/projects/p1/snapshots":
			_, _ = w.Write([]byte(`{"snapshots":[{"project_snapshot_id":"old","project_id":"p1","created_at_unix":1,"name":"a"},{"project_snapshot_id":"new","project_id":"p1","created_at_unix":5,"name":"b"}]}`))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots/new/stream":
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"convert_to_mpeg":true}` {
				t.Errorf("stream body %s", b)
			}
			_, _ = w.Write([]byte("ID3audio"))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots/new/archive":
			_, _ = w.Write([]byte("PK"))
		case strings.Contains(r.URL.Path, "/missing/"):
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New("k", srv.URL, "", 1)
	ctx := context.Background()

	doc := filepath.Join(t.TempDir(), "book.epub")
	if err := os.WriteFile(doc, []byte("epub"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := c.CreateStudioProject(ctx, StudioCreate{Name: "Book", Document: doc})
	if err != nil || p.ProjectID != "p1" || p.State != "creating" {
		t.Fatalf("create %+v %v", p, err)
	}
	if lastFile != "book.epub" || lastForm["auto_convert"][0] != "false" || lastForm["name"][0] != "Book" {
		t.Errorf("form %v file %q", lastForm, lastFile)
	}

	if _, err := c.ConvertStudio(ctx, "p1", ""); err == nil || !strings.Contains(err.Error(), "not retried") {
		t.Errorf("convert error %v", err)
	}
	if n := convertCalls.Load(); n != 1 {
		t.Errorf("billed convert sent %d times", n)
	}

	snaps, err := c.StudioSnapshots(ctx, "p1")
	if err != nil || len(snaps) != 2 || snaps[0].ProjectSnapshotID != "new" {
		t.Fatalf("snapshots %+v %v", snaps, err)
	}
	var buf bytes.Buffer
	if n, err := c.StreamStudioSnapshot(ctx, "p1", "new", false, &buf); err != nil || n != 8 || buf.String() != "ID3audio" {
		t.Errorf("stream %d %v %q", n, err, buf.String())
	}
	buf.Reset()
	if _, err := c.StreamStudioSnapshot(ctx, "p1", "new", true, &buf); err != nil || buf.String() != "PK" {
		t.Errorf("archive %v %q", err, buf.String())
	}
	if _, err := c.StreamStudioSnapshot(ctx, "p1", "missing", false, &buf); err == nil {
		t.Error("404 stream not reported")
	}
}
