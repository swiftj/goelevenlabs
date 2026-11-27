package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
	"github.com/swiftj/goelevenlabs/internal/scene"
)

func remixApp(t *testing.T, h http.HandlerFunc) *App {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	return &App{
		Cfg:    &config.Config{OutputDir: dir},
		Client: eleven.New("test-key", srv.URL, t.TempDir(), 1),
		Cast:   scene.OpenCast(dir),
	}
}

func TestRemixVoiceTool(t *testing.T) {
	remixCalls := 0
	var path string
	var body map[string]any
	a := remixApp(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/remix") {
			remixCalls++
			path = r.URL.Path
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			_, _ = w.Write([]byte(`{"previews":[{"generated_voice_id":"g1","audio_base_64":"aGVsbG8=","media_type":"audio/mpeg","duration_secs":1.234,"language":"en"},{"generated_voice_id":"g2","audio_base_64":"d29ybGQ=","media_type":"audio/mpeg","duration_secs":2,"language":"en"}],"text":"preview text"}`))
			return
		}
		t.Errorf("unexpected request %s", r.URL.Path)
		http.NotFound(w, r)
	})
	if err := a.Cast.Set(scene.CastMember{Name: "Szass Tam", VoiceID: "lichVoiceId000000001"}); err != nil {
		t.Fatal(err)
	}
	seed := int64(7)
	in := remixIn{Speaker: "szass tam", Description: "possessed, deeper, echoing", Seed: &seed}
	out, err := a.remixVoice(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/text-to-voice/lichVoiceId000000001/remix" || out.SourceVoiceID != "lichVoiceId000000001" {
		t.Errorf("path %s source %s", path, out.SourceVoiceID)
	}
	if body["voice_description"] != "possessed, deeper, echoing" || body["auto_generate_text"] != true || body["seed"] != float64(7) {
		t.Errorf("body %v", body)
	}
	if len(out.Previews) != 2 || out.Previews[1].GeneratedVoiceID != "g2" || out.Previews[0].Seconds != 1.23 || out.Text != "preview text" {
		t.Fatalf("out %+v", out)
	}
	if b, err := os.ReadFile(out.Previews[0].File); err != nil || string(b) != "hello" {
		t.Errorf("preview 1 file: %q %v", b, err)
	}
	if !strings.Contains(out.Previews[0].File, "voice_previews") {
		t.Errorf("preview dir %s", out.Previews[0].File)
	}
	if !strings.Contains(out.Note, "save_designed_voice") || !strings.Contains(out.Note, "no voice was saved") {
		t.Errorf("note %q", out.Note)
	}

	// Identical request is served from cache; fresh asks again.
	if out, err = a.remixVoice(context.Background(), in); err != nil || !out.Cached || remixCalls != 1 {
		t.Errorf("cached: %v calls=%d err=%v", out != nil && out.Cached, remixCalls, err)
	}
	in.Fresh = true
	if out, err = a.remixVoice(context.Background(), in); err != nil || out.Cached || remixCalls != 2 {
		t.Errorf("fresh: calls=%d err=%v", remixCalls, err)
	}

	// A raw voice_id is used as is.
	if out, err = a.remixVoice(context.Background(), remixIn{Speaker: "abcdefghij0123456789", Description: "younger"}); err != nil || path != "/v1/text-to-voice/abcdefghij0123456789/remix" {
		t.Errorf("voice id speaker: %s %v", path, err)
	}

	if _, err := a.remixVoice(context.Background(), remixIn{Speaker: "szass tam", Description: "x"}); err == nil {
		t.Error("expected short description error")
	}
	if _, err := a.remixVoice(context.Background(), remixIn{Speaker: "szass tam", Description: "older", Text: "too short"}); err == nil {
		t.Error("expected text length error")
	}
}

func TestRemixVoiceLibraryAndUnknown(t *testing.T) {
	var path string
	a := remixApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/voices":
			_, _ = w.Write([]byte(`{"voices":[{"voice_id":"otherVoice0000000001","name":"Skerrit the Elder"},{"voice_id":"skerritVoice00000001","name":"TW - Skerrit"}]}`))
		case strings.HasSuffix(r.URL.Path, "/remix"):
			path = r.URL.Path
			_, _ = w.Write([]byte(`{"previews":[],"text":"t"}`))
		default:
			http.NotFound(w, r)
		}
	})
	if _, err := a.remixVoice(context.Background(), remixIn{Speaker: "Skerrit", Description: "older"}); err != nil || path != "/v1/text-to-voice/skerritVoice00000001/remix" {
		t.Errorf("library speaker: %s %v", path, err)
	}
	path = ""
	_, err := a.remixVoice(context.Background(), remixIn{Speaker: "Nobody", Description: "older"})
	if err == nil || !strings.Contains(err.Error(), "no voice for speaker") || path != "" {
		t.Errorf("unknown speaker: err=%v path=%s", err, path)
	}
}
