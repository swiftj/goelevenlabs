package eleven

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRemixVoice(t *testing.T) {
	calls := 0
	var gotPath, gotQuery string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotPath, gotQuery = r.URL.EscapedPath(), r.URL.Query().Get("output_format")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		_, _ = w.Write([]byte(`{"previews":[{"generated_voice_id":"g1","audio_base_64":"aGk=","media_type":"audio/mpeg","duration_secs":3.2,"language":"en"},{"generated_voice_id":"g2","audio_base_64":"aGk=","media_type":"audio/mpeg","duration_secs":2,"language":null}],"text":"auto text"}`))
	}))
	defer srv.Close()
	c := New("test-key", srv.URL, t.TempDir(), 1)
	ps := 0.3
	req := VoiceRemixRequest{Description: "older and hoarse", AutoText: true, PromptStrength: &ps}
	got, text, cached, err := c.RemixVoice(context.Background(), "abcdefghij0123456789", req, true)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/text-to-voice/abcdefghij0123456789/remix" || gotQuery != DefaultFormat {
		t.Errorf("path %s query %s", gotPath, gotQuery)
	}
	if gotBody["voice_description"] != "older and hoarse" || gotBody["auto_generate_text"] != true || gotBody["prompt_strength"] != 0.3 {
		t.Errorf("body %v", gotBody)
	}
	for _, k := range []string{"text", "seed", "loudness", "remixing_session_id", "model_id"} {
		if _, ok := gotBody[k]; ok {
			t.Errorf("unexpected field %s in %v", k, gotBody)
		}
	}
	if len(got) != 2 || got[0].GeneratedVoiceID != "g1" || got[0].Duration != 3.2 || text != "auto text" || cached {
		t.Fatalf("decoded %+v %q %v", got, text, cached)
	}
	if _, _, cached, err = c.RemixVoice(context.Background(), "abcdefghij0123456789", req, true); err != nil || !cached || calls != 1 {
		t.Errorf("second call: cached=%v calls=%d err=%v", cached, calls, err)
	}
	if _, _, cached, _ = c.RemixVoice(context.Background(), "abcdefghij0123456789", req, false); cached || calls != 2 {
		t.Errorf("fresh call: cached=%v calls=%d", cached, calls)
	}
	if _, _, _, err := c.RemixVoice(context.Background(), "", req, true); err == nil {
		t.Error("expected error for empty voice id")
	}
}
