package eleven

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDoMultipartSendsFieldsFilesAndCaches(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("xi-api-key") != "test-key" {
			t.Errorf("missing api key header")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse: %v", err)
		}
		if r.FormValue("model_id") != "m1" {
			t.Errorf("model_id = %q", r.FormValue("model_id"))
		}
		f, fh, err := r.FormFile("audio")
		if err != nil {
			t.Fatalf("file: %v", err)
		}
		b, _ := io.ReadAll(f)
		if string(b) != "ID3fake" || fh.Filename != "in.mp3" || fh.Header.Get("Content-Type") != "audio/mpeg" {
			t.Errorf("file part: %q %q %q", b, fh.Filename, fh.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte("OUT"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	in := filepath.Join(dir, "in.mp3")
	_ = os.WriteFile(in, []byte("ID3fake"), 0o644)
	c := New("test-key", srv.URL, filepath.Join(dir, "cache"), 2)

	for i := 0; i < 2; i++ {
		r, err := c.DoMultipart(context.Background(), "/v1/x", nil, map[string]string{"model_id": "m1"}, []FilePart{{Field: "audio", Path: in}}, true)
		if err != nil {
			t.Fatal(err)
		}
		if string(r.Body) != "OUT" || r.Cached != (i == 1) {
			t.Errorf("call %d: body %q cached %v", i, r.Body, r.Cached)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("server called %d times, want 1 (second call cached)", calls.Load())
	}
}

func TestDoMultipartNoKey(t *testing.T) {
	c := New("", "http://127.0.0.1:1", "", 1)
	if _, err := c.DoMultipart(context.Background(), "/v1/x", nil, nil, nil, false); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("want no-key error, got %v", err)
	}
}

func TestCheckUpload(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "a.WAV")
	_ = os.WriteFile(ok, []byte("RIFF"), 0o644)
	empty := filepath.Join(dir, "e.mp3")
	_ = os.WriteFile(empty, nil, 0o644)

	if _, n, err := CheckUpload(ok, 0, ".wav", ".mp3"); err != nil || n != 4 {
		t.Errorf("ok file: %d %v", n, err)
	}
	for name, p := range map[string]string{"missing": filepath.Join(dir, "nope.mp3"), "dir": dir, "empty": empty} {
		if _, _, err := CheckUpload(p, 0); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if _, _, err := CheckUpload(ok, 2); err == nil {
		t.Error("expected size-limit error")
	}
	if _, _, err := CheckUpload(ok, 0, ".mp3"); err == nil {
		t.Error("expected type error")
	}
}

func TestBilledUploadNotRetriedAfter5xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.mp3")
	_ = os.WriteFile(in, []byte("ID3"), 0o644)
	c := New("k", srv.URL, "", 1)
	_, err := c.DoMultipart(context.Background(), "/v1/x", nil, nil, []FilePart{{Field: "file", Path: in}}, false)
	if err == nil || !strings.Contains(err.Error(), "not retried") {
		t.Fatalf("want not-retried error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("billed upload sent %d times after a 5xx, want 1", calls.Load())
	}
}

func TestBilledUploadRetriedAfter429(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.mp3")
	_ = os.WriteFile(in, []byte("ID3"), 0o644)
	c := New("k", srv.URL, "", 1)
	r, err := c.DoMultipart(context.Background(), "/v1/x", nil, nil, []FilePart{{Field: "file", Path: in}}, false)
	if err != nil || string(r.Body) != "ok" || calls.Load() != 2 {
		t.Fatalf("429 should be retried once: %v %d", err, calls.Load())
	}
}

func TestDropRemovesCachedResponse(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("bad"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.mp3")
	_ = os.WriteFile(in, []byte("ID3"), 0o644)
	c := New("k", srv.URL, filepath.Join(dir, "cache"), 1)
	r, _ := c.DoMultipart(context.Background(), "/v1/x", nil, nil, []FilePart{{Field: "file", Path: in}}, true)
	c.Drop(r)
	if _, err := c.DoMultipart(context.Background(), "/v1/x", nil, nil, []FilePart{{Field: "file", Path: in}}, true); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("dropped response was served from cache (calls=%d)", calls.Load())
	}
}
