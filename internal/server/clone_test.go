package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swiftj/goelevenlabs/internal/scene"
)

// cloneWAV writes a silent mono 16-bit 8 kHz WAV of secs seconds.
func cloneWAV(t *testing.T, dir, name string, secs int) string {
	t.Helper()
	data := 8000 * 2 * secs
	le32 := func(v int) []byte { return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }
	var b []byte
	b = append(b, "RIFF"...)
	b = append(b, le32(36+data)...)
	b = append(b, "WAVEfmt "...)
	b = append(b, le32(16)...)
	b = append(b, 1, 0, 1, 0)
	b = append(b, le32(8000)...)
	b = append(b, le32(16000)...)
	b = append(b, 2, 0, 16, 0)
	b = append(b, "data"...)
	b = append(b, le32(data)...)
	b = append(b, make([]byte, data)...)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloneVoiceTool(t *testing.T) {
	calls := 0
	a := remixApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/voices/add" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if n := len(r.MultipartForm.File["files"]); n != 2 {
			t.Errorf("files %d", n)
		}
		_, _ = w.Write([]byte(`{"voice_id":"cloneVoiceId00000001","requires_verification":false}`))
	})
	dir := t.TempDir()
	in := cloneIn{Name: "Narrator", Files: []string{cloneWAV(t, dir, "a.wav", 30), cloneWAV(t, dir, "b.wav", 60)}, CastAs: "Narrator", Group: "crew"}

	out, err := a.cloneVoice(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_confirm" || calls != 0 || out.Samples != 2 || out.TotalMinutes != 1.5 {
		t.Fatalf("summary %+v calls=%d", out, calls)
	}
	for _, s := range []string{"2 sample", "1.5 minutes", "voice slot", "permission", "confirm:true", `"Narrator" in the cast`} {
		if !strings.Contains(out.Note, s) {
			t.Errorf("note lacks %q: %s", s, out.Note)
		}
	}

	in.Confirm = true
	if out, err = a.cloneVoice(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if out.Status != "created" || out.VoiceID != "cloneVoiceId00000001" || out.CastAs != "Narrator" || calls != 1 || !strings.Contains(out.Note, "permission") {
		t.Errorf("created %+v calls=%d", out, calls)
	}
	m, ok := a.Cast.Get("Narrator")
	if !ok || m.VoiceID != "cloneVoiceId00000001" || m.Voice != "Narrator" || m.Group != "crew" {
		t.Errorf("cast %+v", m)
	}
}

func TestCloneVoiceKeepsCastSettings(t *testing.T) {
	a := remixApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"voice_id":"newVoice","requires_verification":true}`))
	})
	if err := a.Cast.Set(scene.CastMember{Name: "Lich", VoiceID: "old", Group: "villains", Notes: "keep"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "s.m4a")
	_ = os.WriteFile(p, []byte("fake"), 0o644)
	out, err := a.cloneVoice(context.Background(), cloneIn{Name: "Lich clone", Files: []string{p}, CastAs: "Lich", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.RequiresVerification || !strings.Contains(out.Note, "verification") || out.TotalMinutes != 0 {
		t.Errorf("out %+v", out)
	}
	m, _ := a.Cast.Get("Lich")
	if m.VoiceID != "newVoice" || m.Group != "villains" || m.Notes != "keep" {
		t.Errorf("cast %+v", m)
	}
}

func TestCloneVoiceRejects(t *testing.T) {
	a := remixApp(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("no request expected: %s", r.URL.Path) })
	dir := t.TempDir()
	good := cloneWAV(t, dir, "a.wav", 1)
	txt := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txt, []byte("hi"), 0o644)
	many := make([]string, 26)
	for i := range many {
		many[i] = good
	}
	for name, in := range map[string]cloneIn{
		"no name":   {Files: []string{good}},
		"no files":  {Name: "x"},
		"too many":  {Name: "x", Files: many},
		"missing":   {Name: "x", Files: []string{filepath.Join(dir, "nope.mp3")}},
		"bad ext":   {Name: "x", Files: []string{txt}},
		"duplicate": {Name: "x", Files: []string{good, good}},
	} {
		in.Confirm = true
		if _, err := a.cloneVoice(context.Background(), in); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
