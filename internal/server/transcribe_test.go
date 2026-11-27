package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/swiftj/goelevenlabs/internal/config"
	"github.com/swiftj/goelevenlabs/internal/eleven"
)

const trDiarizedResp = `{"language_code":"eng","language_probability":0.98,"text":"Hello there. How are you? I am fine (laughs).",
"audio_duration_secs":75.5,"words":[
{"text":"Hello","start":0.0,"end":0.4,"type":"word","speaker_id":"speaker_0","logprob":0},
{"text":" ","start":0.4,"end":0.5,"type":"spacing","speaker_id":"speaker_0","logprob":0},
{"text":"there.","start":0.5,"end":0.9,"type":"word","speaker_id":"speaker_0","logprob":0},
{"text":"How","start":1.0,"end":1.2,"type":"word","speaker_id":"speaker_0","logprob":0},
{"text":"are","start":1.2,"end":1.4,"type":"word","speaker_id":"speaker_0","logprob":0},
{"text":"you?","start":1.4,"end":1.8,"type":"word","speaker_id":"speaker_0","logprob":0},
{"text":"I","start":62.0,"end":62.2,"type":"word","speaker_id":"speaker_1","logprob":0},
{"text":"am","start":62.2,"end":62.4,"type":"word","speaker_id":"speaker_1","logprob":0},
{"text":"fine","start":62.4,"end":62.8,"type":"word","speaker_id":"speaker_1","logprob":0},
{"text":"(laughs).","start":62.9,"end":63.5,"type":"audio_event","speaker_id":"speaker_1","logprob":0}]}`

type trFakeAPI struct {
	srv   *httptest.Server
	calls atomic.Int32
	last  atomic.Value // url.Values of the last form
}

func newTrFakeAPI(t *testing.T, body string) *trFakeAPI {
	f := &trFakeAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse: %v", err)
		}
		f.last.Store(r.MultipartForm.Value)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func trTestApp(t *testing.T, base string) (*App, string) {
	dir := t.TempDir()
	return &App{Cfg: &config.Config{OutputDir: dir}, Client: eleven.New("test-key", base, filepath.Join(dir, "cache"), 1)}, dir
}

func trWriteFile(t *testing.T, dir, name string, b []byte) string {
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func trRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTranscribeDiarized(t *testing.T) {
	api := newTrFakeAPI(t, trDiarizedResp)
	a, dir := trTestApp(t, api.srv.URL)
	in := transcribeIn{File: trWriteFile(t, t.TempDir(), "interview.mp3", []byte("ID3fake")), Diarize: true, NumSpeakers: 2, KeepJSON: true}
	out, err := a.transcribe(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	form := api.last.Load().(map[string][]string)
	if form["diarize"][0] != "true" || form["num_speakers"][0] != "2" || form["model_id"][0] != "scribe_v2" {
		t.Errorf("form %v", form)
	}
	if out.Status != "done" || out.Speakers != 2 || out.Language != "eng" || out.Seconds != 75.5 || out.Cached {
		t.Errorf("out %+v", out)
	}
	if want := filepath.Join(dir, "transcripts", "interview.md"); out.Markdown != want {
		t.Errorf("md path %s", out.Markdown)
	}
	md := trRead(t, out.Markdown)
	for _, s := range []string{"**[00:00] Speaker 1:** Hello there. How are you?", "**[01:02] Speaker 2:** I am fine (laughs).", "Speakers: 2", "Duration: 01:15"} {
		if !strings.Contains(md, s) {
			t.Errorf("md missing %q:\n%s", s, md)
		}
	}
	srt := trRead(t, out.SRT)
	want := "1\n00:00:00,000 --> 00:00:00,900\nSpeaker 1: Hello there.\n\n2\n00:00:01,000 --> 00:00:01,800\nSpeaker 1: How are you?\n\n3\n00:01:02,000 --> 00:01:03,500\nSpeaker 2: I am fine (laughs).\n\n"
	if srt != want {
		t.Errorf("srt:\n%q\nwant\n%q", srt, want)
	}
	for _, p := range []string{out.Markdown, out.SRT, out.JSON} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s perms %v %v", p, fi.Mode().Perm(), err)
		}
	}
	if !strings.Contains(trRead(t, out.JSON), `"speaker_1"`) {
		t.Error("raw json not kept")
	}

	// Second identical call is served from the cache.
	out2, err := a.transcribe(context.Background(), in)
	if err != nil || !out2.Cached || api.calls.Load() != 1 {
		t.Errorf("second call cached=%v calls=%d err=%v", out2.Cached, api.calls.Load(), err)
	}
	// fresh:true bypasses it.
	in.Fresh = true
	if _, err := a.transcribe(context.Background(), in); err != nil || api.calls.Load() != 2 {
		t.Errorf("fresh call: calls=%d err=%v", api.calls.Load(), err)
	}
}

func TestTranscribePlain(t *testing.T) {
	api := newTrFakeAPI(t, trDiarizedResp)
	a, _ := trTestApp(t, api.srv.URL)
	out, err := a.transcribe(context.Background(), transcribeIn{File: trWriteFile(t, t.TempDir(), "memo.wav", []byte("RIFFnotreal")), Filename: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := api.last.Load().(map[string][]string)["diarize"]; ok {
		t.Error("diarize sent when not requested")
	}
	if out.Speakers != 0 || !strings.HasSuffix(out.SRT, "notes.srt") || out.JSON != "" {
		t.Errorf("out %+v", out)
	}
	md := trRead(t, out.Markdown)
	if strings.Contains(md, "Speaker") || !strings.Contains(md, "[00:00] Hello there. How are you?\n\n[01:02] I am fine (laughs).") {
		t.Errorf("md:\n%s", md)
	}
	if srt := trRead(t, out.SRT); strings.Contains(srt, "Speaker") || !strings.Contains(srt, "00:00:00,000 --> 00:00:00,900\nHello there.") {
		t.Errorf("srt:\n%s", srt)
	}
	if out.Preview != "Hello there. How are you? I am fine (laughs)." {
		t.Errorf("preview %q", out.Preview)
	}
}

func TestTranscribeNoTimestamps(t *testing.T) {
	api := newTrFakeAPI(t, `{"language_code":"eng","language_probability":1,"text":"`+strings.Repeat("word ", 300)+`","words":[{"text":"word","type":"word","logprob":0}]}`)
	a, _ := trTestApp(t, api.srv.URL)
	out, err := a.transcribe(context.Background(), transcribeIn{File: trWriteFile(t, t.TempDir(), "x.mp3", []byte("ID3")), Timestamps: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if out.SRT != "" || out.Note == "" || !strings.Contains(trRead(t, out.Markdown), "word word") {
		t.Errorf("out %+v", out)
	}
	if n := len([]rune(out.Preview)); n != trPreviewChars+1 {
		t.Errorf("preview length %d", n)
	}
}

func TestTranscribeRejectsBadFiles(t *testing.T) {
	api := newTrFakeAPI(t, trDiarizedResp)
	a, _ := trTestApp(t, api.srv.URL)
	d := t.TempDir()
	for _, f := range []string{trWriteFile(t, d, "doc.pdf", []byte("%PDF")), trWriteFile(t, d, "empty.mp3", nil), filepath.Join(d, "missing.mp3"), d} {
		if _, err := a.transcribe(context.Background(), transcribeIn{File: f}); err == nil {
			t.Errorf("accepted %s", f)
		}
	}
	if _, err := a.transcribe(context.Background(), transcribeIn{File: trWriteFile(t, d, "ok.mp3", []byte("ID3")), NumSpeakers: 99}); err == nil {
		t.Error("accepted num_speakers 99")
	}
	if _, err := a.align(context.Background(), alignIn{File: trWriteFile(t, d, "clip.mp4", []byte("x")), Text: "hi"}); err == nil {
		t.Error("align accepted video")
	}
	if api.calls.Load() != 0 {
		t.Errorf("API called %d times for bad input", api.calls.Load())
	}
}

func trWAVHeader(seconds int) []byte {
	b := make([]byte, 44)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	b[16] = 16
	le := func(off int, v uint32) {
		b[off], b[off+1], b[off+2], b[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	b[20], b[22] = 1, 1
	le(24, 16000)
	le(28, 32000) // byte rate
	b[32], b[34] = 2, 16
	copy(b[36:], "data")
	le(40, uint32(seconds*32000))
	return b
}

func TestTranscribeConfirmGate(t *testing.T) {
	api := newTrFakeAPI(t, trDiarizedResp)
	a, _ := trTestApp(t, api.srv.URL)
	d := t.TempDir()

	big := filepath.Join(d, "big.mp3")
	f, _ := os.Create(big)
	_ = f.Truncate(trConfirmBytes + 1) // sparse
	f.Close()
	out, err := a.transcribe(context.Background(), transcribeIn{File: big})
	if err != nil || out.Status != "not_sent" || !strings.Contains(out.Note, "confirm:true") {
		t.Fatalf("big: %+v %v", out, err)
	}

	long := trWriteFile(t, d, "long.wav", trWAVHeader(45*60)) // header claims 45 min
	if s := trWAVSeconds(long); s != 2700 {
		t.Errorf("wav seconds %v", s)
	}
	out, err = a.transcribe(context.Background(), transcribeIn{File: long})
	if err != nil || out.Status != "not_sent" || !strings.Contains(out.Note, "45:00") {
		t.Fatalf("long: %+v %v", out, err)
	}
	if api.calls.Load() != 0 {
		t.Fatal("API called without confirm")
	}
	out, err = a.transcribe(context.Background(), transcribeIn{File: long, Confirm: true})
	if err != nil || out.Status != "done" || api.calls.Load() != 1 {
		t.Errorf("confirmed: %+v %v", out, err)
	}
	if s := trWAVSeconds(trWriteFile(t, d, "short.wav", trWAVHeader(60))); s != 60 {
		t.Errorf("short wav %v", s)
	}
}

func TestGroupSplitting(t *testing.T) {
	var ws []trWord
	// 30 words at 0.4 s each with no punctuation: must split by the 7 s limit.
	for i := 0; i < 30; i++ {
		ws = append(ws, trWord{Text: "abc", Start: float64(i) * 0.4, End: float64(i)*0.4 + 0.35})
	}
	for _, c := range trGroup(ws, trCueMaxSecs, trCueMaxChars, 0, trCueGapSecs) {
		if c.End-c.Start > trCueMaxSecs {
			t.Errorf("cue too long: %+v", c)
		}
	}
	// Long words split by the character limit.
	ws = nil
	for i := 0; i < 20; i++ {
		ws = append(ws, trWord{Text: "abcdefghijklmnop", Start: float64(i) * 0.1, End: float64(i)*0.1 + 0.1})
	}
	cs := trGroup(ws, trCueMaxSecs, trCueMaxChars, 0, trCueGapSecs)
	if len(cs) < 4 {
		t.Errorf("want >=4 cues, got %d", len(cs))
	}
	for _, c := range cs {
		if len(c.Text) > trCueMaxChars {
			t.Errorf("cue %d chars", len(c.Text))
		}
	}
	// Gap and speaker change split; sentence end splits only cues, not paragraphs.
	ws = []trWord{{Text: "One.", Start: 0, End: 0.5}, {Text: "Two", Start: 0.6, End: 1}, {Text: "three", Start: 5, End: 5.4}, {Text: "four", Start: 5.5, End: 6, Speaker: "B"}}
	if cs := trGroup(ws, trCueMaxSecs, trCueMaxChars, 0, trCueGapSecs); len(cs) != 4 {
		t.Errorf("cues %+v", cs)
	}
	if ps := trGroup(ws, 1e9, trParaMaxChars, trParaSoftChars, trParaGapSecs); len(ps) != 3 || ps[0].Text != "One. Two" {
		t.Errorf("paras %+v", ps)
	}
	if trClock(3725) != "1:02:05" || trSRTTime(3661.5) != "01:01:01,500" || trSpeaker("agent") != "agent" {
		t.Error("time/speaker formatting")
	}
}

func TestAlignTranscript(t *testing.T) {
	api := newTrFakeAPI(t, `{"characters":[],"loss":0.234,"words":[
{"text":"The","start":0.1,"end":0.3,"loss":0.1},{"text":"end.","start":0.3,"end":0.8,"loss":0.2},
{"text":"Really","start":1.0,"end":1.4,"loss":0.3},{"text":"done.","start":1.4,"end":2.0,"loss":0.2}]}`)
	a, dir := trTestApp(t, api.srv.URL)
	d := t.TempDir()
	audio := trWriteFile(t, d, "line.wav", []byte("RIFFx"))
	tf := trWriteFile(t, d, "script.txt", []byte("The end. Really done."))
	out, err := a.align(context.Background(), alignIn{File: audio, TextFile: tf, KeepJSON: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := api.last.Load().(map[string][]string)["text"][0]; got != "The end. Really done." {
		t.Errorf("text sent %q", got)
	}
	if out.SRT != filepath.Join(dir, "transcripts", "line_aligned.srt") || out.Words != 4 || out.Cues != 2 || out.Seconds != 2 || out.Loss != 0.23 {
		t.Errorf("out %+v", out)
	}
	if srt := trRead(t, out.SRT); srt != "1\n00:00:00,100 --> 00:00:00,800\nThe end.\n\n2\n00:00:01,000 --> 00:00:02,000\nReally done.\n\n" {
		t.Errorf("srt %q", srt)
	}
	var words []eleven.AlignWord
	if err := json.Unmarshal([]byte(trRead(t, out.JSON)), &words); err != nil || len(words) != 4 {
		t.Errorf("json words %v %v", words, err)
	}
	out2, err := a.align(context.Background(), alignIn{File: audio, Text: "The end. Really done."})
	if err != nil || !out2.Cached || api.calls.Load() != 1 {
		t.Errorf("second align cached=%v calls=%d", out2.Cached, api.calls.Load())
	}
	if _, err := a.align(context.Background(), alignIn{File: audio}); err == nil {
		t.Error("no text accepted")
	}
	if _, err := a.align(context.Background(), alignIn{File: audio, Text: "x", TextFile: tf}); err == nil {
		t.Error("both text and text_file accepted")
	}
}

func TestTranscribeToolsRegistered(t *testing.T) {
	api := newTrFakeAPI(t, trDiarizedResp)
	a, _ := trTestApp(t, api.srv.URL)
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	a.addTranscribeTools(s)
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
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "transcribe", Arguments: map[string]any{"file": trWriteFile(t, t.TempDir(), "a.mp3", []byte("ID3")), "diarize": true}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, `"speakers":2`) || strings.Contains(text, "Hello there. How are you? I am fine (laughs).\n") || len(text) > 1000 {
		t.Errorf("result %s", text)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 2 {
		t.Errorf("tools %v %v", tools, err)
	}
}
