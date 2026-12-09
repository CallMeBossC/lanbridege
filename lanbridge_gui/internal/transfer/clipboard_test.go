package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lanbridge/internal/config"
)

func TestClipboardStorePersistenceAndLimit(t *testing.T) {
	dir := t.TempDir()
	store, err := NewClipboardStore(dir)
	if err != nil {
		t.Fatalf("NewClipboardStore failed: %v", err)
	}

	for i := 1; i <= 105; i++ {
		if err := store.Add(ClipboardEntry{
			ID:        fmt.Sprintf("clip-%d", i),
			Direction: "send",
			Text:      fmt.Sprintf("https://example.com/%d", i),
			CreatedAt: int64(1700000000 + i),
		}); err != nil {
			t.Fatalf("Add(%d) failed: %v", i, err)
		}
	}

	list := store.List()
	if len(list) != maxClipboardEntries {
		t.Fatalf("len = %d, want %d", len(list), maxClipboardEntries)
	}
	if list[0].ID != "clip-105" {
		t.Fatalf("newest entry = %q, want clip-105", list[0].ID)
	}

	reloaded, err := NewClipboardStore(dir)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if got := reloaded.List(); len(got) != maxClipboardEntries || got[0].ID != "clip-105" {
		t.Fatalf("unexpected reloaded clipboard history: len=%d", len(got))
	}

	if err := reloaded.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if got := reloaded.List(); len(got) != 0 {
		t.Fatalf("expected empty list after Clear, got %d", len(got))
	}
}

func TestHandleClipboardGroupAndValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(t.TempDir())
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.GroupID = "group-uuid-1"
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save config failed: %v", err)
	}

	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()

	var received []ClipboardEntry
	srv := NewServer(mgr, cfgMgr, nil, nil)
	srv.SetClipboardHandler(func(e ClipboardEntry) {
		received = append(received, e)
	})

	// Empty text -> 400
	emptyBody, _ := json.Marshal(ClipboardSendRequest{SenderID: "s1", Text: "   "})
	recEmpty := httptest.NewRecorder()
	srv.handleClipboard(recEmpty, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/clipboard", bytes.NewReader(emptyBody)))
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("empty text status = %d, want 400", recEmpty.Code)
	}

	// Same group -> 200 with IsSameGroup=true, AutoCopied=true
	sameBody, _ := json.Marshal(ClipboardSendRequest{
		SenderID:   "s1",
		SenderName: "MyMac",
		GroupHash:  config.GroupHash("group-uuid-1"),
		Text:       "https://github.com/wailsapp/wails",
		AutoSync:   true,
	})
	recSame := httptest.NewRecorder()
	srv.handleClipboard(recSame, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/clipboard", bytes.NewReader(sameBody)))
	if recSame.Code != http.StatusOK {
		t.Fatalf("same group status = %d, want 200 (body=%q)", recSame.Code, recSame.Body.String())
	}
	if len(received) != 1 || !received[0].IsSameGroup || !received[0].AutoCopied || !received[0].AutoSync {
		t.Fatalf("expected IsSameGroup=true, AutoCopied=true, AutoSync=true, got %+v", received)
	}

	// Other group -> 200 with IsSameGroup=false, AutoCopied=false
	otherBody, _ := json.Marshal(ClipboardSendRequest{
		SenderID:   "s2",
		SenderName: "ColleaguePC",
		GroupHash:  config.GroupHash("other-group"),
		Text:       "hello colleague",
	})
	recOther := httptest.NewRecorder()
	srv.handleClipboard(recOther, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/clipboard", bytes.NewReader(otherBody)))
	if recOther.Code != http.StatusOK {
		t.Fatalf("other group status = %d, want 200", recOther.Code)
	}
	if len(received) != 2 || received[1].IsSameGroup || received[1].AutoCopied {
		t.Fatalf("expected IsSameGroup=false, AutoCopied=false, got %+v", received[1])
	}
}

func TestClientSendClipboardRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(t.TempDir())
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.DeviceName = "SenderNode"
	cfg.GroupID = "group-uuid-rt"
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save config failed: %v", err)
	}

	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()

	var gotEntry ClipboardEntry
	srv := NewServer(mgr, cfgMgr, nil, nil)
	srv.SetClipboardHandler(func(e ClipboardEntry) {
		gotEntry = e
	})

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/p2p/clipboard", srv.handleClipboard)
	ts := httptest.NewTLSServer(mux)
	defer ts.Close()

	targetAddr := strings.TrimPrefix(ts.URL, "https://")
	client := NewClient(mgr, cfgMgr, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sent, err := client.SendClipboard(ctx, targetAddr, "https://lanbridge.local/test", false)
	if err != nil {
		t.Fatalf("SendClipboard failed: %v", err)
	}
	if sent.Direction != string(DirectionSend) || sent.Text != "https://lanbridge.local/test" {
		t.Fatalf("unexpected sent entry: %+v", sent)
	}
	if gotEntry.Text != "https://lanbridge.local/test" || !gotEntry.IsSameGroup || !gotEntry.AutoCopied {
		t.Fatalf("unexpected received entry on server: %+v", gotEntry)
	}
}
