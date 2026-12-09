package eleven

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestDubFieldsValidation(t *testing.T) {
	five, three := 5, 3
	bad := []DubRequest{
		{TargetLang: "es"}, // no source
		{File: "a.mp3", SourceURL: "https://x/y", TargetLang: "es"}, // both
		{SourceURL: "ftp://x/y", TargetLang: "es"},
		{SourceURL: "https://x/y"}, // no target
		{SourceURL: "https://x/y", TargetLang: "es", NumSpeakers: 40},
		{SourceURL: "https://x/y", TargetLang: "es", StartTime: &five, EndTime: &three},
	}
	for i, r := range bad {
		if _, err := r.Fields(); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
	f, err := DubRequest{SourceURL: "https://example.com/v.mp4", TargetLang: " fr ", NumSpeakers: 2, Watermark: true, StartTime: &three, EndTime: &five}.Fields()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"target_lang": "fr", "source_lang": "auto", "mode": "automatic", "source_url": "https://example.com/v.mp4",
		"num_speakers": "2", "watermark": "true", "start_time": "3", "end_time": "5"}
	for k, v := range want {
		if f[k] != v {
			t.Errorf("%s = %q, want %q", k, f[k], v)
		}
	}
	if _, ok := f["highest_resolution"]; ok {
		t.Error("false booleans should be omitted")
	}
}

func TestStartDubNotCached(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/dubbing" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("target_lang") != "es" {
			t.Errorf("target_lang = %q", r.FormValue("target_lang"))
		}
		fh, _, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(fh)
		if string(b) != "ID3data" {
			t.Errorf("file body %q", b)
		}
		_, _ = w.Write([]byte(`{"dubbing_id":"dub1","expected_duration_sec":12.5}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	p := filepath.Join(dir, "clip.mp3")
	_ = os.WriteFile(p, []byte("ID3data"), 0o644)
	c := New("k", srv.URL, filepath.Join(dir, "cache"), 1)
	for i := 0; i < 2; i++ {
		res, err := c.StartDub(context.Background(), DubRequest{File: p, TargetLang: "es"})
		if err != nil {
			t.Fatal(err)
		}
		if res.DubbingID != "dub1" || res.ExpectedDurationSec != 12.5 {
			t.Errorf("got %+v", res)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("creation must not be cached: %d calls", calls.Load())
	}
}

func TestDubSRTFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/dubbing/d1/transcripts/es/format/srt":
			_, _ = w.Write([]byte(`{"transcript_format":"srt","srt":"1\n00:00:00,000 --> 00:00:01,000\nHola\n"}`))
		case "/v1/dubbing/d2/transcripts/es/format/srt":
			http.Error(w, `{"detail":"not found"}`, http.StatusNotFound)
		case "/v1/dubbing/d2/transcript/es":
			if r.URL.Query().Get("format_type") != "srt" {
				t.Errorf("format_type %q", r.URL.Query().Get("format_type"))
			}
			_, _ = w.Write([]byte("1\n00:00:00,000 --> 00:00:01,000\nViejo\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New("k", srv.URL, "", 1)
	s, err := c.DubSRT(context.Background(), "d1", "es")
	if err != nil || s == "" || s[len(s)-5:] != "Hola\n" {
		t.Fatalf("d1: %q %v", s, err)
	}
	s, err = c.DubSRT(context.Background(), "d2", "es")
	if err != nil || s[len(s)-6:] != "Viejo\n" {
		t.Fatalf("d2: %q %v", s, err)
	}
	if _, err := c.DubSRT(context.Background(), "d3", "es"); err == nil {
		t.Fatal("d3 should fail")
	}
}

func TestMediaExt(t *testing.T) {
	cases := map[string]string{
		"\x00\x00\x00\x18ftypmp42xxxx": ".mp4",
		"ID3\x04\x00":                  ".mp3",
		"\xff\xfb\x90\x00":             ".mp3",
		"RIFF\x00\x00\x00\x00WAVEfmt ": ".wav",
		"\x1a\x45\xdf\xa3\x01":         ".webm",
		"hello":                        ".bin",
	}
	for in, want := range cases {
		if got := MediaExt([]byte(in)); got != want {
			t.Errorf("MediaExt(%q) = %s, want %s", in, got, want)
		}
	}
}
