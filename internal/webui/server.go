// Package webui serves the local settings and transfer-log page on 127.0.0.1.
package webui

import (
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sync"

	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/state"
)

//go:embed assets/index.html
var assets embed.FS

// Server is the local web interface.
type Server struct {
	cfg  *config.Store
	st   *state.State
	http *http.Server

	mu      sync.RWMutex
	address string // LAN address the phone should reach, for display
	url     string
}

// New creates the UI server.
func New(cfg *config.Store, st *state.State) *Server {
	return &Server{cfg: cfg, st: st}
}

// SetAddress records the LAN endpoint shown on the page.
func (s *Server) SetAddress(addr string) {
	s.mu.Lock()
	s.address = addr
	s.mu.Unlock()
}

// URL is the local page address, once Start has succeeded.
func (s *Server) URL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.url
}

// Start binds the UI to loopback only. It falls back to an ephemeral port when the
// configured one is taken, so a second instance still gets a usable window.
func (s *Server) Start() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/receiving", s.handleReceiving)
	mux.HandleFunc("/api/clear", s.handleClear)
	mux.HandleFunc("/api/open-folder", s.handleOpenFolder)

	port := s.cfg.Get().UIPort
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.url = "http://" + ln.Addr().String()
	s.mu.Unlock()

	s.http = &http.Server{Handler: mux}
	go func() { _ = s.http.Serve(ln) }()
	return nil
}

// Stop shuts the UI down.
func (s *Server) Stop() {
	if s.http != nil {
		_ = s.http.Close()
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := assets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	addr := s.address
	s.mu.RUnlock()
	writeJSON(w, map[string]any{
		"config":  s.cfg.Get(),
		"state":   s.st.Snapshot(),
		"address": addr,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	current := s.cfg.Get()
	if err := json.NewDecoder(r.Body).Decode(&current); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.cfg.Set(current); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.cfg.Get())
}

func (s *Server) handleReceiving(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Receiving bool `json:"receiving"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.cfg.SetReceiving(body.Receiving); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.cfg.Get())
}

func (s *Server) handleClear(w http.ResponseWriter, _ *http.Request) {
	s.st.ClearHistory()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleOpenFolder(w http.ResponseWriter, _ *http.Request) {
	OpenPath(s.cfg.Get().Destination)
	writeJSON(w, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// OpenPath shows a folder in the system file manager.
func OpenPath(path string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("explorer", path).Start()
	case "darwin":
		_ = exec.Command("open", path).Start()
	default:
		_ = exec.Command("xdg-open", path).Start()
	}
}

// OpenBrowser opens a URL in the default browser.
func OpenBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}
