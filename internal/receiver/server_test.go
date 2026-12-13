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
	t.Setenv("APPDATA", t.TempDir()) // keep the real user config untouched
	store, err := config.Load()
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
