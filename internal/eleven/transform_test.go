package eleven

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestVoiceChangeRequestShapeAndCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/voice-changer/VOICEabcdefghij12345" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if f := r.URL.Query().Get("output_format"); f != DefaultFormat {
			t.Errorf("output_format = %q", f)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse: %v", err)
		}
		if v := r.FormValue("model_id"); v != "eleven_multilingual_sts_v2" {
			t.Errorf("model_id = %q", v)
		}
		if v := r.FormValue("seed"); v != "42" {
			t.Errorf("seed = %q", v)
		}
		if v := r.FormValue("remove_background_noise"); v != "true" {
			t.Errorf("remove_background_noise = %q", v)
		}
		var vs map[string]any
		if err := json.Unmarshal([]byte(r.FormValue("voice_settings")), &vs); err != nil {
			t.Errorf("voice_settings %q: %v", r.FormValue("voice_settings"), err)
		}
		if vs["stability"] != 0.3 || vs["similarity_boost"] != 0.9 || len(vs) != 2 {
			t.Errorf("voice_settings = %v", vs)
		}
		f, fh, err := r.FormFile("audio")
		if err != nil {
			t.Fatalf("audio part: %v", err)
		}
		b, _ := io.ReadAll(f)
		if string(b) != "RIFFin" || fh.Filename != "take.wav" || fh.Header.Get("Content-Type") != "audio/wav" {
			t.Errorf("audio part: %q %q %q", b, fh.Filename, fh.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte("MP3OUT"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	in := filepath.Join(dir, "take.wav")
	_ = os.WriteFile(in, []byte("RIFFin"), 0o644)
	c := New("test-key", srv.URL, filepath.Join(dir, "cache"), 1)
	st, sim, seed := 0.3, 0.9, int64(42)
	req := VoiceChangeRequest{Audio: in, ModelID: "eleven_multilingual_sts_v2", Seed: &seed, RemoveBackgroundNoise: true,
		Settings: STSVoiceSettings{Stability: &st, SimilarityBoost: &sim}}
	for i := 0; i < 2; i++ {
		r, err := c.VoiceChange(context.Background(), "VOICEabcdefghij12345", req, true)
		if err != nil {
			t.Fatal(err)
		}
		if string(r.Body) != "MP3OUT" || r.Cached != (i == 1) {
			t.Errorf("call %d: %q cached=%v", i, r.Body, r.Cached)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("server called %d times, want 1", calls.Load())
	}
}

func TestVoiceChangeMinimalFieldsAndSeedRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		for _, k := range []string{"model_id", "voice_settings", "seed", "remove_background_noise"} {
			if _, ok := r.MultipartForm.Value[k]; ok {
				t.Errorf("unexpected field %s", k)
			}
		}
		_, _ = w.Write([]byte("X"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := filepath.Join(dir, "a.mp3")
	_ = os.WriteFile(in, []byte("ID3"), 0o644)
	c := New("test-key", srv.URL, "", 1)
	if _, err := c.VoiceChange(context.Background(), "v", VoiceChangeRequest{Audio: in}, false); err != nil {
		t.Fatal(err)
	}
	bad := int64(-1)
	if _, err := c.VoiceChange(context.Background(), "v", VoiceChangeRequest{Audio: in, Seed: &bad}, false); err == nil {
		t.Error("negative seed accepted")
	}
	if _, err := c.VoiceChange(context.Background(), " ", VoiceChangeRequest{Audio: in}, false); err == nil {
		t.Error("empty voice id accepted")
	}
}

func TestIsolateAudioRequestShape(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/audio-isolation" || r.URL.RawQuery != "" {
			t.Errorf("got %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		f, fh, err := r.FormFile("audio")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		if string(b) != "noisy" || fh.Filename != "street.m4a" {
			t.Errorf("audio part %q %q", b, fh.Filename)
		}
		_, _ = w.Write([]byte("CLEAN"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := filepath.Join(dir, "street.m4a")
	_ = os.WriteFile(in, []byte("noisy"), 0o644)
	c := New("test-key", srv.URL, filepath.Join(dir, "cache"), 1)
	for i := 0; i < 2; i++ {
		r, err := c.IsolateAudio(context.Background(), in, true)
		if err != nil || string(r.Body) != "CLEAN" || r.Cached != (i == 1) {
			t.Fatalf("call %d: %v %+v", i, err, r)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("server called %d times, want 1", calls.Load())
	}
}
