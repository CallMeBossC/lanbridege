package transfer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"lanbridge/internal/config"
)

func TestHistoryStorePersistenceAndLimit(t *testing.T) {
	dir := t.TempDir()
	store, err := NewHistoryStore(dir)
	if err != nil {
		t.Fatalf("NewHistoryStore failed: %v", err)
	}

	for i := 1; i <= 205; i++ {
		err := store.Add(TransferLogEntry{
			ID:           fmt.Sprintf("id-%d", i),
			Direction:    "send",
			SenderName:   "Mac",
			ReceiverName: "Linux",
			FileCount:    1,
			TotalBytes:   1024,
			Status:       "completed",
			StartedAt:    int64(1700000000 + i),
			FinishedAt:   int64(1700000005 + i),
		})
		if err != nil {
			t.Fatalf("Add(%d) failed: %v", i, err)
		}
	}

	list := store.List()
	if len(list) != maxHistoryEntries {
		t.Fatalf("len = %d, want %d", len(list), maxHistoryEntries)
	}
	if list[0].ID != "id-205" {
		t.Fatalf("newest entry = %q, want id-205", list[0].ID)
	}

	// Reload from disk
	reloaded, err := NewHistoryStore(dir)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if got := reloaded.List(); len(got) != maxHistoryEntries || got[0].ID != "id-205" {
		t.Fatalf("unexpected reloaded history: len=%d first=%v", len(got), got[0].ID)
	}

	if err := reloaded.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if got := reloaded.List(); len(got) != 0 {
		t.Fatalf("expected empty list after Clear, got %d", len(got))
	}
}

func TestManagerRecordsTerminalHistoryOnce(t *testing.T) {
	dir := t.TempDir()
	store, err := NewHistoryStore(dir)
	if err != nil {
		t.Fatalf("NewHistoryStore failed: %v", err)
	}

	sink := &recordingEventSink{}
	mgr := NewManager(sink)
	defer mgr.Stop()
	mgr.SetHistory(store)

	now := time.Now()
	s1 := &SessionState{
		ID:           "sess-1",
		Direction:    DirectionSend,
		SenderName:   "SenderMac",
		SenderAddr:   "192.168.1.10:53317",
		ReceiverName: "ReceiverWin",
		ReceiverAddr: "192.168.1.20:53317",
		FileOrder:    []string{"f1"},
		Files: map[string]*FileState{
			"f1": {Meta: FileMeta{FileID: "f1", RelativePath: "docs/report.pdf", Size: 2048}},
		},
		TotalBytes: 2048,
		Status:     StatusAccepted,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	mgr.AddSession(s1)
	mgr.MarkStatus(s1, StatusCompleted)
	mgr.MarkStatus(s1, StatusCompleted) // duplicate call should not duplicate log

	s2 := &SessionState{
		ID:           "sess-2",
		Direction:    DirectionSend,
		PeerID:       "peer-linux-id",
		SenderName:   "SenderMac",
		SenderAddr:   "192.168.1.10:53317",
		ReceiverName: "ReceiverLinux",
		ReceiverAddr: "192.168.1.30:53317",
		SourcePaths:  []string{"/tmp/archive.zip"},
		FileOrder:    []string{"f1"},
		Files: map[string]*FileState{
			"f1": {Meta: FileMeta{FileID: "f1", RelativePath: "archive.zip", Size: 4096}},
		},
		TotalBytes: 4096,
		Status:     StatusPendingApproval,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	mgr.AddSession(s2)
	mgr.MarkFailed(s2, "连接超时")

	s2.mu.RLock()
	ev2 := s2.toProgressEventLocked()
	s2.mu.RUnlock()
	if !ev2.CanRetry {
		t.Fatalf("expected CanRetry=true on failed send session with SourcePaths")
	}

	entries := store.List()
	if len(entries) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(entries))
	}
	if entries[0].ID != "sess-2" || entries[0].Status != "failed" || entries[0].ErrorMsg != "连接超时" || entries[0].PeerID != "peer-linux-id" || len(entries[0].SourcePaths) != 1 || entries[0].SourcePaths[0] != "/tmp/archive.zip" {
		t.Fatalf("unexpected failed entry: %+v", entries[0])
	}
	if entries[1].ID != "sess-1" || entries[1].SenderName != "SenderMac" || entries[1].ReceiverName != "ReceiverWin" {
		t.Fatalf("unexpected completed entry: %+v", entries[1])
	}
	if len(entries[1].FileNames) != 1 || entries[1].FileNames[0] != "report.pdf" {
		t.Fatalf("expected basename report.pdf, got %+v", entries[1].FileNames)
	}
	if len(sink.historyUpdates) != 2 {
		t.Fatalf("expected 2 OnHistoryUpdated callbacks, got %d", len(sink.historyUpdates))
	}
}

func TestClientSendFilesMissingFileError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(t.TempDir())
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()

	client := NewClient(mgr, cfgMgr, nil, nil)
	_, err = client.SendFiles("192.168.1.50:53317", []string{"/nonexistent/path/missing-file.txt"})
	if err == nil || !strings.Contains(err.Error(), "文件无法找到") {
		t.Fatalf("expected missing file error, got %v", err)
	}
}
