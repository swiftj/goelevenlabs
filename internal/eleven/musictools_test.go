package eleven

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
	"testing"
)

func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractZip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	files, err := ExtractZip(makeZip(t, map[string]string{"vocals.mp3": "V", "sub/drums.mp3": "DD"}), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files = %v", files)
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Path, dir+string(filepath.Separator)) {
			t.Errorf("%s escaped %s", f.Path, dir)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "sub", "drums.mp3")); string(b) != "DD" {
		t.Errorf("drums = %q", b)
	}
}

func TestExtractZipRejectsUnsafeEntries(t *testing.T) {
	for _, name := range []string{"../evil.mp3", "ok/../../evil.mp3", "/abs/evil.mp3", `..\evil.mp3`} {
		root := t.TempDir()
		dir := filepath.Join(root, "a", "b")
		_, err := ExtractZip(makeZip(t, map[string]string{"good.mp3": "G", name: "X"}), dir, 0)
		if err == nil {
			t.Errorf("%q: expected rejection", name)
		}
		// Nothing may be written at all, not even the safe entry.
		if _, err := os.Stat(filepath.Join(dir, "good.mp3")); err == nil {
			t.Errorf("%q: safe entry written despite rejection", name)
		}
		if _, err := os.Stat(filepath.Join(root, "a", "evil.mp3")); err == nil {
			t.Errorf("%q: zip-slip wrote outside", name)
		}
	}
}

func TestExtractZipRejectsSymlinkAndOversize(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "link"}
	h.SetMode(os.ModeSymlink | 0o777)
	w, _ := zw.CreateHeader(h)
	_, _ = w.Write([]byte("/etc/passwd"))
	_ = zw.Close()
	if _, err := ExtractZip(buf.Bytes(), t.TempDir(), 0); err == nil || !strings.Contains(err.Error(), "regular") {
		t.Errorf("symlink: err = %v", err)
	}
	big := makeZip(t, map[string]string{"a.mp3": strings.Repeat("x", 600)})
	if _, err := ExtractZip(big, t.TempDir(), 500); err == nil {
		t.Error("oversize archive accepted")
	}
	if _, err := ExtractZip([]byte("not a zip"), t.TempDir(), 0); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSummarizePlan(t *testing.T) {
	v1 := `{"positive_global_styles":["pop"],"negative_global_styles":["metal"],"sections":[
	 {"section_name":"Intro","positive_local_styles":["soft"],"negative_local_styles":[],"duration_ms":8000,"lines":[]},
	 {"section_name":"Verse","positive_local_styles":["drums"],"negative_local_styles":[],"duration_ms":12000,"lines":["a","b"]}]}`
	s, err := SummarizePlan([]byte(v1))
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "sections" || s.TotalSeconds != 20 || len(s.Sections) != 2 || s.Sections[1].Name != "Verse" || s.Sections[1].Lines != 2 || s.GlobalStyles[0] != "pop" {
		t.Errorf("v1 summary = %+v", s)
	}
	v2 := `{"chunks":[{"text":"[Verse]\nCity lights\nWe move","duration_ms":15000,"positive_styles":["pop"]},
	 {"text":"[Instrumental Outro]","duration_ms":5000,"positive_styles":["soft"]}]}`
	s, err = SummarizePlan([]byte(v2))
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "chunks" || s.TotalSeconds != 20 || s.Sections[0].Name != "Verse" || s.Sections[0].Lines != 2 || s.Sections[1].Name != "Instrumental Outro" || s.Sections[1].Lines != 0 {
		t.Errorf("v2 summary = %+v", s)
	}
	if _, err := SummarizePlan([]byte(`{"foo":1}`)); err == nil {
		t.Error("expected error for unknown plan shape")
	}
}

func TestMusicPlanRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/music/plan" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("got %s %s %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["prompt"] != "lofi" || body["music_length_ms"] != float64(30000) || body["model_id"] != "music_v2" {
			t.Errorf("body = %v", body)
		}
		if _, ok := body["source_composition_plan"]; ok {
			t.Error("empty source plan should be omitted")
		}
		_, _ = w.Write([]byte(`{"chunks":[]}`))
	}))
	defer srv.Close()
	c := New("test-key", srv.URL, "", 1)
	if _, err := c.MusicPlan(context.Background(), PlanRequest{Prompt: "lofi", MusicLengthMS: 30000, ModelID: "music_v2"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestSeparateStemsRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/music/stem-separation" || r.URL.Query().Get("output_format") != "pcm_44100" {
			t.Errorf("url = %s", r.URL)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("stem_variation_id") != "two_stems_v1" || r.FormValue("sign_with_c2pa") != "true" {
			t.Errorf("fields = %v", r.MultipartForm.Value)
		}
		f, fh, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		if string(b) != "ID3song" || fh.Filename != "song.mp3" {
			t.Errorf("file = %q %q", b, fh.Filename)
		}
		_, _ = w.Write([]byte("PK"))
	}))
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "song.mp3")
	_ = os.WriteFile(p, []byte("ID3song"), 0o644)
	c := New("test-key", srv.URL, "", 1)
	if _, err := c.SeparateStems(context.Background(), StemRequest{File: p, Variation: "two_stems_v1", OutputFormat: "pcm_44100", SignWithC2PA: true}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SeparateStems(context.Background(), StemRequest{File: p, Variation: "nine"}, false); err == nil {
		t.Error("bad variation accepted")
	}
	if _, err := c.SeparateStems(context.Background(), StemRequest{File: p, OutputFormat: "wav"}, false); err == nil {
		t.Error("bad format accepted")
	}
}

func TestVideoToMusicRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/music/video-to-music" || r.URL.Query().Get("output_format") != DefaultFormat {
			t.Errorf("url = %s", r.URL)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		v := r.MultipartForm.Value
		if strings.Join(v["tags"], ",") != "cinematic,tense" || v["description"][0] != "dark strings" || v["add_sfx"][0] != "true" || v["model_id"][0] != "music_v2" {
			t.Errorf("fields = %v", v)
		}
		if _, ok := v["separate_tracks"]; ok {
			t.Error("false flags should be omitted")
		}
		vids := r.MultipartForm.File["videos"]
		if len(vids) != 2 || vids[0].Filename != "a.mp4" || vids[1].Filename != "b.mov" || vids[0].Header.Get("Content-Type") != "video/mp4" {
			t.Errorf("videos = %v", vids)
		}
		_, _ = w.Write([]byte("ID3x"))
	}))
	defer srv.Close()
	d := t.TempDir()
	a, b := filepath.Join(d, "a.mp4"), filepath.Join(d, "b.mov")
	_ = os.WriteFile(a, []byte("vid-a"), 0o644)
	_ = os.WriteFile(b, []byte("vid-b"), 0o644)
	c := New("test-key", srv.URL, "", 1)
	req := VideoMusicRequest{Videos: []string{a, b}, Description: "dark strings", Tags: []string{"cinematic", "tense"}, ModelID: "music_v2", AddSFX: true}
	if _, err := c.VideoToMusic(context.Background(), req, false); err != nil {
		t.Fatal(err)
	}
}

func TestCheckVideos(t *testing.T) {
	d := t.TempDir()
	ok := filepath.Join(d, "a.mp4")
	_ = os.WriteFile(ok, []byte("v"), 0o644)
	bad := filepath.Join(d, "a.mp3")
	_ = os.WriteFile(bad, []byte("v"), 0o644)
	if _, err := CheckVideos([]string{ok}); err != nil {
		t.Error(err)
	}
	if _, err := CheckVideos([]string{bad}); err == nil {
		t.Error("audio accepted as video")
	}
	if _, err := CheckVideos(nil); err == nil {
		t.Error("no videos accepted")
	}
	many := make([]string, 11)
	for i := range many {
		many[i] = ok
	}
	if _, err := CheckVideos(many); err == nil {
		t.Error("11 videos accepted")
	}
}

func TestSniffKind(t *testing.T) {
	cases := map[string]string{
		"PK\x03\x04rest":              "zip",
		"ID3\x04":                     "mp3",
		"\xff\xfb\x90":                "mp3",
		"RIFF\x00\x00\x00\x00WAVEfmt": "wav",
		"\x00\x00\x00\x18ftypmp42":    "mp4",
		"\x00\x00\x00\x18ftypM4A ":    "m4a",
		"\x1a\x45\xdf\xa3":            "webm",
		"hello":                       "",
	}
	for in, want := range cases {
		if got := SniffKind([]byte(in)); got != want {
			t.Errorf("SniffKind(%q) = %q, want %q", in, got, want)
		}
	}
}
