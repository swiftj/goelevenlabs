package eleven

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHistoryQueryValues(t *testing.T) {
	v, err := HistoryQuery{PageSize: 5, StartAfter: "abc", Source: "tts", SortDirection: "ASC", DateAfter: 10, Search: " hi "}.Values()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"page_size": "5", "start_after_history_item_id": "abc", "source": "TTS", "sort_direction": "asc", "date_after_unix": "10", "search": "hi"}
	for k, w := range want {
		if g := v.Get(k); g != w {
			t.Errorf("%s = %q, want %q", k, g, w)
		}
	}
	if v.Has("voice_id") || v.Has("date_before_unix") {
		t.Errorf("unexpected params: %v", v)
	}
	for _, q := range []HistoryQuery{{PageSize: 1001}, {PageSize: -1}, {Source: "Projects"}, {SortDirection: "up"}} {
		if _, err := q.Values(); err == nil {
			t.Errorf("%+v: expected error", q)
		}
	}
}

func TestHistoryItemHelpers(t *testing.T) {
	h := HistoryItem{CharsFrom: 100, CharsTo: 142, Dialogue: []HistoryDialogueLine{
		{Text: "Hi", VoiceName: "Ann"}, {Text: "Yo", VoiceName: "Bob"}, {Text: "Bye", VoiceName: "Ann"}}}
	if h.Characters() != 42 || h.Voice() != "Ann + Bob" || h.FullText() != "Ann: Hi\nBob: Yo\nAnn: Bye" {
		t.Errorf("got %d %q %q", h.Characters(), h.Voice(), h.FullText())
	}
	cases := map[[2]string]string{{"audio/mpeg", ""}: ".mp3", {"audio/wav", ""}: ".wav", {"", "pcm_44100"}: ".pcm", {"", ""}: ".mp3", {"", "opus_48000_64"}: ".opus"}
	for in, want := range cases {
		if g := (HistoryItem{ContentType: in[0], OutputFormat: in[1]}).AudioExt(); g != want {
			t.Errorf("%v: %s, want %s", in, g, want)
		}
	}
}

func TestHistoryClient(t *testing.T) {
	var deleted string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/history":
			if r.URL.Query().Get("voice_id") != "v1" {
				t.Errorf("query %v", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"history":[{"history_item_id":"a","date_unix":1,"text":"x"}],"has_more":true,"last_history_item_id":"a"}`))
		case r.Method == "GET" && r.URL.EscapedPath() == "/v1/history/a%2Fb":
			_, _ = w.Write([]byte(`{"history_item_id":"a/b"}`))
		case r.Method == "GET" && r.URL.Path == "/v1/history/a/audio":
			_, _ = w.Write([]byte("ID3"))
		case r.Method == "DELETE":
			deleted = r.URL.Path
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New("k", srv.URL, t.TempDir(), 1)
	ctx := context.Background()
	p, err := c.ListHistory(ctx, HistoryQuery{VoiceID: "v1"})
	if err != nil || len(p.History) != 1 || !p.HasMore || p.LastHistoryItemID != "a" {
		t.Fatalf("list: %+v %v", p, err)
	}
	if h, err := c.GetHistoryItem(ctx, "a/b"); err != nil || h.ID != "a/b" {
		t.Fatalf("get: %+v %v", h, err)
	}
	if b, err := c.HistoryAudio(ctx, "a"); err != nil || string(b) != "ID3" {
		t.Fatalf("audio: %q %v", b, err)
	}
	if err := c.DeleteHistoryItem(ctx, "a"); err != nil || deleted != "/v1/history/a" {
		t.Fatalf("delete: %v %q", err, deleted)
	}
	if _, err := c.GetHistoryItem(ctx, " "); err == nil {
		t.Fatal("empty id accepted")
	}
	if c.Hits.Load()+c.Misses.Load() != 0 {
		t.Error("history requests must not use the cache")
	}
}
