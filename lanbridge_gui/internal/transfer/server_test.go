package transfer

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"lanbridge/internal/config"
	lcrypto "lanbridge/internal/crypto"
	"lanbridge/internal/discovery"
)

type recordingEventSink struct {
	incoming       []IncomingTransferEvent
	historyUpdates [][]TransferLogEntry
}

func (s *recordingEventSink) OnIncoming(ev IncomingTransferEvent) {
	s.incoming = append(s.incoming, ev)
}
func (s *recordingEventSink) OnProgress(ProgressEvent) {}
func (s *recordingEventSink) OnError(ErrorEvent)       {}
func (s *recordingEventSink) OnHistoryUpdated(entries []TransferLogEntry) {
	s.historyUpdates = append(s.historyUpdates, entries)
}

type stubInviteValidator struct {
	validCode string
	groupID   string
}

func (v stubInviteValidator) ValidateJoinCode(code string) (string, bool) {
	if config.NormalizeJoinCode(code) == config.NormalizeJoinCode(v.validCode) && v.validCode != "" {
		return v.groupID, true
	}
	return "", false
}

func TestHandlePrepareGroupTagging(t *testing.T) {
	tests := []struct {
		name          string
		serverGroupID string
		clientGroupID string
		wantSameGroup bool
	}{
		{name: "both open mode", serverGroupID: "", clientGroupID: "", wantSameGroup: false},
		{name: "matching group", serverGroupID: "group-uuid-1", clientGroupID: "group-uuid-1", wantSameGroup: true},
		{name: "server set client empty", serverGroupID: "group-uuid-1", clientGroupID: "", wantSameGroup: false},
		{name: "server set client wrong", serverGroupID: "group-uuid-1", clientGroupID: "group-uuid-2", wantSameGroup: false},
		{name: "server empty client set", serverGroupID: "", clientGroupID: "group-uuid-1", wantSameGroup: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			cfgDir := t.TempDir()
			cfgMgr, err := config.NewManagerInDir(cfgDir)
			if err != nil {
				t.Fatalf("NewManagerInDir failed: %v", err)
			}
			cfg := cfgMgr.Get()
			cfg.SaveDir = t.TempDir()
			cfg.GroupID = tc.serverGroupID
			if err := cfgMgr.Save(cfg); err != nil {
				t.Fatalf("Save config failed: %v", err)
			}

			sink := &recordingEventSink{}
			mgr := NewManager(sink)
			defer mgr.Stop()
			srv := NewServer(mgr, cfgMgr, nil, nil)

			body, err := json.Marshal(PrepareRequest{
				SenderID:   "sender-1",
				SenderName: "Sender",
				GroupHash:  config.GroupHash(tc.clientGroupID),
				Files: []FileMeta{
					{FileID: "f1", RelativePath: "hello.txt", Size: 12, SHA256: "abc"},
				},
			})
			if err != nil {
				t.Fatalf("marshal failed: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/p2p/prepare", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.handlePrepare(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, http.StatusOK, rec.Body.String())
			}
			if len(sink.incoming) != 1 {
				t.Fatalf("expected 1 incoming event, got %d", len(sink.incoming))
			}
			if sink.incoming[0].IsSameGroup != tc.wantSameGroup {
				t.Fatalf("ev.IsSameGroup = %v, want %v", sink.incoming[0].IsSameGroup, tc.wantSameGroup)
			}
			if sink.incoming[0].SenderAddr == "" || sink.incoming[0].StartedAt <= 0 {
				t.Fatalf("expected SenderAddr and StartedAt populated, got %+v", sink.incoming[0])
			}
			if sink.incoming[0].AutoAccepted {
				t.Fatalf("expected AutoAccepted=false by default")
			}
		})
	}
}

func TestHandleGroupJoin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(t.TempDir())
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()

	srv := NewServer(mgr, cfgMgr, nil, nil)
	srv.SetInviteValidator(stubInviteValidator{
		validCode: "LB-ABCD-EFGH",
		groupID:   "perm-group-uuid",
	})

	// Valid code (case-insensitive)
	rawOK, _ := json.Marshal(GroupJoinRequest{Code: "lb-abcd-efgh"})
	recOK := httptest.NewRecorder()
	srv.handleGroupJoin(recOK, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/group/join", bytes.NewReader(rawOK)))
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid join status = %d, want 200 (body=%q)", recOK.Code, recOK.Body.String())
	}
	var resp GroupJoinResponse
	if err := json.NewDecoder(recOK.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if resp.GroupID != "perm-group-uuid" {
		t.Fatalf("GroupID = %q, want %q", resp.GroupID, "perm-group-uuid")
	}

	// Wrong/expired code
	rawBad, _ := json.Marshal(GroupJoinRequest{Code: "LB-9999-XXXX"})
	recBad := httptest.NewRecorder()
	srv.handleGroupJoin(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/group/join", bytes.NewReader(rawBad)))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("invalid join status = %d, want 403", recBad.Code)
	}
}

func TestHandlePing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgDir := t.TempDir()
	cfgMgr, err := config.NewManagerInDir(cfgDir)
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.DeviceID = "srv-id-1"
	cfg.DeviceName = "MyDesktop"
	cfg.Port = 54321
	cfg.GroupID = "group-abc"
	cfg.SaveDir = t.TempDir()
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	identity, err := lcrypto.LoadOrCreateIdentity(cfgDir, cfg.DeviceID)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity failed: %v", err)
	}

	disc := discovery.NewService(cfg.DeviceID, cfg.DeviceName, cfg.Port, identity.ShortFP, "", config.GroupHash(cfg.GroupID), nil)
	if err := disc.UpdateConfig(cfg.DeviceName, cfg.Port, "", config.GroupHash(cfg.GroupID), "joinhash1234"); err != nil {
		t.Logf("UpdateConfig mdns warning (ok in test): %v", err)
	}
	defer disc.Stop()

	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()
	srv := NewServer(mgr, cfgMgr, identity, disc)

	rec := httptest.NewRecorder()
	srv.handlePing(rec, httptest.NewRequest(http.MethodGet, "/api/v1/p2p/ping", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp PingResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if resp.DeviceID != "srv-id-1" || resp.DeviceName != "MyDesktop" || resp.OS != runtime.GOOS || resp.Port != 54321 {
		t.Fatalf("unexpected ping metadata: %+v", resp)
	}
	if resp.Fingerprint != identity.ShortFP || resp.GroupHash != config.GroupHash(cfg.GroupID) || resp.JoinHash != "joinhash1234" {
		t.Fatalf("unexpected ping hashes/fp: %+v", resp)
	}
}

func TestHandlePrepareAndClipboardTouchPeer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(t.TempDir())
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.SaveDir = t.TempDir()
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	disc := discovery.NewService("self", "Self", 53317, "fp", "", "", nil)
	defer disc.Stop()
	peer := disc.AddManualPeer("192.168.1.90:53317", "Sender")
	initialSeen := peer.LastSeen

	mgr := NewManager(&recordingEventSink{})
	defer mgr.Stop()
	srv := NewServer(mgr, cfgMgr, nil, disc)

	time.Sleep(1100 * time.Millisecond)

	prepBody, _ := json.Marshal(PrepareRequest{
		SenderID:   peer.DeviceID,
		SenderName: "Sender",
		Files:      []FileMeta{{FileID: "f1", RelativePath: "a.txt", Size: 1, SHA256: "abc"}},
	})
	rec1 := httptest.NewRecorder()
	srv.handlePrepare(rec1, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/prepare", bytes.NewReader(prepBody)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("handlePrepare status = %d, want 200", rec1.Code)
	}

	peersAfterPrep := disc.GetPeers()
	if len(peersAfterPrep) != 1 || peersAfterPrep[0].LastSeen <= initialSeen {
		t.Fatalf("expected handlePrepare to refresh LastSeen (> %d), got %+v", initialSeen, peersAfterPrep)
	}
	seenAfterPrep := peersAfterPrep[0].LastSeen

	time.Sleep(1100 * time.Millisecond)

	clipBody, _ := json.Marshal(ClipboardSendRequest{
		SenderID:   peer.DeviceID,
		SenderName: "Sender",
		Text:       "hello touch",
	})
	rec2 := httptest.NewRecorder()
	srv.handleClipboard(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/p2p/clipboard", bytes.NewReader(clipBody)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("handleClipboard status = %d, want 200", rec2.Code)
	}

	peersAfterClip := disc.GetPeers()
	if len(peersAfterClip) != 1 || peersAfterClip[0].LastSeen <= seenAfterPrep {
		t.Fatalf("expected handleClipboard to refresh LastSeen (> %d), got %+v", seenAfterPrep, peersAfterClip)
	}
}
