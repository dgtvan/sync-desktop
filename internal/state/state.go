// Package state tracks live transfer progress and recent history for the UI.
package state

import (
	"sync"
	"time"
)

// Status describes where a single file got to.
type Status string

const (
	StatusReceiving Status = "receiving"
	StatusDone      Status = "done"
	StatusSkipped   Status = "skipped"
	StatusError     Status = "error"
)

// File is one incoming file.
type File struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Album      string    `json:"album"`
	Device     string    `json:"device"`
	Size       int64     `json:"size"`
	Received   int64     `json:"received"`
	Status     Status    `json:"status"`
	Error      string    `json:"error,omitempty"`
	Path       string    `json:"path,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
}

// Session is one transfer as the phone sees it: a batch of files.
type Session struct {
	ID        string    `json:"id"`
	Device    string    `json:"device"`
	Model     string    `json:"model"`
	Album     string    `json:"album"`
	FileCount int       `json:"fileCount"`
	StartedAt time.Time `json:"startedAt"`
	Active    bool      `json:"active"`
}

// Totals is the lifetime tally shown in the UI header.
type Totals struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Snapshot is what the UI polls for.
type Snapshot struct {
	Session *Session `json:"session,omitempty"`
	Active  []File   `json:"active"`
	History []File   `json:"history"`
	Totals  Totals   `json:"totals"`
	Version int64    `json:"version"`
}

const historyLimit = 300

// State is the shared, concurrency-safe view of what the receiver is doing.
type State struct {
	mu      sync.RWMutex
	session *Session
	active  map[int64]*File
	history []File
	totals  Totals
	nextID  int64
	version int64
}

// New returns an empty State.
func New() *State {
	return &State{active: make(map[int64]*File)}
}

// StartSession records the beginning of a transfer batch.
func (s *State) StartSession(id, device, model, album string, fileCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = &Session{
		ID: id, Device: device, Model: model, Album: album,
		FileCount: fileCount, StartedAt: time.Now(), Active: true,
	}
	s.version++
}

// EndSession marks the batch finished. Files already in flight are left alone.
func (s *State) EndSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != nil && (id == "" || s.session.ID == id) {
		s.session.Active = false
	}
	s.version++
}

// BeginFile registers a file that has started arriving.
func (s *State) BeginFile(name, album, device string, size int64) *File {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	f := &File{
		ID: s.nextID, Name: name, Album: album, Device: device,
		Size: size, Status: StatusReceiving, StartedAt: time.Now(),
	}
	s.active[f.ID] = f
	s.version++
	return f
}

// Progress updates the byte count for a file in flight.
func (s *State) Progress(id, received int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.active[id]; ok {
		f.Received = received
		s.version++
	}
}

// FinishFile moves a file out of the active set and into history.
func (s *State) FinishFile(id int64, status Status, path string, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.active[id]
	if !ok {
		return
	}
	delete(s.active, id)
	f.Status = status
	f.Path = path
	f.Error = errMsg
	f.FinishedAt = time.Now()
	if status == StatusDone {
		s.totals.Files++
		s.totals.Bytes += f.Received
	}
	s.history = append([]File{*f}, s.history...)
	if len(s.history) > historyLimit {
		s.history = s.history[:historyLimit]
	}
	s.version++
}

// Snapshot returns a copy of the current state for the UI.
func (s *State) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := Snapshot{Totals: s.totals, Version: s.version, Active: []File{}}
	if s.session != nil {
		c := *s.session
		snap.Session = &c
	}
	for _, f := range s.active {
		snap.Active = append(snap.Active, *f)
	}
	snap.History = append(snap.History, s.history...)
	return snap
}

// ClearHistory empties the recent-transfer list, leaving lifetime totals intact.
func (s *State) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = nil
	s.version++
}
