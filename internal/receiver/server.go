// Package receiver implements the PhotoSync device protocol well enough to accept
// transfers from the mobile app. See docs/protocol.md for the observed wire format.
package receiver

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/state"
)

// Server answers the protocol endpoints on the advertised port.
type Server struct {
	cfg   *config.Store
	st    *state.State
	http  *http.Server
	partsMu sync.Mutex
	parts   map[string]*os.File // in-flight resumable uploads, keyed by session+filename
}

// New builds a receiver bound to nothing yet; call Start.
func New(cfg *config.Store, st *state.State) *Server {
	return &Server{cfg: cfg, st: st, parts: make(map[string]*os.File)}
}

// Start begins listening on the configured port.
func (s *Server) Start() error {
	port := s.cfg.Get().Port
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return fmt.Errorf("listen on %d: %w", port, err)
	}
	s.http = &http.Server{
		Handler: s,
		// Transfers of large videos can be slow; do not cut them short.
		ReadTimeout:  0,
		WriteTimeout: 0,
		IdleTimeout:  2 * time.Minute,
	}
	go func() { _ = s.http.Serve(ln) }()
	return nil
}

// Stop shuts the listener down.
func (s *Server) Stop() {
	if s.http != nil {
		_ = s.http.Close()
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	switch {
	case path == "alive":
		s.handleAlive(w)
	case path == "startTransfer":
		s.handleStart(w, r)
	case path == "stopTransfer":
		s.handleStop(w, r)
	case r.Method == http.MethodPut && path != "":
		s.handleUpload(w, r, path)
	default:
		http.NotFound(w, r)
	}
}

// ok sends the minimal response the app accepts at every step.
func ok(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// handleAlive answers the identity probe. The app ignores a response it cannot parse
// and will keep searching, so the shape here matters.
func (s *Server) handleAlive(w http.ResponseWriter) {
	cfg := s.cfg.Get()
	body, _ := json.MarshalIndent(map[string]string{
		"system":      "Windows",
		"devicetype":  "Computer",
		"servicename": cfg.DeviceName,
	}, "", "  ")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	defer func() { _, _ = io.Copy(io.Discard, r.Body) }()
	if !s.cfg.Get().Receiving {
		http.Error(w, "receiving disabled", http.StatusServiceUnavailable)
		return
	}
	count, _ := strconv.Atoi(r.Header.Get("X-PhotoSync-Filecount"))
	s.st.StartSession(
		r.Header.Get("X-Session"),
		decodeHeader(r.Header.Get("X-PhotoSync-Devicename")),
		r.Header.Get("X-PhotoSync-Devicemodel"),
		decodeHeader(r.Header.Get("X-PhotoSync-Albumname")),
		count,
	)
	ok(w)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	defer func() { _, _ = io.Copy(io.Discard, r.Body) }()
	session := r.Header.Get("X-Session")
	s.st.EndSession(session)
	s.closeParts(session)
	ok(w)
}

// handleUpload stores one file. The body is the raw file, not multipart form data.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request, pathName string) {
	cfg := s.cfg.Get()
	if !cfg.Receiving {
		http.Error(w, "receiving disabled", http.StatusServiceUnavailable)
		return
	}

	// X-PhotoSync-Filename is authoritative; the URL path is a fallback.
	name := decodeHeader(r.Header.Get("X-PhotoSync-Filename"))
	if name == "" {
		name = pathName
	}
	name = safeName(name)
	if name == "" {
		http.Error(w, "bad filename", http.StatusBadRequest)
		return
	}

	album := decodeHeader(r.Header.Get("X-PhotoSync-Parentfolder"))
	device := decodeHeader(r.Header.Get("X-PhotoSync-Devicename"))
	if device == "" {
		if snap := s.st.Snapshot(); snap.Session != nil {
			device = snap.Session.Device
			if album == "" {
				album = snap.Session.Album
			}
		}
	}

	dir := filepath.Join(cfg.Destination, subfolder(cfg.Subfolders, device, album))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.fail(w, name, album, device, r.ContentLength, fmt.Errorf("create folder: %w", err))
		return
	}

	entry := s.st.BeginFile(name, album, device, r.ContentLength)

	// An upload the app marks incomplete continues in a later request.
	partial := r.Header.Get("Upload-Complete") == "?0"
	key := r.Header.Get("X-Session") + "|" + name

	target, existed, err := s.resolveTarget(dir, name, r.ContentLength, cfg)
	if err != nil {
		s.st.FinishFile(entry.ID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if existed {
		s.st.FinishFile(entry.ID, state.StatusSkipped, target, "")
		_, _ = io.Copy(io.Discard, r.Body)
		ok(w)
		return
	}

	part, err := s.partFile(key, target, partial)
	if err != nil {
		s.st.FinishFile(entry.ID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	written, copyErr := io.Copy(io.MultiWriter(part, &progress{st: s.st, id: entry.ID}), r.Body)
	if copyErr != nil {
		_ = part.Close()
		s.dropPart(key)
		_ = os.Remove(part.Name())
		s.st.FinishFile(entry.ID, state.StatusError, "", copyErr.Error())
		http.Error(w, copyErr.Error(), http.StatusInternalServerError)
		return
	}

	if partial {
		// Leave the part file open; the next request appends to it.
		s.st.Progress(entry.ID, written)
		ok(w)
		return
	}

	_ = part.Close()
	s.dropPart(key)
	if err := os.Rename(part.Name(), target); err != nil {
		s.st.FinishFile(entry.ID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	applyFileTime(target, r.Header, cfg.FileTime)

	s.st.Progress(entry.ID, written)
	s.st.FinishFile(entry.ID, state.StatusDone, target, "")
	ok(w)
}

func (s *Server) fail(w http.ResponseWriter, name, album, device string, size int64, err error) {
	e := s.st.BeginFile(name, album, device, size)
	s.st.FinishFile(e.ID, state.StatusError, "", err.Error())
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// resolveTarget picks the path to write, applying the duplicate policy.
// It reports existed=true when an identical file is already there and should be skipped.
func (s *Server) resolveTarget(dir, name string, size int64, cfg config.Config) (string, bool, error) {
	target := filepath.Join(dir, name)
	info, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		return target, false, nil
	}
	if err != nil {
		return "", false, err
	}
	// Same name and size is treated as already transferred, matching the app's
	// own "allow overwrite off" behaviour.
	if size > 0 && info.Size() == size {
		return target, true, nil
	}
	if cfg.Overwrite {
		return target, false, nil
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; i < 10000; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, false, nil
		}
	}
	return "", false, errors.New("too many duplicates")
}

func (s *Server) partFile(key, target string, partial bool) (*os.File, error) {
	s.partsMu.Lock()
	defer s.partsMu.Unlock()
	if f, ok := s.parts[key]; ok {
		return f, nil
	}
	f, err := os.Create(target + ".part")
	if err != nil {
		return nil, err
	}
	if partial {
		s.parts[key] = f
	}
	return f, nil
}

func (s *Server) dropPart(key string) {
	s.partsMu.Lock()
	delete(s.parts, key)
	s.partsMu.Unlock()
}

// closeParts discards any unfinished uploads left over from a session.
func (s *Server) closeParts(session string) {
	s.partsMu.Lock()
	defer s.partsMu.Unlock()
	for key, f := range s.parts {
		if session != "" && !strings.HasPrefix(key, session+"|") {
			continue
		}
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		delete(s.parts, key)
	}
}

// progress reports bytes to the UI as they arrive.
type progress struct {
	st    *state.State
	id    int64
	total int64
	last  time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	p.total += int64(len(b))
	// Updating on every chunk would churn the UI; a few times a second is plenty.
	if time.Since(p.last) > 150*time.Millisecond {
		p.last = time.Now()
		p.st.Progress(p.id, p.total)
	}
	return len(b), nil
}

// decodeHeader unwraps the base64 UTF-8 the app uses for non-ASCII header values.
func decodeHeader(v string) string {
	if v == "" {
		return ""
	}
	if raw, err := base64.StdEncoding.DecodeString(v); err == nil {
		return strings.TrimSpace(string(raw))
	}
	return strings.TrimSpace(v)
}

// safeName strips anything that could escape the destination folder.
func safeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "." || name == ".." || name == "/" {
		return ""
	}
	// Characters Windows refuses in a filename.
	name = strings.Map(func(r rune) rune {
		switch r {
		case ':', '*', '?', '"', '<', '>', '|', 0:
			return '_'
		}
		return r
	}, name)
	return strings.TrimSpace(name)
}

// subfolder builds the per-transfer folder under the destination.
func subfolder(mode config.SubfolderMode, device, album string) string {
	clean := func(s string) string {
		s = safeName(s)
		if s == "" {
			s = "Unknown"
		}
		return s
	}
	switch mode {
	case config.SubfolderAlbum:
		return clean(album)
	case config.SubfolderDevice:
		return clean(device)
	case config.SubfolderDeviceAlbum:
		return filepath.Join(clean(device), clean(album))
	case config.SubfolderDate:
		return time.Now().Format("2006-01-02")
	default:
		return ""
	}
}

// applyFileTime stamps the saved file with the date the phone reported.
func applyFileTime(path string, h http.Header, mode config.FileTimeMode) {
	var raw string
	switch mode {
	case config.FileTimeCreation:
		raw = h.Get("X-PhotoSync-CreationDate")
	case config.FileTimeModification:
		raw = h.Get("X-PhotoSync-ModificationDate")
	default:
		return
	}
	secs, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || secs <= 0 {
		return
	}
	ts := time.Unix(secs, 0)
	_ = os.Chtimes(path, ts, ts)
}
