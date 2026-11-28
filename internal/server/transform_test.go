package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/audio"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
	"github.com/swiftj/goelevenlabs/internal/scene"
)

// mockAPI records each request path (with voice id) and the uploaded file name.
type mockAPI struct {
	mu    sync.Mutex
	paths []string
	files []string
}

func newTestApp(t *testing.T) (*App, *mockAPI, string) {
	t.Helper()
	m := &mockAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/voices" {
			_ = json.NewEncoder(w).Encode(map[string]any{"voices": []map[string]string{
				{"voice_id": "LIBvoice000000000001", "name": "TW - Skerrit"},
			}})
			return
		}
		m.mu.Lock()
		m.paths = append(m.paths, r.URL.Path)
		if err := r.ParseMultipartForm(1 << 20); err == nil {
			if _, fh, err := r.FormFile("audio"); err == nil {
				m.files = append(m.files, fh.Filename)
			}
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte("ID3notreallymp3"))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	a := &App{
		Cfg:    &config.Config{OutputDir: filepath.Join(dir, "out")},
		Client: eleven.New("test-key", srv.URL, filepath.Join(dir, "cache"), 1),
		Cast:   scene.OpenCast(dir),
	}
	if err := a.Cast.Set(scene.CastMember{Name: "Lich", VoiceID: "CASTvoice00000000001"}); err != nil {
		t.Fatal(err)
	}
	return a, m, dir
}

func (m *mockAPI) calls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.paths...)
}

// writeWAV writes a tiny WAV whose header claims the given duration (byte rate 100/s).
func writeWAV(t *testing.T, p string, secs int) {
	t.Helper()
	n := secs * 100
	b := make([]byte, 44+n)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+n))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 50)
	binary.LittleEndian.PutUint32(b[28:], 100)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(n))
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceChangerResolvesCastAndCaches(t *testing.T) {
	a, m, dir := newTestApp(t)
	in := filepath.Join(dir, "take.wav")
	writeWAV(t, in, 10)
	ctx := context.Background()
	var first *transformOut
	for i := 0; i < 2; i++ {
		out, err := a.voiceChange(ctx, voiceChangeIn{Audio: in, Speaker: "lich", Filename: "lich_take"})
		if err != nil {
			t.Fatal(err)
		}
		if out.VoiceID != "CASTvoice00000000001" || out.Cached != (i == 1) || out.InputSeconds != 10 {
			t.Errorf("call %d: %+v", i, out)
		}
		first = out
	}
	if got := m.calls(); len(got) != 1 || got[0] != "/v1/voice-changer/CASTvoice00000000001" {
		t.Errorf("api calls = %v, want one voice-changer call", got)
	}
	if m.files[0] != "take.wav" {
		t.Errorf("uploaded %q", m.files[0])
	}
	want := filepath.Join(a.Cfg.OutputDir, "voice_changer", "lich_take.mp3")
	if first.File != want {
		t.Errorf("file = %s, want %s", first.File, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
}

func TestResolveSpeaker(t *testing.T) {
	a, _, _ := newTestApp(t)
	ctx := context.Background()
	for speaker, want := range map[string]string{
		"Lich":                 "CASTvoice00000000001",
		"Abcdefghij0123456789": "Abcdefghij0123456789",
		"skerrit":              "LIBvoice000000000001",
	} {
		got, err := a.resolveSpeaker(ctx, speaker)
		if err != nil || got != want {
			t.Errorf("%s -> %q, %v; want %q", speaker, got, err, want)
		}
	}
	if _, err := a.resolveSpeaker(ctx, "Nobody"); err == nil {
		t.Error("unknown speaker resolved")
	}
}

func TestTransformRejectsBadFiles(t *testing.T) {
	a, m, dir := newTestApp(t)
	ctx := context.Background()
	txt := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txt, []byte("hello"), 0o644)
	empty := filepath.Join(dir, "empty.mp3")
	_ = os.WriteFile(empty, nil, 0o644)
	big := filepath.Join(dir, "big.mp3")
	f, _ := os.Create(big)
	_ = f.Truncate(eleven.TransformMaxBytes + 1)
	f.Close()
	for name, p := range map[string]string{"txt": txt, "empty": empty, "missing": filepath.Join(dir, "nope.mp3"), "dir": dir, "big": big, "blank": ""} {
		if _, err := a.isolate(ctx, isolateIn{Audio: p}); err == nil {
			t.Errorf("%s: isolate accepted", name)
		}
		if _, err := a.voiceChange(ctx, voiceChangeIn{Audio: p, Speaker: "Lich"}); err == nil {
			t.Errorf("%s: voice_changer accepted", name)
		}
	}
	ok := filepath.Join(dir, "ok.wav")
	writeWAV(t, ok, 1)
	if _, err := a.voiceChange(ctx, voiceChangeIn{Audio: ok}); err == nil || !strings.Contains(err.Error(), "speaker") {
		t.Errorf("missing speaker: %v", err)
	}
	bad := 1.5
	if _, err := a.voiceChange(ctx, voiceChangeIn{Audio: ok, Speaker: "Lich", Stability: &bad}); err == nil {
		t.Error("stability 1.5 accepted")
	}
	if got := m.calls(); len(got) != 0 {
		t.Errorf("bad inputs reached the API: %v", got)
	}
}

func TestTransformConfirmGate(t *testing.T) {
	a, m, dir := newTestApp(t)
	ctx := context.Background()
	long := filepath.Join(dir, "long.wav")
	writeWAV(t, long, 301)
	out, err := a.isolate(ctx, isolateIn{Audio: long})
	if err != nil || out.Status != "not_sent" || out.InputSeconds != 301 || out.File != "" {
		t.Fatalf("no confirm: %+v %v", out, err)
	}
	out, err = a.voiceChange(ctx, voiceChangeIn{Audio: long, Speaker: "Lich"})
	if err != nil || out.Status != "not_sent" {
		t.Fatalf("voice_changer no confirm: %+v %v", out, err)
	}
	if len(m.calls()) != 0 {
		t.Fatal("unconfirmed long input reached the API")
	}
	// Unknown duration (m4a): file size is the proxy.
	m4a := filepath.Join(dir, "long.m4a")
	f, _ := os.Create(m4a)
	_ = f.Truncate(sizeProxyBytes + 1)
	f.Close()
	if out, _ := a.isolate(ctx, isolateIn{Audio: m4a}); out == nil || out.Status != "not_sent" {
		t.Errorf("m4a size proxy: %+v", out)
	}
	out, err = a.isolate(ctx, isolateIn{Audio: long, Confirm: true, OutputDir: filepath.Join(dir, "custom")})
	if err != nil || out.Status != "" || filepath.Dir(out.File) != filepath.Join(dir, "custom") {
		t.Fatalf("confirmed: %+v %v", out, err)
	}
	if got := m.calls(); len(got) != 1 || got[0] != "/v1/audio-isolation" {
		t.Errorf("api calls = %v", got)
	}
}

func TestAudioSecondsMP3(t *testing.T) {
	b, _, err := audio.EncodeMP3(audio.NewSilence(2), "builtin")
	if err != nil {
		t.Skip("mp3 encoder unavailable:", err)
	}
	p := filepath.Join(t.TempDir(), "s.mp3")
	_ = os.WriteFile(p, b, 0o644)
	secs, ok := audioSeconds(p)
	if !ok || math.Abs(secs-2) > 0.2 {
		t.Errorf("secs = %v ok = %v", secs, ok)
	}
}

func TestTransformToolsRegistered(t *testing.T) {
	a, _, dir := newTestApp(t)
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	a.addTransformTools(s)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	lt, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range lt.Tools {
		names[tl.Name] = true
	}
	if !names["voice_changer"] || !names["isolate_audio"] {
		t.Fatalf("tools = %v", names)
	}
	in := filepath.Join(dir, "x.wav")
	writeWAV(t, in, 1)
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "isolate_audio", Arguments: map[string]any{"audio": in}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if txt := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, `"file":`) {
		t.Errorf("result %s", txt)
	}
}
