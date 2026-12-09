package transfer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const (
	historyFileName    = "transfer_history.json"
	maxHistoryEntries  = 200
)

// TransferLogEntry represents a persisted completed/failed/cancelled/rejected transfer record.
type TransferLogEntry struct {
	ID           string   `json:"id"`
	Direction    string   `json:"direction"`
	PeerID       string   `json:"peer_id,omitempty"`
	SenderName   string   `json:"sender_name"`
	SenderAddr   string   `json:"sender_addr"`
	ReceiverName string   `json:"receiver_name"`
	ReceiverAddr string   `json:"receiver_addr"`
	FileNames    []string `json:"file_names"`
	SourcePaths  []string `json:"source_paths,omitempty"`
	FileCount    int      `json:"file_count"`
	TotalBytes   int64    `json:"total_bytes"`
	Status       string   `json:"status"`
	ErrorMsg     string   `json:"error_msg,omitempty"`
	SavePath     string   `json:"save_path,omitempty"`
	StartedAt    int64    `json:"started_at"`
	FinishedAt   int64    `json:"finished_at"`
}

// HistoryStore persists TransferLogEntry items newest-first in transfer_history.json.
type HistoryStore struct {
	mu      sync.RWMutex
	path    string
	entries []TransferLogEntry
}

// NewHistoryStore initializes a HistoryStore in dir, loading existing records if present.
func NewHistoryStore(dir string) (*HistoryStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &HistoryStore{
		path:    filepath.Join(dir, historyFileName),
		entries: []TransferLogEntry{},
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var loaded []TransferLogEntry
		if jerr := json.Unmarshal(data, &loaded); jerr == nil && loaded != nil {
			if len(loaded) > maxHistoryEntries {
				loaded = loaded[:maxHistoryEntries]
			}
			s.entries = loaded
		}
	}
	return s, nil
}

// Add prepends (or updates by ID) a TransferLogEntry and persists the store.
func (s *HistoryStore) Add(entry TransferLogEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	filtered := make([]TransferLogEntry, 0, len(s.entries)+1)
	filtered = append(filtered, entry)
	for _, e := range s.entries {
		if e.ID == entry.ID {
			continue
		}
		filtered = append(filtered, e)
		if len(filtered) >= maxHistoryEntries {
			break
		}
	}
	s.entries = filtered
	return s.saveLocked()
}

// List returns a copy of all stored transfer log entries (newest first).
func (s *HistoryStore) List() []TransferLogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]TransferLogEntry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Clear removes all stored transfer log entries and persists an empty list.
func (s *HistoryStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries = []TransferLogEntry{}
	return s.saveLocked()
}

func (s *HistoryStore) saveLocked() error {
	data, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}
