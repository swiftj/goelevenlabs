package eleven

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaxUploadBytes caps any single local file sent to the API. ElevenLabs' own limits are
// lower for most endpoints; this only stops an accidental multi-gigabyte upload.
const MaxUploadBytes = 1 << 30

// FilePart is one file field of a multipart request.
type FilePart struct {
	Field string // form field name, e.g. "audio" or "file"
	Path  string // local file to send
}

// mimeByExt covers the media types the audio/video endpoints accept.
var mimeByExt = map[string]string{
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".aac": "audio/aac",
	".flac": "audio/flac", ".ogg": "audio/ogg", ".opus": "audio/opus", ".aiff": "audio/aiff", ".aif": "audio/aiff",
	".webm": "video/webm", ".mp4": "video/mp4", ".mov": "video/quicktime", ".mkv": "video/x-matroska",
	".txt": "text/plain", ".md": "text/markdown", ".html": "text/html", ".htm": "text/html",
	".pdf": "application/pdf", ".epub": "application/epub+zip",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

// CheckUpload validates a local file for upload and returns its absolute path and size.
// It rejects directories, missing files, empty files, files over limit (0 = MaxUploadBytes)
// and, when allowed is non-empty, extensions not in allowed (e.g. ".mp3", ".wav").
func CheckUpload(p string, limit int64, allowed ...string) (string, int64, error) {
	if strings.TrimSpace(p) == "" {
		return "", 0, errors.New("no file given")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", 0, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", 0, fmt.Errorf("cannot read %s: %w", p, err)
	}
	if fi.IsDir() {
		return "", 0, fmt.Errorf("%s is a directory, not a file", p)
	}
	if fi.Size() == 0 {
		return "", 0, fmt.Errorf("%s is empty", p)
	}
	if limit <= 0 || limit > MaxUploadBytes {
		limit = MaxUploadBytes
	}
	if fi.Size() > limit {
		return "", 0, fmt.Errorf("%s is %.1f MB; the limit for this tool is %.0f MB", p, float64(fi.Size())/1e6, float64(limit)/1e6)
	}
	if len(allowed) > 0 {
		ext := strings.ToLower(filepath.Ext(abs))
		ok := false
		for _, a := range allowed {
			if ext == strings.ToLower(a) {
				ok = true
				break
			}
		}
		if !ok {
			return "", 0, fmt.Errorf("%s: unsupported file type %q (use %s)", p, ext, strings.Join(allowed, ", "))
		}
	}
	return abs, fi.Size(), nil
}

// DoMultipart sends a multipart/form-data request with text fields and local files.
// When cacheable is true, an identical earlier request (same path, query, fields and file
// contents) is answered from the on-disk cache at no credit cost, like Do.
func (c *Client) DoMultipart(ctx context.Context, path string, query url.Values, fields map[string]string, files []FilePart, cacheable bool) (*Response, error) {
	if c.key == "" {
		return nil, errNoKey
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	// Deterministic boundary and field order so identical requests hash identically.
	_ = mw.SetBoundary("goelevenlabs-boundary-7f3a9c")
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := mw.WriteField(k, fields[k]); err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		abs, _, err := CheckUpload(f.Path, 0)
		if err != nil {
			return nil, err
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, filepath.Base(abs)))
		ct := mimeByExt[strings.ToLower(filepath.Ext(abs))]
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.Set("Content-Type", ct)
		w, err := mw.CreatePart(h)
		if err != nil {
			return nil, err
		}
		fh, err := os.Open(abs)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(w, fh)
		fh.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return c.send(ctx, http.MethodPost, path, query, buf.Bytes(), mw.FormDataContentType(), cacheable, true)
}

// UploadDigest is a short content hash for naming outputs derived from a local file.
func UploadDigest(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:4])
}
