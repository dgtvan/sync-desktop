// Package config holds the receiver's user-editable settings and persists them to disk.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// SubfolderMode decides how incoming files are grouped under the destination folder.
type SubfolderMode string

const (
	SubfolderNone        SubfolderMode = "none"
	SubfolderAlbum       SubfolderMode = "album"
	SubfolderDevice      SubfolderMode = "device"
	SubfolderDeviceAlbum SubfolderMode = "device-album"
	SubfolderDate        SubfolderMode = "date"
)

// FileTimeMode decides which timestamp from the phone is written to the saved file.
type FileTimeMode string

const (
	FileTimeCreation     FileTimeMode = "creation"
	FileTimeModification FileTimeMode = "modification"
	FileTimeNone         FileTimeMode = "none"
)

// Config is the full set of settings. It is serialised as JSON.
type Config struct {
	DeviceName  string        `json:"deviceName"`
	Port        int           `json:"port"`
	UIPort      int           `json:"uiPort"`
	Destination string        `json:"destination"`
	Subfolders  SubfolderMode `json:"subfolders"`
	Overwrite   bool          `json:"overwrite"`
	FileTime    FileTimeMode  `json:"fileTime"`
	Receiving   bool          `json:"receiving"`
}

// Store guards a Config and writes it back to disk on every change.
type Store struct {
	mu   sync.RWMutex
	cfg  Config
	path string
}

// Dir is the per-user directory holding the config file.
func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base, _ = os.UserHomeDir()
	}
	return filepath.Join(base, "PhotoSyncButFree")
}

func defaults() Config {
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = "PhotoSyncButFree"
	}
	home, _ := os.UserHomeDir()
	return Config{
		DeviceName:  name,
		Port:        35722,
		UIPort:      35799,
		Destination: filepath.Join(home, "Pictures", "PhotoSyncButFree"),
		Subfolders:  SubfolderDeviceAlbum,
		Overwrite:   false,
		FileTime:    FileTimeCreation,
		Receiving:   true,
	}
}

// Load reads the config file, falling back to defaults for anything missing.
func Load() (*Store, error) {
	path := filepath.Join(Dir(), "config.json")
	s := &Store{cfg: defaults(), path: path}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, s.save()
		}
		return s, err
	}
	// Unmarshalling onto the defaults keeps unknown/missing fields sane.
	if err := json.Unmarshal(data, &s.cfg); err != nil {
		return s, err
	}
	s.normalise()
	return s, nil
}

func (s *Store) normalise() {
	if s.cfg.Port <= 0 || s.cfg.Port > 65535 {
		s.cfg.Port = 35722
	}
	if s.cfg.UIPort <= 0 || s.cfg.UIPort > 65535 {
		s.cfg.UIPort = 35799
	}
	if s.cfg.DeviceName == "" {
		s.cfg.DeviceName = defaults().DeviceName
	}
	if s.cfg.Destination == "" {
		s.cfg.Destination = defaults().Destination
	}
	switch s.cfg.Subfolders {
	case SubfolderNone, SubfolderAlbum, SubfolderDevice, SubfolderDeviceAlbum, SubfolderDate:
	default:
		s.cfg.Subfolders = SubfolderDeviceAlbum
	}
	switch s.cfg.FileTime {
	case FileTimeCreation, FileTimeModification, FileTimeNone:
	default:
		s.cfg.FileTime = FileTimeCreation
	}
}

// Get returns a copy of the current settings.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Set replaces the settings and persists them.
func (s *Store) Set(c Config) error {
	s.mu.Lock()
	s.cfg = c
	s.normalise()
	s.mu.Unlock()
	return s.save()
}

// SetReceiving toggles whether transfers are accepted.
func (s *Store) SetReceiving(on bool) error {
	s.mu.Lock()
	s.cfg.Receiving = on
	s.mu.Unlock()
	return s.save()
}

// Path is the location of the config file, for display in the UI.
func (s *Store) Path() string { return s.path }

func (s *Store) save() error {
	s.mu.RLock()
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o644)
}
