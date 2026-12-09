package transfer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const (
	clipboardFileName   = "clipboard_history.json"
	maxClipboardEntries = 100
)

// ClipboardStore persists ClipboardEntry items newest-first in clipboard_history.json.
type ClipboardStore struct {
	mu      sync.RWMutex
	path    string
	entries []ClipboardEntry
}

// NewClipboardStore initializes a ClipboardStore in dir, loading existing records if present.
func NewClipboardStore(dir string) (*ClipboardStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &ClipboardStore{
		path:    filepath.Join(dir, clipboardFileName),
		entries: []ClipboardEntry{},
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var loaded []ClipboardEntry
		if jerr := json.Unmarshal(data, &loaded); jerr == nil && loaded != nil {
			if len(loaded) > maxClipboardEntries {
				loaded = loaded[:maxClipboardEntries]
			}
			s.entries = loaded
		}
	}
	return s, nil
}

// Add prepends a ClipboardEntry and persists the store.
func (s *ClipboardStore) Add(entry ClipboardEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := make([]ClipboardEntry, 0, len(s.entries)+1)
	next = append(next, entry)
	for _, e := range s.entries {
		if e.ID == entry.ID {
			continue
		}
		next = append(next, e)
		if len(next) >= maxClipboardEntries {
			break
		}
	}
	s.entries = next
	return s.saveLocked()
}

// List returns a copy of all stored clipboard entries (newest first).
func (s *ClipboardStore) List() []ClipboardEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]ClipboardEntry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Clear removes all stored clipboard entries and persists an empty list.
func (s *ClipboardStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries = []ClipboardEntry{}
	return s.saveLocked()
}

func (s *ClipboardStore) saveLocked() error {
	data, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}
