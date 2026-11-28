package server

import (
	"archive/zip"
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

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

type musicHarness struct {
	t     *testing.T
	out   string
	calls atomic.Int32
	cs    *mcp.ClientSession
}

// newMusicHarness serves handler as the fake ElevenLabs API and connects an MCP client
// to a server with only the music tools registered.
func newMusicHarness(t *testing.T, handler http.HandlerFunc) *musicHarness {
	t.Helper()
	h := &musicHarness{t: t, out: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	a := &App{Cfg: &config.Config{OutputDir: h.out}, Client: eleven.New("test-key", srv.URL, t.TempDir(), 1)}
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	a.addMusicTools(s)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	h.cs = cs
	return h
}

// call runs a tool and decodes its JSON text result into out; it returns the tool error text.
func (h *musicHarness) call(name string, args map[string]any, out any) string {
	h.t.Helper()
	res, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return text
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		h.t.Fatalf("%s: %v in %s", name, err, text)
	}
	return ""
}

func musicTestFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func musicTestZip(t *testing.T, entries ...string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(entries); i += 2 {
		w, err := zw.Create(entries[i])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(entries[i+1]))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestPlanMusic(t *testing.T) {
	plan := `{"chunks":[{"text":"[Verse]\nline","duration_ms":15000,"positive_styles":["pop","warm synths"]},{"text":"[Outro]","duration_ms":5000,"positive_styles":["soft"]}]}`
	h := newMusicHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/v1/music/plan" || body["prompt"] != "synthwave chase" || body["music_length_ms"] != float64(20000) || body["model_id"] != "music_v2" {
			t.Errorf("request %s %v", r.URL.Path, body)
		}
		_, _ = w.Write([]byte(plan))
	})
	args := map[string]any{"prompt": "synthwave chase", "length_sec": 20, "model": "music_v2", "filename": "chase"}

	var out PlanOut
	if e := h.call("plan_music", args, &out); e != "" {
		t.Fatal(e)
	}
	if out.Status != "not_sent" || h.calls.Load() != 0 || !strings.Contains(out.Note, "synthwave chase") {
		t.Fatalf("gate: %+v calls=%d", out, h.calls.Load())
	}

	args["confirm"] = true
	out = PlanOut{}
	if e := h.call("plan_music", args, &out); e != "" {
		t.Fatal(e)
	}
	want := filepath.Join(h.out, "music", "chase.json")
	if out.Status != "done" || out.File != want || out.Cached || out.Plan == nil || out.Plan.Kind != "chunks" || out.Plan.TotalSeconds != 20 || out.Plan.Sections[0].Name != "Verse" {
		t.Fatalf("result: %+v", out)
	}
	if b, _ := os.ReadFile(want); string(b) != plan {
		t.Errorf("saved plan = %s", b)
	}

	out = PlanOut{}
	h.call("plan_music", args, &out)
	if !out.Cached || h.calls.Load() != 1 {
		t.Errorf("second call should be cached: %+v calls=%d", out, h.calls.Load())
	}
	args["fresh"] = true
	h.call("plan_music", args, &out)
	if h.calls.Load() != 2 {
		t.Errorf("fresh should bypass cache: calls=%d", h.calls.Load())
	}

	if e := h.call("plan_music", map[string]any{"prompt": "x", "model": "music_v9", "confirm": true}, &out); !strings.Contains(e, "music_v9") {
		t.Errorf("bad model error = %q", e)
	}
}

func TestSeparateStems(t *testing.T) {
	var resp atomic.Value
	resp.Store(musicTestZip(t, "vocals.mp3", "VV", "drums.mp3", "DDD"))
	h := newMusicHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.URL.Path != "/v1/music/stem-separation" || r.FormValue("stem_variation_id") != "two_stems_v1" || r.URL.Query().Get("output_format") != eleven.DefaultFormat {
			t.Errorf("request %s %v", r.URL, r.MultipartForm.Value)
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		if string(b) != "ID3song" {
			t.Errorf("upload = %q", b)
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(resp.Load().([]byte))
	})
	song := musicTestFile(t, "My Song.mp3", "ID3song")

	var out StemsOut
	if e := h.call("separate_stems", map[string]any{"file": song, "stems": "two"}, &out); e != "" {
		t.Fatal(e)
	}
	if out.Status != "not_sent" || h.calls.Load() != 0 || !strings.Contains(out.Note, "two_stems_v1") {
		t.Fatalf("gate: %+v", out)
	}

	out = StemsOut{}
	if e := h.call("separate_stems", map[string]any{"file": song, "stems": "two", "confirm": true}, &out); e != "" {
		t.Fatal(e)
	}
	if out.Status != "done" || len(out.Stems) != 2 || !strings.HasPrefix(out.Dir, filepath.Join(h.out, "stems", "my_song_")) || !strings.HasSuffix(out.Dir, "_two") {
		t.Fatalf("result: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(out.Dir, "drums.mp3")); string(b) != "DDD" {
		t.Errorf("drums = %q", b)
	}

	out = StemsOut{}
	h.call("separate_stems", map[string]any{"file": song, "stems": "two", "confirm": true}, &out)
	if !out.Cached || h.calls.Load() != 1 {
		t.Errorf("expected cache hit: %+v calls=%d", out, h.calls.Load())
	}

	// A malicious archive is rejected and nothing escapes the output folder.
	resp.Store(musicTestZip(t, "vocals.mp3", "V", "../../escaped.mp3", "X"))
	e := h.call("separate_stems", map[string]any{"file": song, "stems": "two", "confirm": true, "fresh": true, "name": "evil"}, &out)
	if e == "" {
		t.Fatal("zip-slip archive accepted")
	}
	if _, err := os.Stat(filepath.Join(h.out, "escaped.mp3")); err == nil {
		t.Error("zip-slip wrote outside the stems folder")
	}
	if _, err := os.Stat(filepath.Join(h.out, "stems", "evil", "vocals.mp3")); err == nil {
		t.Error("partial extraction of a rejected archive")
	}

	// Bad inputs never reach the API.
	before := h.calls.Load()
	for _, args := range []map[string]any{
		{"file": musicTestFile(t, "notes.txt", "hello"), "confirm": true},
		{"file": filepath.Join(t.TempDir(), "missing.mp3"), "confirm": true},
		{"file": musicTestFile(t, "empty.wav", ""), "confirm": true},
		{"file": song, "stems": "nine", "confirm": true},
		{"file": song, "format": "flac", "confirm": true},
	} {
		if e := h.call("separate_stems", args, &out); e == "" {
			t.Errorf("%v accepted", args)
		}
	}
	if h.calls.Load() != before {
		t.Error("bad input reached the API")
	}
}

func TestScoreVideo(t *testing.T) {
	var resp atomic.Value
	resp.Store([]byte("ID3fake-mp3"))
	h := newMusicHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		v := r.MultipartForm.Value
		if r.URL.Path != "/v1/music/video-to-music" || v["description"][0] != "tense strings" || strings.Join(v["tags"], ",") != "cinematic,dark" || len(r.MultipartForm.File["videos"]) != 1 {
			t.Errorf("request %s %v", r.URL, v)
		}
		_, _ = w.Write(resp.Load().([]byte))
	})
	video := musicTestFile(t, "Chase Scene.mp4", "fake-video")
	args := map[string]any{"video": video, "description": "tense strings", "tags": []string{"cinematic", "dark"}, "filename": "chase"}

	var out ScoreOut
	if e := h.call("score_video", args, &out); e != "" {
		t.Fatal(e)
	}
	if out.Status != "not_sent" || h.calls.Load() != 0 || !strings.Contains(out.Note, "1 video(s)") {
		t.Fatalf("gate: %+v", out)
	}

	args["confirm"] = true
	out = ScoreOut{}
	if e := h.call("score_video", args, &out); e != "" {
		t.Fatal(e)
	}
	if out.Status != "done" || out.Kind != "mp3" || out.File != filepath.Join(h.out, "chase.mp3") {
		t.Fatalf("result: %+v", out)
	}
	out = ScoreOut{}
	h.call("score_video", args, &out)
	if !out.Cached || h.calls.Load() != 1 {
		t.Errorf("expected cache hit: %+v", out)
	}

	// A video response is saved with its own extension and flagged.
	resp.Store([]byte("\x00\x00\x00\x18ftypmp42rest"))
	args["fresh"], args["filename"] = true, "chase_v"
	out = ScoreOut{}
	if e := h.call("score_video", args, &out); e != "" {
		t.Fatal(e)
	}
	if out.Kind != "mp4" || !strings.HasSuffix(out.File, "chase_v.mp4") || !strings.Contains(out.Note, "video") {
		t.Errorf("video response: %+v", out)
	}

	// separate_tracks returns a ZIP, extracted into a folder.
	resp.Store(musicTestZip(t, "music.mp3", "M", "sfx.mp3", "S"))
	args["filename"], args["separate_tracks"] = "chase_tracks", true
	out = ScoreOut{}
	if e := h.call("score_video", args, &out); e != "" {
		t.Fatal(e)
	}
	if out.Kind != "zip" || len(out.Files) != 2 || out.File != filepath.Join(h.out, "chase_tracks") {
		t.Errorf("zip response: %+v", out)
	}

	before := h.calls.Load()
	for _, a := range []map[string]any{
		{"video": musicTestFile(t, "song.mp3", "ID3"), "confirm": true},
		{"video": filepath.Join(t.TempDir(), "nope.mp4"), "confirm": true},
		{"video": video, "model": "music_v7", "confirm": true},
		{"video": video, "tags": []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"}, "confirm": true},
	} {
		if e := h.call("score_video", a, &out); e == "" {
			t.Errorf("%v accepted", a)
		}
	}
	if h.calls.Load() != before {
		t.Error("bad input reached the API")
	}
}
