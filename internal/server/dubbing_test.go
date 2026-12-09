package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type dubFakeAPI struct {
	srv      *httptest.Server
	mu       sync.Mutex
	posts    []string // target_lang of each create
	gets     atomic.Int32
	deletes  atomic.Int32
	statuses []string // successive statuses returned for GET /v1/dubbing/d1
}

func newDubFakeAPI(t *testing.T) *dubFakeAPI {
	f := &dubFakeAPI{statuses: []string{"dubbed"}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/dubbing":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse: %v", err)
			}
			f.mu.Lock()
			f.posts = append(f.posts, r.FormValue("target_lang"))
			n := len(f.posts)
			f.mu.Unlock()
			if r.FormValue("target_lang") == "xx" {
				http.Error(w, `{"detail":"bad language"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"dubbing_id":"d` + string(rune('0'+n)) + `","expected_duration_sec":30}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/dubbing":
			if r.URL.Query().Get("dubbing_status") != "dubbed" || r.URL.Query().Get("page_size") != "20" {
				t.Errorf("list query %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`{"dubs":[{"dubbing_id":"d1","name":"talk","status":"dubbed","source_language":"en","target_languages":["es"],"created_at":"2026-12-01T00:00:00Z"}],"next_cursor":"c2","has_more":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/dubbing/d1":
			n := int(f.gets.Add(1))
			st := f.statuses[min(n, len(f.statuses))-1]
			_, _ = w.Write([]byte(`{"dubbing_id":"d1","name":"talk","status":"` + st + `","source_language":"en","target_languages":["es","fr"],"created_at":"2026-12-01T00:00:00Z","media_metadata":{"content_type":"video/mp4","duration":61.5},"error":null}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/dubbing/d1":
			f.deletes.Add(1)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.URL.Path == "/v1/dubbing/d1/audio/es":
			_, _ = w.Write([]byte("\x00\x00\x00\x18ftypmp42video-es"))
		case r.URL.Path == "/v1/dubbing/d1/audio/fr":
			_, _ = w.Write([]byte("ID3audio-fr"))
		case strings.HasPrefix(r.URL.Path, "/v1/dubbing/d1/transcripts/"):
			_, _ = w.Write([]byte(`{"transcript_format":"srt","srt":"1\n00:00:00,000 --> 00:00:01,000\nHola\n"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestDubStartNeedsConfirm(t *testing.T) {
	api := newDubFakeAPI(t)
	a, _ := trTestApp(t, api.srv.URL)
	file := trWriteFile(t, t.TempDir(), "talk.mp4", []byte("fake video"))
	out, err := a.dub(context.Background(), dubIn{Action: "start", File: file, TargetLangs: []string{"es", "fr", "es"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_confirm" || len(out.Langs) != 2 || !strings.Contains(out.Note, "confirm:true") {
		t.Fatalf("got %+v", out)
	}
	if len(api.posts) != 0 {
		t.Fatal("nothing must be sent without confirm")
	}
	// Bad input fails before any spend, even with confirm.
	if _, err := a.dub(context.Background(), dubIn{Action: "start", File: file, SourceURL: "https://x/y", TargetLangs: []string{"es"}, Confirm: true}); err == nil {
		t.Error("file + source_url should fail")
	}
	if _, err := a.dub(context.Background(), dubIn{Action: "start", File: trWriteFile(t, t.TempDir(), "doc.pdf", []byte("x")), TargetLangs: []string{"es"}, Confirm: true}); err == nil {
		t.Error("pdf should be rejected")
	}
	if len(api.posts) != 0 {
		t.Fatal("invalid requests must not be sent")
	}
}

func TestDubStartConfirmed(t *testing.T) {
	api := newDubFakeAPI(t)
	a, _ := trTestApp(t, api.srv.URL)
	file := trWriteFile(t, t.TempDir(), "talk.mp4", []byte("fake video"))
	out, err := a.dub(context.Background(), dubIn{Action: "start", File: file, TargetLangs: []string{"es", "xx"}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "partly_started" || len(out.Started) != 2 || out.Started[0].DubbingID != "d1" || out.Started[1].Error == "" {
		t.Fatalf("got %+v", out)
	}
	if strings.Join(api.posts, ",") != "es,xx" {
		t.Fatalf("posts %v", api.posts)
	}
	// Same request again goes to the API again (not cached).
	if _, err := a.dub(context.Background(), dubIn{Action: "start", File: file, TargetLangs: []string{"es"}, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if len(api.posts) != 3 {
		t.Fatalf("create must not be cached: %d posts", len(api.posts))
	}
}

func TestDubStatusWaits(t *testing.T) {
	old := dubPollEvery
	dubPollEvery = 10 * time.Millisecond
	t.Cleanup(func() { dubPollEvery = old })
	api := newDubFakeAPI(t)
	api.statuses = []string{"dubbing", "dubbing", "dubbed"}
	a, _ := trTestApp(t, api.srv.URL)
	out, err := a.dub(context.Background(), dubIn{Action: "status", DubbingID: "d1", WaitSec: 5})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "dubbed" || api.gets.Load() != 3 || out.Dub.Seconds != 61.5 {
		t.Fatalf("got %+v after %d gets", out, api.gets.Load())
	}
}

func TestDubDownload(t *testing.T) {
	api := newDubFakeAPI(t)
	a, dir := trTestApp(t, api.srv.URL)
	out, err := a.dub(context.Background(), dubIn{Action: "download", DubbingID: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("got %+v", out)
	}
	es, fr := out.Files[0], out.Files[1]
	if es.File != filepath.Join(dir, "dubs", "talk_es.mp4") || fr.File != filepath.Join(dir, "dubs", "talk_fr.mp3") {
		t.Fatalf("paths %s %s", es.File, fr.File)
	}
	if es.SRT != filepath.Join(dir, "dubs", "talk_es.srt") || !strings.Contains(trRead(t, es.SRT), "Hola") {
		t.Fatalf("srt %q", es.SRT)
	}
	if fi, _ := os.Stat(es.File); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	// A second download never overwrites.
	out2, err := a.dub(context.Background(), dubIn{Action: "download", DubbingID: "d1", Languages: []string{"es"}, NoSRT: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(out2.Files) != 1 || out2.Files[0].File == es.File || out2.Files[0].SRT != "" {
		t.Fatalf("got %+v", out2.Files)
	}
}

func TestDubDownloadNotReady(t *testing.T) {
	api := newDubFakeAPI(t)
	api.statuses = []string{"dubbing"}
	a, dir := trTestApp(t, api.srv.URL)
	out, err := a.dub(context.Background(), dubIn{Action: "download", DubbingID: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "dubbing" || len(out.Files) != 0 {
		t.Fatalf("got %+v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "dubs")); err == nil {
		t.Error("nothing should be written")
	}
}

func TestDubListAndDelete(t *testing.T) {
	api := newDubFakeAPI(t)
	a, _ := trTestApp(t, api.srv.URL)
	out, err := a.dub(context.Background(), dubIn{Action: "list", Status: "dubbed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Dubs) != 1 || out.Next != "c2" {
		t.Fatalf("got %+v", out)
	}
	out, err = a.dub(context.Background(), dubIn{Action: "delete", DubbingID: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_confirm" || !strings.Contains(out.Note, "cannot be undone") || api.deletes.Load() != 0 {
		t.Fatalf("got %+v", out)
	}
	out, err = a.dub(context.Background(), dubIn{Action: "delete", DubbingID: "d1", Confirm: true})
	if err != nil || out.Status != "deleted" || api.deletes.Load() != 1 {
		t.Fatalf("got %+v %v", out, err)
	}
	if _, err := a.dub(context.Background(), dubIn{Action: "nope"}); err == nil {
		t.Error("unknown action should fail")
	}
}

func TestAddDubbingToolsRegisters(t *testing.T) {
	a, _ := trTestApp(t, "http://127.0.0.1:1")
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	a.addDubbingTools(s) // panics if the input schema cannot be built
}
