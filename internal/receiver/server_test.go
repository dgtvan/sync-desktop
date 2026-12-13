package receiver

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/state"
)

// newTestServer returns a receiver writing into a temporary destination.
func newTestServer(t *testing.T, tune func(*config.Config)) (*Server, string) {
	t.Helper()
	dest := t.TempDir()
	store, err := config.Load(t.TempDir()) // settings live in a scratch data folder

	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg := store.Get()
	cfg.Destination = dest
	cfg.Subfolders = config.SubfolderNone
	if tune != nil {
		tune(&cfg)
	}
	if err := store.Set(cfg); err != nil {
		t.Fatalf("config.Set: %v", err)
	}
	return New(store, state.New()), dest
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// uploadRequest mirrors the headers the app sends with a file, as captured in
// docs/protocol.md.
func uploadRequest(name, album string, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPut, "/"+name, strings.NewReader(body))
	r.Header.Set("X-Session", "TEST-SESSION")
	r.Header.Set("X-PhotoSync-Filename", b64(name))
	r.Header.Set("X-PhotoSync-Parentfolder", b64(album))
	r.Header.Set("X-PhotoSync-CreationDate", "1797136349")
	r.Header.Set("X-PhotoSync-ModificationDate", "1797136703")
	r.Header.Set("Upload-Complete", "?1")
	r.Header.Set("Content-Type", "image/jpeg")
	r.ContentLength = int64(len(body))
	return r
}

func TestAliveShape(t *testing.T) {
	s, _ := newTestServer(t, func(c *config.Config) { c.DeviceName = "Desk PC" })
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/alive", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	// The app ignores a response it cannot parse, so each field must be present.
	for _, want := range []string{`"system"`, `"devicetype"`, `"servicename"`, "Computer", "Desk PC"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s:\n%s", want, body)
		}
	}
}

func TestUploadWritesFile(t *testing.T) {
	s, dest := newTestServer(t, nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, uploadRequest("IMG_0667.JPG", "Recents", "hello-bytes"))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	got, err := os.ReadFile(filepath.Join(dest, "IMG_0667.JPG"))
	if err != nil {
		t.Fatalf("reading saved file: %v", err)
	}
	if string(got) != "hello-bytes" {
		t.Errorf("content = %q, want %q", got, "hello-bytes")
	}
	// No .part file should survive a completed upload.
	if _, err := os.Stat(filepath.Join(dest, "IMG_0667.JPG.part")); !os.IsNotExist(err) {
		t.Errorf("leftover .part file")
	}
}

func TestUploadSetsCaptureTime(t *testing.T) {
	s, dest := newTestServer(t, func(c *config.Config) { c.FileTime = config.FileTimeCreation })
	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_1.JPG", "Recents", "x"))

	info, err := os.Stat(filepath.Join(dest, "IMG_1.JPG"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if want := time.Unix(1797136349, 0); !info.ModTime().Equal(want) {
		t.Errorf("mtime = %v, want %v", info.ModTime(), want)
	}
}

func TestDuplicateSameSizeIsSkipped(t *testing.T) {
	s, dest := newTestServer(t, nil)
	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_2.JPG", "Recents", "12345"))
	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_2.JPG", "Recents", "12345"))

	entries, _ := os.ReadDir(dest)
	if len(entries) != 1 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("files = %v, want just the original", names)
	}
}

func TestDifferentFileSameNameIsKept(t *testing.T) {
	s, dest := newTestServer(t, func(c *config.Config) { c.Overwrite = false })
	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_3.JPG", "Recents", "first"))
	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_3.JPG", "Recents", "second-longer"))

	if _, err := os.Stat(filepath.Join(dest, "IMG_3 (2).JPG")); err != nil {
		t.Errorf("expected a renamed copy: %v", err)
	}
}

func TestSubfolderByDeviceAndAlbum(t *testing.T) {
	s, dest := newTestServer(t, func(c *config.Config) { c.Subfolders = config.SubfolderDeviceAlbum })

	start := httptest.NewRequest(http.MethodPut, "/startTransfer", strings.NewReader(""))
	start.Header.Set("X-Session", "TEST-SESSION")
	start.Header.Set("X-PhotoSync-Devicename", b64("iPhone Ảnh"))
	start.Header.Set("X-PhotoSync-Albumname", b64("Recents"))
	start.Header.Set("X-PhotoSync-Filecount", "1")
	s.ServeHTTP(httptest.NewRecorder(), start)

	s.ServeHTTP(httptest.NewRecorder(), uploadRequest("IMG_4.JPG", "Recents", "x"))

	want := filepath.Join(dest, "iPhone Ảnh", "Recents", "IMG_4.JPG")
	if _, err := os.Stat(want); err != nil {
		t.Errorf("expected %s: %v", want, err)
	}
}

func TestFilenameCannotEscapeDestination(t *testing.T) {
	s, dest := newTestServer(t, nil)
	r := uploadRequest("x.JPG", "Recents", "evil")
	r.Header.Set("X-PhotoSync-Filename", b64(`..\..\escaped.JPG`))
	s.ServeHTTP(httptest.NewRecorder(), r)

	if _, err := os.Stat(filepath.Join(dest, "escaped.JPG")); err != nil {
		t.Errorf("file should land inside the destination: %v", err)
	}
	outside := filepath.Join(filepath.Dir(filepath.Dir(dest)), "escaped.JPG")
	if _, err := os.Stat(outside); err == nil {
		t.Errorf("file escaped the destination folder")
	}
}

func TestReceivingDisabledRejects(t *testing.T) {
	s, dest := newTestServer(t, func(c *config.Config) { c.Receiving = false })
	w := httptest.NewRecorder()
	s.ServeHTTP(w, uploadRequest("IMG_5.JPG", "Recents", "x"))

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", w.Code)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Errorf("nothing should be written while paused")
	}
}

func TestDecodeHeaderHandlesPlainAndBase64(t *testing.T) {
	if got := decodeHeader(b64("Recents")); got != "Recents" {
		t.Errorf("base64 decode = %q", got)
	}
	// A value that is not base64 must survive untouched.
	if got := decodeHeader("IMG_0667.MOV"); got != "IMG_0667.MOV" {
		t.Errorf("plain passthrough = %q", got)
	}
}

// TestChunkedUploadIsOneFile covers an upload the app splits over several requests
// (Upload-Complete: ?0 until the last one): the pieces must land in one file, and the
// UI must show one transfer rather than one per chunk.
func TestChunkedUploadIsOneFile(t *testing.T) {
	s, dest := newTestServer(t, nil)

	chunk := func(body string, last bool) {
		r := uploadRequest("BIG.MOV", "Recents", body)
		if last {
			r.Header.Set("Upload-Complete", "?1")
		} else {
			r.Header.Set("Upload-Complete", "?0")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("chunk status = %d, want 200", w.Code)
		}
	}

	chunk("aaaa", false)
	// Mid-upload the UI must show exactly one file, with the bytes so far.
	snap := s.st.Snapshot()
	if len(snap.Active) != 1 {
		t.Fatalf("active files = %d, want 1", len(snap.Active))
	}
	if snap.Active[0].Received != 4 {
		t.Errorf("received = %d, want 4", snap.Active[0].Received)
	}

	chunk("bbbb", false)
	if snap := s.st.Snapshot(); len(snap.Active) != 1 || snap.Active[0].Received != 8 {
		t.Errorf("after second chunk: active=%d received=%d, want 1 and 8",
			len(snap.Active), snap.Active[0].Received)
	}

	chunk("cccc", true)

	got, err := os.ReadFile(filepath.Join(dest, "BIG.MOV"))
	if err != nil {
		t.Fatalf("reading saved file: %v", err)
	}
	if string(got) != "aaaabbbbcccc" {
		t.Errorf("content = %q, want the chunks joined in order", got)
	}
	if snap := s.st.Snapshot(); len(snap.Active) != 0 {
		t.Errorf("active files after completion = %d, want 0", len(snap.Active))
	}
	if _, err := os.Stat(filepath.Join(dest, "BIG.MOV.part")); !os.IsNotExist(err) {
		t.Errorf("leftover .part file")
	}
}

// TestIncompleteUploadIsDiscardedAtStop covers the app ending a transfer while a
// chunked file is still open: no half file may be left behind as if it were complete.
func TestIncompleteUploadIsDiscardedAtStop(t *testing.T) {
	s, dest := newTestServer(t, nil)

	r := uploadRequest("HALF.MOV", "Recents", "aaaa")
	r.Header.Set("Upload-Complete", "?0")
	s.ServeHTTP(httptest.NewRecorder(), r)

	stop := httptest.NewRequest(http.MethodPut, "/stopTransfer", strings.NewReader("action"))
	stop.Header.Set("X-Session", "TEST-SESSION")
	s.ServeHTTP(httptest.NewRecorder(), stop)

	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Errorf("an incomplete upload should leave nothing behind, found %d entries", len(entries))
	}
	if snap := s.st.Snapshot(); len(snap.Active) != 0 {
		t.Errorf("active files = %d, want 0", len(snap.Active))
	}
}
