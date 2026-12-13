// Package receiver implements the PhotoSync device protocol well enough to accept
// transfers from the mobile app. See docs/protocol.md for the observed wire format.
package receiver

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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
	parts   map[string]*inflight // resumable uploads in progress, keyed by session+filename
}

// inflight is an upload spanning more than one request: the app sends a chunk with
// Upload-Complete: ?0 and continues in a later request. The UI entry and the byte
// count have to survive across those requests, or each chunk looks like a new file.
type inflight struct {
	file    *os.File
	entryID int64
	target  string
	written int64
	started time.Time
}

// New builds a receiver bound to nothing yet; call Start.
func New(cfg *config.Store, st *state.State) *Server {
	return &Server{cfg: cfg, st: st, parts: make(map[string]*inflight)}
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
	log.Printf("transfer starting: %d file(s) from %q, album %q",
		count, decodeHeader(r.Header.Get("X-PhotoSync-Devicename")),
		decodeHeader(r.Header.Get("X-PhotoSync-Albumname")))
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
// A file may arrive in several requests; see inflight.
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

	// The app marks a chunk that is not the last one.
	partial := r.Header.Get("Upload-Complete") == "?0"
	key := r.Header.Get("X-Session") + "|" + name

	// Continue an upload already in progress, keeping its UI entry and byte count.
	if up := s.takeInflight(key); up != nil {
		s.continueUpload(w, r, up, name, partial, cfg)
		return
	}

	dir := filepath.Join(cfg.Destination, subfolder(cfg.Subfolders, device, album))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.fail(w, name, album, device, r.ContentLength, fmt.Errorf("create folder: %w", err))
		return
	}

	entry := s.st.BeginFile(name, album, device, r.ContentLength)
	if partial {
		log.Printf("receiving %s: first chunk of %s (more to come)", name, humanBytes(r.ContentLength))
	} else {
		log.Printf("receiving %s (%s)", name, humanBytes(r.ContentLength))
	}

	target, existed, err := s.resolveTarget(dir, name, r.ContentLength, cfg)
	if err != nil {
		s.st.FinishFile(entry.ID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if existed {
		log.Printf("  skipped %s: already in %s at the same size", name, dir)
		s.st.FinishFile(entry.ID, state.StatusSkipped, target, "")
		_, _ = io.Copy(io.Discard, r.Body)
		ok(w)
		return
	}

	part, err := os.Create(target + ".part")
	if err != nil {
		s.st.FinishFile(entry.ID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	up := &inflight{file: part, entryID: entry.ID, target: target, started: time.Now()}
	s.continueUpload(w, r, up, name, partial, cfg)
}

// continueUpload streams one request's body into the file and, when the app says the
// upload is complete, finalises it.
func (s *Server) continueUpload(w http.ResponseWriter, r *http.Request, up *inflight,
	name string, partial bool, cfg config.Config) {

	tracker := &progress{st: s.st, id: up.entryID, total: up.written}
	written, copyErr := io.Copy(io.MultiWriter(up.file, tracker), r.Body)
	up.written += written

	if copyErr != nil {
		partName := up.file.Name()
		_ = up.file.Close()
		_ = os.Remove(partName)
		log.Printf("  %s failed after %s: %v", name, humanBytes(up.written), copyErr)
		s.st.FinishFile(up.entryID, state.StatusError, "", copyErr.Error())
		http.Error(w, copyErr.Error(), http.StatusInternalServerError)
		return
	}

	// Report the true total, not just this request's share.
	s.st.Progress(up.entryID, up.written)

	if partial {
		// Keep the file open; the next request continues it.
		s.keepInflight(r.Header.Get("X-Session")+"|"+name, up)
		log.Printf("  %s: %s so far, waiting for the next chunk", name, humanBytes(up.written))
		ok(w)
		return
	}

	partName := up.file.Name()
	if err := up.file.Close(); err != nil {
		s.st.FinishFile(up.entryID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(partName, up.target); err != nil {
		s.st.FinishFile(up.entryID, state.StatusError, "", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	applyFileTime(up.target, r.Header, cfg.FileTime)

	elapsed := time.Since(up.started)
	log.Printf("  saved %s (%s in %s, %s/s) -> %s", name, humanBytes(up.written),
		elapsed.Round(time.Millisecond), humanBytes(throughput(up.written, elapsed)), up.target)
	s.st.FinishFile(up.entryID, state.StatusDone, up.target, "")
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

// takeInflight removes and returns an upload in progress, if there is one.
func (s *Server) takeInflight(key string) *inflight {
	s.partsMu.Lock()
	defer s.partsMu.Unlock()
	up, ok := s.parts[key]
	if ok {
		delete(s.parts, key)
	}
	return up
}

// keepInflight stores an upload that is waiting for its next chunk.
func (s *Server) keepInflight(key string, up *inflight) {
	s.partsMu.Lock()
	s.parts[key] = up
	s.partsMu.Unlock()
}

// closeParts discards any unfinished uploads left over from a session.
func (s *Server) closeParts(session string) {
	s.partsMu.Lock()
	defer s.partsMu.Unlock()
	for key, up := range s.parts {
		if session != "" && !strings.HasPrefix(key, session+"|") {
			continue
		}
		name := up.file.Name()
		_ = up.file.Close()
		_ = os.Remove(name)
		s.st.FinishFile(up.entryID, state.StatusError, "", "transfer ended before the file was complete")
		log.Printf("  discarded incomplete %s", filepath.Base(up.target))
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

// humanBytes formats a byte count for the log.
func humanBytes(n int64) string {
	switch {
	case n < 0:
		return "unknown size"
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

// throughput reports bytes per second, guarding against a zero-length measurement.
func throughput(written int64, elapsed time.Duration) int64 {
	if elapsed <= 0 {
		return 0
	}
	return int64(float64(written) / elapsed.Seconds())
}
