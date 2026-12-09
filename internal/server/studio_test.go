package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
	"github.com/swiftj/goelevenlabs/internal/scene"
)

const stProjectJSON = `{"project_id":"p1","name":"My Book","state":"default","create_date_unix":1700000000,"can_be_downloaded":true,
"default_model_id":"eleven_multilingual_v2","quality_preset":"high","chapters":[
{"chapter_id":"c1","name":"One","state":"default","can_be_downloaded":true,"statistics":{"characters_unconverted":1000,"characters_converted":0,"paragraphs_converted":0,"paragraphs_unconverted":3,"credits_needed_to_convert":1000}},
{"chapter_id":"c2","name":"Two","state":"converting","conversion_progress":0.5,"can_be_downloaded":false,"statistics":{"characters_unconverted":500,"characters_converted":0,"paragraphs_converted":0,"paragraphs_unconverted":1,"credits_needed_to_convert":500}}]}`

type stFake struct {
	mu        sync.Mutex
	calls     []string // "METHOD path"
	snapshots string
	lastBody  []byte
	lastForm  map[string][]string
}

func (f *stFake) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func stTestApp(t *testing.T) (*App, *stFake, string) {
	t.Helper()
	f := &stFake{snapshots: `{"snapshots":[{"project_snapshot_id":"s1","project_id":"p1","created_at_unix":10,"name":"a"},{"project_snapshot_id":"s2","project_id":"p1","created_at_unix":20,"name":"b"}]}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/studio/projects":
			_, _ = w.Write([]byte(`{"projects":[` + stProjectJSON + `,{"project_id":"p2","name":"Pod","state":"creating","create_date_unix":1,"can_be_downloaded":false,"creation_meta":{"creation_progress":0.4,"status":"creating","type":"generate_podcast"}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/studio/projects":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			f.lastForm = r.MultipartForm.Value
			_, _ = w.Write([]byte(`{"project":{"project_id":"p9","name":"New","state":"creating","create_date_unix":1,"can_be_downloaded":false}}`))
		case r.URL.Path == "/v1/studio/podcasts":
			f.lastBody, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"project":{"project_id":"pod1","name":"Pod","state":"creating","create_date_unix":1,"can_be_downloaded":false,"creation_meta":{"creation_progress":0,"status":"pending","type":"generate_podcast"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/studio/projects/p1":
			_, _ = w.Write([]byte(stProjectJSON))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/studio/projects/p1":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case strings.HasSuffix(r.URL.Path, "/convert"):
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots":
			_, _ = w.Write([]byte(f.snapshots))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots/s2/stream":
			_, _ = w.Write([]byte("ID3 latest"))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots/s1/stream":
			_, _ = w.Write([]byte("ID3 older"))
		case r.URL.Path == "/v1/studio/projects/p1/snapshots/s2/archive":
			_, _ = w.Write([]byte("PK zip"))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	a := &App{Cfg: &config.Config{OutputDir: dir}, Client: eleven.New("test-key", srv.URL, filepath.Join(dir, "cache"), 1), Cast: scene.OpenCast(dir)}
	if err := a.Cast.Set(scene.CastMember{Name: "Narrator", VoiceID: "NARRvoice00000000001"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Cast.Set(scene.CastMember{Name: "Guest", VoiceID: "GUESTvoice0000000001"}); err != nil {
		t.Fatal(err)
	}
	return a, f, dir
}

func TestStudioListGet(t *testing.T) {
	a, _, _ := stTestApp(t)
	ctx := context.Background()
	out, err := a.studio(ctx, studioIn{Action: "list"})
	if err != nil || len(out.Projects) != 2 {
		t.Fatalf("list %+v %v", out, err)
	}
	if out.Projects[1].Creation != "generate_podcast creating (40%)" || out.Projects[0].Name != "My Book" {
		t.Errorf("list %+v", out.Projects)
	}
	out, err = a.studio(ctx, studioIn{Action: "get", ProjectID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	p := out.Project
	if len(p.Chapters) != 2 || p.LatestSnapshot != "s2" || p.Snapshots != 2 || p.Chapters[1].Progress == nil || *p.Chapters[1].Progress != 50 {
		t.Errorf("get %+v", p)
	}
	if _, err := a.studio(ctx, studioIn{Action: "nope"}); err == nil {
		t.Error("unknown action accepted")
	}
}

func TestStudioCreateConfirm(t *testing.T) {
	a, f, dir := stTestApp(t)
	ctx := context.Background()
	doc := filepath.Join(dir, "book.md")
	if err := os.WriteFile(doc, []byte("# Title\n\nText."), 0o600); err != nil {
		t.Fatal(err)
	}
	in := studioIn{Action: "create", Name: "New", FromDocument: doc, ParagraphVoice: "narrator", Model: "eleven_v3", AutoConvert: true}
	out, err := a.studio(ctx, in)
	if err != nil || out.Status != "needs_confirm" || !strings.Contains(out.Note, "billed") || !strings.Contains(out.Note, "book.md") {
		t.Fatalf("gate %+v %v", out, err)
	}
	if n := f.count("POST /v1/studio/projects"); n != 0 {
		t.Fatalf("sent before confirm: %d", n)
	}
	in.Confirm = true
	out, err = a.studio(ctx, in)
	if err != nil || out.Status != "created" || out.Project.ID != "p9" {
		t.Fatalf("create %+v %v", out, err)
	}
	if f.lastForm["default_paragraph_voice_id"][0] != "NARRvoice00000000001" || f.lastForm["auto_convert"][0] != "true" || f.lastForm["default_model_id"][0] != "eleven_v3" {
		t.Errorf("form %v", f.lastForm)
	}
	bad := []studioIn{
		{Action: "create", Name: "x", FromDocument: filepath.Join(dir, "missing.pdf"), Confirm: true},
		{Action: "create", Name: "x", FromURL: "ftp://x", Confirm: true},
		{Action: "create", Confirm: true},
		{Action: "create", Name: "x", QualityPreset: "max", Confirm: true},
	}
	exe := filepath.Join(dir, "a.exe")
	_ = os.WriteFile(exe, []byte("x"), 0o600)
	bad = append(bad, studioIn{Action: "create", Name: "x", FromDocument: exe, Confirm: true})
	for _, b := range bad {
		if _, err := a.studio(ctx, b); err == nil {
			t.Errorf("accepted %+v", b)
		}
	}
}

func TestStudioPodcast(t *testing.T) {
	a, f, dir := stTestApp(t)
	ctx := context.Background()
	tf := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(tf, []byte("Some notes about owls."), 0o600); err != nil {
		t.Fatal(err)
	}
	in := studioIn{Action: "podcast", TextFile: tf, HostVoice: "Narrator", GuestVoice: "guest", Duration: "short"}
	out, err := a.studio(ctx, in)
	if err != nil || out.Status != "needs_confirm" || !strings.Contains(out.Note, "billed") {
		t.Fatalf("gate %+v %v", out, err)
	}
	if f.count("POST /v1/studio/podcasts") != 0 {
		t.Fatal("sent before confirm")
	}
	in.Confirm = true
	out, err = a.studio(ctx, in)
	if err != nil || out.Project.ID != "pod1" {
		t.Fatalf("podcast %+v %v", out, err)
	}
	var body map[string]any
	_ = json.Unmarshal(f.lastBody, &body)
	mode, _ := body["mode"].(map[string]any)
	conv, _ := mode["conversation"].(map[string]any)
	src, _ := body["source"].(map[string]any)
	if body["model_id"] != "eleven_multilingual_v2" || conv["host_voice_id"] != "NARRvoice00000000001" || conv["guest_voice_id"] != "GUESTvoice0000000001" ||
		src["text"] != "Some notes about owls." || body["duration_scale"] != "short" {
		t.Errorf("body %s", f.lastBody)
	}
	for _, b := range []studioIn{
		{Action: "podcast", Text: "x", Confirm: true},
		{Action: "podcast", Text: "x", HostVoice: "Narrator", Confirm: true},
		{Action: "podcast", Mode: "bulletin", Text: "x", HostVoice: "Narrator", GuestVoice: "Guest", Confirm: true},
		{Action: "podcast", Mode: "bulletin", Text: "x", TextFile: tf, HostVoice: "Narrator", Confirm: true},
	} {
		if _, err := a.studio(ctx, b); err == nil {
			t.Errorf("accepted %+v", b)
		}
	}
}

func TestStudioConvert(t *testing.T) {
	a, f, _ := stTestApp(t)
	ctx := context.Background()
	out, err := a.studio(ctx, studioIn{Action: "convert", ProjectID: "p1"})
	if err != nil || out.Status != "needs_confirm" || !strings.Contains(out.Note, "about 1500 credits") {
		t.Fatalf("gate %+v %v", out, err)
	}
	out, err = a.studio(ctx, studioIn{Action: "convert", ProjectID: "p1", ChapterID: "c1"})
	if err != nil || !strings.Contains(out.Note, `chapter "One"`) || !strings.Contains(out.Note, "about 1000 credits") {
		t.Fatalf("chapter gate %+v %v", out, err)
	}
	if f.count("POST /v1/studio/projects/p1") != 0 {
		t.Fatal("converted before confirm")
	}
	if _, err := a.studio(ctx, studioIn{Action: "convert", ProjectID: "p1", ChapterID: "zz", Confirm: true}); err == nil {
		t.Error("unknown chapter accepted")
	}
	if _, err := a.studio(ctx, studioIn{Action: "convert", ProjectID: "p1", ChapterID: "c1", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if f.count("POST /v1/studio/projects/p1/chapters/c1/convert") != 1 {
		t.Errorf("calls %v", f.calls)
	}
	if _, err := a.studio(ctx, studioIn{Action: "convert", ProjectID: "p1", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if f.count("POST /v1/studio/projects/p1/convert") != 1 {
		t.Errorf("calls %v", f.calls)
	}
}

func TestStudioDownload(t *testing.T) {
	a, f, dir := stTestApp(t)
	ctx := context.Background()
	out, err := a.studio(ctx, studioIn{Action: "download", ProjectID: "p1"})
	if err != nil || out.Snapshot != "s2" || out.File != filepath.Join(dir, "studio", "My Book.mp3") {
		t.Fatalf("download %+v %v", out, err)
	}
	b, _ := os.ReadFile(out.File)
	fi, _ := os.Stat(out.File)
	if string(b) != "ID3 latest" || fi.Mode().Perm() != 0o600 {
		t.Errorf("file %q mode %v", b, fi.Mode())
	}
	out2, err := a.studio(ctx, studioIn{Action: "download", ProjectID: "p1", SnapshotID: "s1"})
	if err != nil || out2.File == out.File || out2.Snapshot != "s1" {
		t.Fatalf("second download %+v %v", out2, err)
	}
	if b, _ := os.ReadFile(out.File); string(b) != "ID3 latest" {
		t.Error("first file overwritten")
	}
	out3, err := a.studio(ctx, studioIn{Action: "download", ProjectID: "p1", Format: "zip", Filename: "chapters"})
	if err != nil || filepath.Base(out3.File) != "chapters.zip" {
		t.Fatalf("zip %+v %v", out3, err)
	}
	f.snapshots = `{"snapshots":[]}`
	out4, err := a.studio(ctx, studioIn{Action: "download", ProjectID: "p1"})
	if err != nil || out4.Status != "no_snapshot" || out4.File != "" {
		t.Errorf("no snapshot %+v %v", out4, err)
	}
	if _, err := a.studio(ctx, studioIn{Action: "download", ProjectID: "p1", Format: "wav"}); err == nil {
		t.Error("bad format accepted")
	}
}

func TestStudioDelete(t *testing.T) {
	a, f, _ := stTestApp(t)
	ctx := context.Background()
	out, err := a.studio(ctx, studioIn{Action: "delete", ProjectID: "p1"})
	if err != nil || out.Status != "needs_confirm" || !strings.Contains(out.Note, "cannot be undone") || !strings.Contains(out.Note, "My Book") {
		t.Fatalf("gate %+v %v", out, err)
	}
	if f.count("DELETE") != 0 {
		t.Fatal("deleted before confirm")
	}
	out, err = a.studio(ctx, studioIn{Action: "delete", ProjectID: "p1", Confirm: true})
	if err != nil || out.Status != "ok" || f.count("DELETE /v1/studio/projects/p1") != 1 {
		t.Fatalf("delete %+v %v", out, err)
	}
}

func TestStudioToolRegistered(t *testing.T) {
	a, _, _ := stTestApp(t)
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	a.addStudioTools(s)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "studio", Arguments: map[string]any{"action": "list"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, `"project_id":"p1"`) {
		t.Errorf("result %s", text)
	}
}
