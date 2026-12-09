package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type hiFakeAPI struct {
	mu      sync.Mutex
	deletes []string
	query   string
}

func newHiApp(t *testing.T) (*App, *hiFakeAPI, string) {
	f := &hiFakeAPI{}
	items := map[string]string{
		"h1": `{"history_item_id":"h1","date_unix":1714650306,"voice_name":"Rachel","model_id":"eleven_multilingual_v2","text":"Hello, world! This is a fairly long line of text that will be cut off in the list preview for sure.","character_count_change_from":10,"character_count_change_to":110,"content_type":"audio/mpeg","source":"TTS","state":"created"}`,
		"h2": `{"history_item_id":"h2","date_unix":1714650400,"dialogue":[{"text":"Hi","voice_id":"a","voice_name":"Ann"},{"text":"Yo","voice_id":"b","voice_name":"Bob"}],"content_type":"audio/wav","source":"TTS"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		p := r.URL.Path
		switch {
		case r.Method == "GET" && p == "/v1/history":
			f.query = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"history":[` + items["h1"] + `,` + items["h2"] + `],"has_more":true,"last_history_item_id":"h2"}`))
		case r.Method == "GET" && strings.HasSuffix(p, "/audio"):
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/history/"), "/audio")
			if items[id] == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte("AUDIO-" + id))
		case r.Method == "GET" && strings.HasPrefix(p, "/v1/history/"):
			if b := items[strings.TrimPrefix(p, "/v1/history/")]; b != "" {
				_, _ = w.Write([]byte(b))
				return
			}
			http.NotFound(w, r)
		case r.Method == "DELETE":
			f.deletes = append(f.deletes, strings.TrimPrefix(p, "/v1/history/"))
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	a, dir := trTestApp(t, srv.URL)
	return a, f, dir
}

func TestHistoryList(t *testing.T) {
	a, f, _ := newHiApp(t)
	out, err := a.history(context.Background(), historyIn{Action: "list", Search: "hello", Source: "TTS", After: "2024-05-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || !out.HasMore || out.NextCursor != "h2" {
		t.Fatalf("%+v", out)
	}
	r := out.Items[0]
	if r.Voice != "Rachel" || r.Chars != 100 || r.Model != "eleven_multilingual_v2" || !strings.HasSuffix(r.Text, "…") || len([]rune(r.Text)) != hiPreviewChars+1 {
		t.Errorf("row %+v", r)
	}
	if out.Items[1].Voice != "Ann + Bob" || !strings.HasPrefix(out.Items[1].Text, "Ann: Hi") {
		t.Errorf("dialogue row %+v", out.Items[1])
	}
	for _, s := range []string{"page_size=20", "search=hello", "source=TTS", "date_after_unix="} {
		if !strings.Contains(f.query, s) {
			t.Errorf("query %q lacks %s", f.query, s)
		}
	}
	if _, err := a.history(context.Background(), historyIn{Action: "list", Before: "yesterday"}); err == nil {
		t.Error("bad date accepted")
	}
	if _, err := a.history(context.Background(), historyIn{Action: "nope"}); err == nil {
		t.Error("bad action accepted")
	}
}

func TestHistoryGet(t *testing.T) {
	a, _, _ := newHiApp(t)
	out, err := a.history(context.Background(), historyIn{Action: "get", IDs: []string{"h1", "missing"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Details) != 1 || out.Details[0].FullText == "" || out.Details[0].State != "created" || len(out.Failed) != 1 {
		t.Fatalf("%+v", out)
	}
}

func TestHistoryDownloadNeverOverwrites(t *testing.T) {
	a, _, dir := newHiApp(t)
	out, err := a.history(context.Background(), historyIn{Action: "download", IDs: []string{"h1", "h2", "h1", "missing"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "partial" || len(out.Files) != 2 || len(out.Failed) != 1 {
		t.Fatalf("%+v", out)
	}
	f1 := out.Files[0].File
	if filepath.Dir(f1) != filepath.Join(dir, hiDir) || !strings.Contains(filepath.Base(f1), "_rachel_hello_world") || filepath.Ext(f1) != ".mp3" {
		t.Errorf("name %s", f1)
	}
	if filepath.Ext(out.Files[1].File) != ".wav" || !strings.Contains(out.Files[1].File, "ann_bob") {
		t.Errorf("name %s", out.Files[1].File)
	}
	fi, err := os.Stat(f1)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat %v %v", fi, err)
	}
	again, err := a.history(context.Background(), historyIn{Action: "download", IDs: []string{"h1"}})
	if err != nil || len(again.Files) != 1 {
		t.Fatal(err, again)
	}
	if again.Files[0].File == f1 || !strings.HasSuffix(again.Files[0].File, "_2.mp3") {
		t.Errorf("second download %s overwrote or misnamed (first %s)", again.Files[0].File, f1)
	}
	if b, _ := os.ReadFile(f1); string(b) != "AUDIO-h1" {
		t.Errorf("content %q", b)
	}
}

func TestHistoryDeleteNeedsConfirm(t *testing.T) {
	a, f, _ := newHiApp(t)
	out, err := a.history(context.Background(), historyIn{Action: "delete", IDs: []string{"h1", "h2"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_confirm" || len(out.Items) != 2 || !strings.Contains(out.Note, "cannot be undone") || len(f.deletes) != 0 {
		t.Fatalf("%+v deletes=%v", out, f.deletes)
	}
	out, err = a.history(context.Background(), historyIn{Action: "delete", IDs: []string{"h1"}, Confirm: true})
	if err != nil || out.Status != "ok" || len(out.Deleted) != 1 || len(f.deletes) != 1 || f.deletes[0] != "h1" {
		t.Fatalf("%+v %v deletes=%v", out, err, f.deletes)
	}
	if _, err := a.history(context.Background(), historyIn{Action: "delete", Confirm: true}); err == nil {
		t.Error("delete without ids accepted")
	}
}
