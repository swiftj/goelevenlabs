package eleven

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCloneVoiceSendsSamples(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.mp3"), filepath.Join(dir, "b.wav")
	_ = os.WriteFile(a, []byte("ID3a"), 0o644)
	_ = os.WriteFile(b, []byte("RIFFb"), 0o644)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/voices/add" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("name") != "Narrator" || r.FormValue("description") != "warm" || r.FormValue("remove_background_noise") != "true" {
			t.Errorf("fields %v", r.MultipartForm.Value)
		}
		var labels map[string]string
		if err := json.Unmarshal([]byte(r.FormValue("labels")), &labels); err != nil || labels["accent"] != "en-GB" {
			t.Errorf("labels %q %v", r.FormValue("labels"), err)
		}
		fs := r.MultipartForm.File["files"]
		if len(fs) != 2 || fs[0].Filename != "a.mp3" || fs[1].Filename != "b.wav" {
			t.Errorf("files %v", fs)
		}
		_, _ = w.Write([]byte(`{"voice_id":"v123","requires_verification":true,"library_voice_match":{"library_voice_id":"L1","public_owner_id":"O1"}}`))
	}))
	defer srv.Close()
	c := New("test-key", srv.URL, t.TempDir(), 1)
	req := CloneRequest{Name: "Narrator", Files: []string{a, b}, RemoveBackgroundNoise: true, Description: "warm", Labels: map[string]string{"accent": "en-GB"}}
	for i := 0; i < 2; i++ {
		res, err := c.CloneVoice(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if res.VoiceID != "v123" || !res.RequiresVerification || res.LibraryVoiceMatch == nil || res.LibraryVoiceMatch.PublicOwnerID != "O1" {
			t.Errorf("res %+v", res)
		}
	}
	if calls != 2 {
		t.Errorf("clone must never be cached: calls=%d", calls)
	}
}

func TestCloneVoiceValidates(t *testing.T) {
	c := New("test-key", "http://127.0.0.1:1", "", 1)
	if _, err := c.CloneVoice(context.Background(), CloneRequest{Name: "x"}); err == nil {
		t.Error("no files accepted")
	}
	if _, err := c.CloneVoice(context.Background(), CloneRequest{Files: []string{"a.mp3"}}); err == nil {
		t.Error("no name accepted")
	}
}
