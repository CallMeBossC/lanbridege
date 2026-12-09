package discovery

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
)

func makeTestEntry(id, name, gh, jh string) *zeroconf.ServiceEntry {
	txt := []string{
		"id=" + id,
		"os=darwin",
		"name=" + name,
		"fp=abcd1234",
	}
	if gh != "" {
		txt = append(txt, "gh="+gh)
	}
	if jh != "" {
		txt = append(txt, "jh="+jh)
	}
	entry := zeroconf.NewServiceEntry("LANBridge-Test", MDNSService, MDNSDomain)
	entry.Port = 53317
	entry.Text = txt
	entry.AddrIPv4 = []net.IP{net.ParseIP("192.168.1.50")}
	return entry
}

func TestParseEntryGroupAndJoinTagging(t *testing.T) {
	tests := []struct {
		name          string
		selfGH        string
		peerGH        string
		peerJH        string
		wantSameGroup bool
	}{
		{name: "both open mode", selfGH: "", peerGH: "", wantSameGroup: false},
		{name: "same group", selfGH: "a1b2c3d4e5f6", peerGH: "a1b2c3d4e5f6", peerJH: "ffeeddccbbaa", wantSameGroup: true},
		{name: "self open peer grouped", selfGH: "", peerGH: "a1b2c3d4e5f6", wantSameGroup: false},
		{name: "self grouped peer open", selfGH: "a1b2c3d4e5f6", peerGH: "", wantSameGroup: false},
		{name: "different groups", selfGH: "a1b2c3d4e5f6", peerGH: "112233445566", wantSameGroup: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entry := makeTestEntry("peer-1", "PeerOne", tc.peerGH, tc.peerJH)
			peer, ok := parseEntry(entry, "self-id", tc.selfGH, net.ParseIP("192.168.1.10"))
			if !ok {
				t.Fatalf("parseEntry() ok = false, want true (open discovery)")
			}
			if peer.IsSameGroup != tc.wantSameGroup {
				t.Fatalf("peer.IsSameGroup = %v, want %v", peer.IsSameGroup, tc.wantSameGroup)
			}
			if peer.GroupHash != tc.peerGH {
				t.Fatalf("peer.GroupHash = %q, want %q", peer.GroupHash, tc.peerGH)
			}
			if peer.JoinHash != tc.peerJH {
				t.Fatalf("peer.JoinHash = %q, want %q", peer.JoinHash, tc.peerJH)
			}
		})
	}
}

func TestSameGroupPeersSortedFirst(t *testing.T) {
	svc := NewService("self-id", "Self", 53317, "fp", "", "myhash123456", nil)
	defer svc.Stop()

	svc.upsertPeer(PeerInfo{
		DeviceID:    "other-a",
		DeviceName:  "A-OtherPC",
		IP:          "192.168.1.10",
		Port:        53317,
		Addr:        "192.168.1.10:53317",
		GroupHash:   "otherhash0000",
		IsSameGroup: false,
	})
	svc.upsertPeer(PeerInfo{
		DeviceID:    "mine-z",
		DeviceName:  "Z-MyLaptop",
		IP:          "192.168.1.20",
		Port:        53317,
		Addr:        "192.168.1.20:53317",
		GroupHash:   "myhash123456",
		IsSameGroup: true,
	})

	peers := svc.GetPeers()
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(peers))
	}
	if peers[0].DeviceID != "mine-z" || !peers[0].IsSameGroup {
		t.Fatalf("expected same-group peer first, got %+v", peers)
	}
	if peers[1].DeviceID != "other-a" || peers[1].IsSameGroup {
		t.Fatalf("expected other peer second, got %+v", peers)
	}
}

func TestUpdateConfigRecomputesSameGroupOnChange(t *testing.T) {
	var lastPeers []PeerInfo
	svc := NewService("self-id", "Self", 53317, "fp", "", "oldhash123456", func(peers []PeerInfo) {
		lastPeers = peers
	})
	defer svc.Stop()

	svc.upsertPeer(PeerInfo{
		DeviceID:    "peer-old",
		DeviceName:  "A-OldGroup",
		IP:          "192.168.1.20",
		Port:        53317,
		Addr:        "192.168.1.20:53317",
		GroupHash:   "oldhash123456",
		IsSameGroup: true,
	})
	svc.upsertPeer(PeerInfo{
		DeviceID:    "peer-new",
		DeviceName:  "Z-NewGroup",
		IP:          "192.168.1.21",
		Port:        53317,
		Addr:        "192.168.1.21:53317",
		GroupHash:   "newhash654321",
		IsSameGroup: false,
	})

	_ = svc.UpdateConfig("Self", 53317, "", "newhash654321", "joinhash9999")

	peers := svc.GetPeers()
	if len(peers) != 2 {
		t.Fatalf("expected both peers to remain, got %+v", peers)
	}
	if peers[0].DeviceID != "peer-new" || !peers[0].IsSameGroup {
		t.Fatalf("expected peer-new to become IsSameGroup=true and sort first, got %+v", peers)
	}
	if peers[1].DeviceID != "peer-old" || peers[1].IsSameGroup {
		t.Fatalf("expected peer-old to become IsSameGroup=false and sort second, got %+v", peers)
	}
	if len(lastPeers) != 2 || !lastPeers[0].IsSameGroup || lastPeers[1].IsSameGroup {
		t.Fatalf("expected onChange callback with updated IsSameGroup ordering, got %+v", lastPeers)
	}
}

func TestFindPeerByJoinHashFromCache(t *testing.T) {
	svc := NewService("self-id", "Self", 53317, "fp", "", "", nil)
	defer svc.Stop()

	svc.upsertPeer(PeerInfo{
		DeviceID:   "peer-invite",
		DeviceName: "InviteHost",
		IP:         "192.168.1.99",
		Port:       53317,
		Addr:       "192.168.1.99:53317",
		JoinHash:   "abcdef123456",
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	p, ok := svc.FindPeerByJoinHash(ctx, "abcdef123456")
	if !ok || p.DeviceID != "peer-invite" {
		t.Fatalf("expected peer-invite from cache, got ok=%v peer=%+v", ok, p)
	}
}

func TestParseEntryPrefersSameSubnetIPv4(t *testing.T) {
	entry := makeTestEntry("peer-subnet", "MultiNIC", "", "")
	entry.AddrIPv4 = []net.IP{
		net.ParseIP("10.0.0.5"),
		net.ParseIP("192.168.1.50"),
	}
	peer, ok := parseEntry(entry, "self-id", "", net.ParseIP("192.168.1.10"))
	if !ok {
		t.Fatalf("expected parseEntry ok=true")
	}
	if peer.IP != "192.168.1.50" {
		t.Fatalf("expected same-subnet IP 192.168.1.50, got %q", peer.IP)
	}
}

func TestRefreshClearsNonManualPeers(t *testing.T) {
	var callbacks [][]PeerInfo
	svc := NewService("self-id", "Self", 53317, "fp", "", "", func(peers []PeerInfo) {
		callbacks = append(callbacks, peers)
	})
	defer svc.Stop()

	svc.upsertPeer(PeerInfo{
		DeviceID:   "auto-peer",
		DeviceName: "AutoPeer",
		IP:         "192.168.1.20",
		Port:       53317,
		Addr:       "192.168.1.20:53317",
	})
	svc.AddManualPeer("192.168.1.30:53317", "ManualPeer")

	callbacks = nil
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = svc.RefreshWithContext(ctx)

	peers := svc.GetPeers()
	hasManual := false
	for _, p := range peers {
		if p.DeviceID == "auto-peer" {
			t.Fatalf("expected stale auto-peer to be cleared, still present: %+v", p)
		}
		if p.DeviceID == "manual:192.168.1.30:53317" {
			hasManual = true
		}
	}
	if !hasManual {
		t.Fatalf("expected manual peer to remain after Refresh, got %+v", peers)
	}
	if len(callbacks) == 0 || len(callbacks[0]) != 1 || !callbacks[0][0].Manual {
		t.Fatalf("expected first onChange callback to contain only manual peer, got %+v", callbacks)
	}
}
