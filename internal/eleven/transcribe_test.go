package eleven

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func trSTTServer(t *testing.T, body string, check func(*http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse: %v", err)
		}
		if check != nil {
			check(r)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func trTmpAudio(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "talk.mp3")
	if err := os.WriteFile(p, []byte("ID3fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTranscribeSendsFields(t *testing.T) {
	f := false
	srv := trSTTServer(t, `{"language_code":"eng","language_probability":0.9,"text":"Hi.","words":[{"text":"Hi.","start":0.1,"end":0.4,"type":"word","speaker_id":"speaker_0","logprob":0}],"audio_duration_secs":1.5}`,
		func(r *http.Request) {
			if r.URL.Path != "/v1/speech-to-text" {
				t.Errorf("path %s", r.URL.Path)
			}
			want := map[string]string{"model_id": "scribe_v3", "language_code": "en", "diarize": "true", "num_speakers": "2",
				"tag_audio_events": "false", "timestamps_granularity": "character", "webhook": "false"}
			for k, v := range want {
				if got := r.FormValue(k); got != v {
					t.Errorf("%s = %q, want %q", k, got, v)
				}
			}
			if _, fh, err := r.FormFile("file"); err != nil || fh.Filename != "talk.mp3" {
				t.Errorf("file part: %v", err)
			}
		})
	c := New("test-key", srv.URL, "", 1)
	res, raw, err := c.Transcribe(context.Background(), STTRequest{File: trTmpAudio(t), ModelID: "scribe_v3", LanguageCode: "en",
		Diarize: true, NumSpeakers: 2, TagAudioEvents: &f, TimestampsGranularity: "character"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.LanguageCode != "eng" || len(res.Words) != 1 || res.Words[0].SpeakerID != "speaker_0" || *res.AudioDurationSecs != 1.5 || len(raw.Body) == 0 {
		t.Errorf("parsed %+v", res)
	}
}

func TestTranscribeDefaultsAndValidation(t *testing.T) {
	fields, err := STTRequest{}.Fields()
	if err != nil || fields["model_id"] != DefaultSTTModel || len(fields) != 2 {
		t.Errorf("defaults %v %v", fields, err)
	}
	if _, err := (STTRequest{NumSpeakers: 40}).Fields(); err == nil {
		t.Error("num_speakers 40 accepted")
	}
	if _, err := (STTRequest{TimestampsGranularity: "frame"}).Fields(); err == nil {
		t.Error("bad granularity accepted")
	}
}

func TestTranscribeRejectsNonTranscript(t *testing.T) {
	for _, body := range []string{`{"transcripts":[{"text":"a","words":[]}]}`, `{"message":"accepted","request_id":"x"}`} {
		srv := trSTTServer(t, body, nil)
		c := New("test-key", srv.URL, "", 1)
		if _, _, err := c.Transcribe(context.Background(), STTRequest{File: trTmpAudio(t)}, false); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestAlign(t *testing.T) {
	srv := trSTTServer(t, `{"characters":[],"words":[{"text":"Hello","start":0,"end":0.5,"loss":0.1}],"loss":0.12}`, func(r *http.Request) {
		if r.URL.Path != "/v1/forced-alignment" || r.FormValue("text") != "Hello" {
			t.Errorf("path %s text %q", r.URL.Path, r.FormValue("text"))
		}
	})
	c := New("test-key", srv.URL, "", 1)
	res, _, err := c.Align(context.Background(), trTmpAudio(t), "Hello", false)
	if err != nil || len(res.Words) != 1 || res.Loss != 0.12 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, _, err := c.Align(context.Background(), trTmpAudio(t), "", false); err == nil || !strings.Contains(err.Error(), "no text") {
		t.Errorf("empty text: %v", err)
	}
}
