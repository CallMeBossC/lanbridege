package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestIsVirtualInterface(t *testing.T) {
	virtual := []string{
		"vEthernet (WSL)",
		"VMware Network Adapter VMnet8",
		"VirtualBox Host-Only Network",
		"Clash",
		"mihomo-tun",
		"本地连接* 10",
		"蓝牙网络连接",
		"bridge0",
		"bridge100",
		"awdl0",
		"llw0",
		"anpi0",
		"utun3",
		"virbr0",
		"cni0",
		"wg0",
		"docker0",
		"br-1234567890ab",
		"tailscale0",
		"ztks123456",
		"Wintun Userspace Tunnel",
	}
	for _, name := range virtual {
		if !isVirtualInterface(name) {
			t.Errorf("expected %q to be classified as virtual", name)
		}
	}

	physical := []string{
		"en0",
		"en1",
		"eth0",
		"wlan0",
		"WLAN",
		"Wi-Fi",
		"以太网",
		"Ethernet",
		"本地连接",
	}
	for _, name := range physical {
		if isVirtualInterface(name) {
			t.Errorf("expected %q to be classified as physical", name)
		}
	}
}

func TestBroadcastAddrAndSubnetMatching(t *testing.T) {
	_, net24, _ := net.ParseCIDR("192.168.1.42/24")
	if got := BroadcastAddr(net24).String(); got != "192.168.1.255" {
		t.Fatalf("BroadcastAddr(/24) = %s, want 192.168.1.255", got)
	}

	_, net22, _ := net.ParseCIDR("10.10.2.5/22")
	if got := BroadcastAddr(net22).String(); got != "10.10.3.255" {
		t.Fatalf("BroadcastAddr(/22) = %s, want 10.10.3.255", got)
	}

	_, net31, _ := net.ParseCIDR("10.0.0.1/31")
	if got := BroadcastAddr(net31); got != nil {
		t.Fatalf("BroadcastAddr(/31) = %v, want nil", got)
	}

	_, net32, _ := net.ParseCIDR("10.0.0.1/32")
	if got := BroadcastAddr(net32); got != nil {
		t.Fatalf("BroadcastAddr(/32) = %v, want nil", got)
	}

	cands := []IfaceCandidate{
		{IPv4: net.ParseIP("10.10.2.5").To4(), IPNet: net22, IsPrivate: true},
	}
	addrs := []net.IP{
		net.ParseIP("172.24.0.1"),
		net.ParseIP("10.10.3.8"),
	}
	if got := selectPeerIPv4WithCandidates(addrs, net.ParseIP("10.10.2.5"), cands); got != "10.10.3.8" {
		t.Fatalf("expected /22 match 10.10.3.8, got %q", got)
	}

	_, net16, _ := net.ParseCIDR("172.16.10.2/16")
	cands16 := []IfaceCandidate{
		{IPv4: net.ParseIP("172.16.10.2").To4(), IPNet: net16, IsPrivate: true},
	}
	addrs16 := []net.IP{
		net.ParseIP("192.168.56.1"),
		net.ParseIP("172.16.99.42"),
	}
	if got := selectPeerIPv4WithCandidates(addrs16, net.ParseIP("172.16.10.2"), cands16); got != "172.16.99.42" {
		t.Fatalf("expected /16 match 172.16.99.42, got %q", got)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestUDPBeaconEndToEndLifecycle(t *testing.T) {
	svcA := NewService("node-a", "Alpha", 53317, "FPA", "", "gh1", nil)
	svcA.disableMDNS = true
	svcA.allowLoopback = true
	svcA.udpPort = 0

	svcB := NewService("node-b", "Beta", 53319, "FPB", "", "gh1", nil)
	svcB.disableMDNS = true
	svcB.allowLoopback = true
	svcB.udpPort = 0

	if err := svcA.Start(); err != nil {
		t.Fatalf("svcA.Start failed: %v", err)
	}
	defer svcA.Stop()
	if err := svcB.Start(); err != nil {
		t.Fatalf("svcB.Start failed: %v", err)
	}
	defer svcB.Stop()

	portA := svcA.beacon.actualPort
	portB := svcB.beacon.actualPort
	if portA <= 0 || portB <= 0 {
		t.Fatalf("expected valid ephemeral UDP ports, got A=%d B=%d", portA, portB)
	}

	// Cross-wire broadcast targets to loopback ephemeral ports.
	svcA.mu.Lock()
	svcA.testBroadcastTargets = []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: portB}}
	svcA.mu.Unlock()
	svcB.mu.Lock()
	svcB.testBroadcastTargets = []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: portA}}
	svcB.mu.Unlock()

	// Trigger probe from A -> B; B should reply unicast announce to A's reply port.
	svcA.broadcastUDP(beaconTypeProbe)

	waitUntil(t, 2*time.Second, func() bool {
		peersA := svcA.GetPeers()
		peersB := svcB.GetPeers()
		return len(peersA) == 1 && peersA[0].DeviceID == "node-b" &&
			len(peersB) == 1 && peersB[0].DeviceID == "node-a"
	}, "expected bidirectional UDP beacon discovery between A and B")

	// Verify UpdateConfig propagates name, group hash, and join hash.
	if err := svcB.UpdateConfig("Beta-Renamed", 53320, "", "gh2", "join-xyz"); err != nil {
		t.Fatalf("svcB.UpdateConfig failed: %v", err)
	}

	waitUntil(t, 2*time.Second, func() bool {
		for _, p := range svcA.GetPeers() {
			if p.DeviceID == "node-b" && p.DeviceName == "Beta-Renamed" && p.Port == 53320 && p.GroupHash == "gh2" && p.JoinHash == "join-xyz" && !p.IsSameGroup {
				return true
			}
		}
		return false
	}, "expected svcA to receive updated metadata from svcB")

	// Verify FindPeerByJoinHash locates peer quickly via cache/probe.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	found, ok := svcA.FindPeerByJoinHash(ctx, "join-xyz")
	if !ok || found.DeviceID != "node-b" {
		t.Fatalf("FindPeerByJoinHash failed: ok=%v found=%+v", ok, found)
	}

	// Verify Stop sends bye packets and removes peer from A immediately.
	svcB.Stop()
	waitUntil(t, 2*time.Second, func() bool {
		return len(svcA.GetPeers()) == 0
	}, "expected node-b to be removed from svcA after bye packet")
}

func TestDefaultProbePeerPingAndLegacyCompat(t *testing.T) {
	t.Run("200 ping endpoint", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/p2p/ping" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pingPayload{
				DeviceID:    "peer-ping",
				DeviceName:  "PingedHost",
				OS:          "linux",
				Port:        53317,
				Fingerprint: "AABBCCDDEEFF0011",
				GroupHash:   "mygroup",
				JoinHash:    "myjoin",
			})
		}))
		defer srv.Close()

		u, _ := url.Parse(srv.URL)
		host, portStr, _ := net.SplitHostPort(u.Host)
		port, _ := strconv.Atoi(portStr)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		got, ok := defaultProbePeer(ctx, PeerInfo{
			DeviceID: "peer-ping",
			IP:       host,
			Port:     port,
		}, "mygroup")
		if !ok {
			t.Fatalf("expected probe to succeed")
		}
		if got.DeviceName != "PingedHost" || got.OS != "linux" || !got.IsSameGroup || got.JoinHash != "myjoin" || got.Fingerprint != "AABBCCDDEEFF0011" {
			t.Fatalf("unexpected probed peer: %+v", got)
		}
	})

	t.Run("404 legacy v1.0.3 peer fingerprint check", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()

		u, _ := url.Parse(srv.URL)
		host, portStr, _ := net.SplitHostPort(u.Host)
		port, _ := strconv.Atoi(portStr)
		certFP := shortCertFP(srv.Certificate().Raw)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		if _, ok := defaultProbePeer(ctx, PeerInfo{
			DeviceID:    "legacy-ok",
			IP:          host,
			Port:        port,
			Fingerprint: certFP,
		}, ""); !ok {
			t.Fatalf("expected legacy 404 probe to succeed when cert fingerprint matches")
		}

		if _, ok := defaultProbePeer(ctx, PeerInfo{
			DeviceID:    "legacy-mismatch",
			IP:          host,
			Port:        port,
			Fingerprint: "0000000000000000",
		}, ""); ok {
			t.Fatalf("expected legacy 404 probe to fail when cert fingerprint mismatches")
		}
	})
}

func TestPruneOrVerifyExpiredAndTouchPeer(t *testing.T) {
	var mu sync.Mutex
	probeOK := true
	probeCalls := 0
	var lastCallbacks [][]PeerInfo

	svc := NewService("self", "Self", 53317, "fp", "", "", func(peers []PeerInfo) {
		mu.Lock()
		lastCallbacks = append(lastCallbacks, peers)
		mu.Unlock()
	})
	svc.probePeerFn = func(_ context.Context, peer PeerInfo, _ string) (PeerInfo, bool) {
		mu.Lock()
		defer mu.Unlock()
		probeCalls++
		if !probeOK {
			return PeerInfo{}, false
		}
		peer.LastSeen = time.Now().Unix()
		return peer, true
	}

	staleTS := time.Now().Add(-45 * time.Second).Unix()
	svc.upsertPeer(PeerInfo{
		DeviceID:   "p1",
		DeviceName: "Peer1",
		IP:         "192.168.1.50",
		Port:       53317,
		Addr:       "192.168.1.50:53317",
		LastSeen:   staleTS,
	})

	// 1. Stale peer survives when HTTPS probe succeeds.
	svc.pruneOrVerifyExpired(context.Background())
	peers := svc.GetPeers()
	if len(peers) != 1 || peers[0].LastSeen <= staleTS {
		t.Fatalf("expected peer to survive and refresh LastSeen, got %+v", peers)
	}

	// 2. Make peer stale again and fail probe once: peer should still be kept (miss=1).
	svc.mu.Lock()
	p := svc.peers["p1"]
	p.LastSeen = staleTS
	svc.peers["p1"] = p
	svc.mu.Unlock()

	mu.Lock()
	probeOK = false
	mu.Unlock()

	svc.pruneOrVerifyExpired(context.Background())
	if len(svc.GetPeers()) != 1 {
		t.Fatalf("expected peer to remain after 1st failed probe")
	}

	// 3. TouchPeer resets misses and refreshes LastSeen.
	svc.TouchPeer("p1")
	svc.mu.RLock()
	misses := svc.peerMisses["p1"]
	lastSeen := svc.peers["p1"].LastSeen
	svc.mu.RUnlock()
	if misses != 0 || lastSeen <= staleTS {
		t.Fatalf("expected TouchPeer to reset misses and refresh LastSeen (misses=%d lastSeen=%d)", misses, lastSeen)
	}

	// 4. Stale again, fail twice -> peer removed and onChange fires.
	svc.mu.Lock()
	p = svc.peers["p1"]
	p.LastSeen = staleTS
	svc.peers["p1"] = p
	svc.mu.Unlock()

	svc.pruneOrVerifyExpired(context.Background())
	if len(svc.GetPeers()) != 1 {
		t.Fatalf("expected peer to remain after 1st miss following TouchPeer")
	}
	svc.pruneOrVerifyExpired(context.Background())
	if len(svc.GetPeers()) != 0 {
		t.Fatalf("expected peer to be removed after 2nd consecutive failed probe, got %+v", svc.GetPeers())
	}

	mu.Lock()
	if len(lastCallbacks) == 0 || len(lastCallbacks[len(lastCallbacks)-1]) != 0 {
		t.Fatalf("expected final onChange callback with empty peer list, got %+v", lastCallbacks)
	}
	mu.Unlock()
}

func TestCheckLocalIPChangePreservesSubnetAndUpdatesSigOnError(t *testing.T) {
	candidates := SelectedCandidates("")
	if len(candidates) == 0 {
		t.Skip("no active physical IPv4 interface available in this environment")
	}
	curSig := ActiveIPv4Signature("")
	if curSig == "" {
		t.Skip("empty active IPv4 signature")
	}

	var mu sync.Mutex
	regCalls := 0
	netChanges := 0

	svc := NewService("self", "Self", 53317, "fp", "", "", nil)
	svc.disableMDNS = false
	svc.registerMDNSFn = func() error {
		mu.Lock()
		regCalls++
		mu.Unlock()
		return errors.New("simulated mdns register failure")
	}
	svc.SetOnNetworkChange(func() {
		mu.Lock()
		netChanges++
		mu.Unlock()
	})
	defer svc.Stop()

	// Seed one peer inside current physical subnet and one outside it.
	inSubnetIP := candidates[0].IPv4.String()
	svc.upsertPeer(PeerInfo{
		DeviceID:   "in-subnet",
		DeviceName: "SameLAN",
		IP:         inSubnetIP,
		Port:       53317,
		Addr:       net.JoinHostPort(inSubnetIP, "53317"),
		LastSeen:   time.Now().Unix(),
	})
	svc.upsertPeer(PeerInfo{
		DeviceID:   "out-subnet",
		DeviceName: "OldLAN",
		IP:         "198.51.100.77",
		Port:       53317,
		Addr:       "198.51.100.77:53317",
		LastSeen:   time.Now().Unix(),
	})

	// Force a mismatch with lastIPSig.
	svc.mu.Lock()
	svc.lastIPSig = "198.51.100.1"
	svc.mu.Unlock()

	svc.checkLocalIPChange()

	peers := svc.GetPeers()
	if len(peers) != 1 || peers[0].DeviceID != "in-subnet" {
		t.Fatalf("expected only in-subnet peer to remain, got %+v", peers)
	}
	svc.mu.RLock()
	gotSig := svc.lastIPSig
	svc.mu.RUnlock()
	if gotSig != curSig {
		t.Fatalf("expected lastIPSig to advance to %q even on register failure, got %q", curSig, gotSig)
	}

	// Second call must NOT re-trigger register or network change callback.
	svc.checkLocalIPChange()
	mu.Lock()
	if regCalls != 1 || netChanges != 1 {
		t.Fatalf("expected single transition (regCalls=%d netChanges=%d)", regCalls, netChanges)
	}
	mu.Unlock()
}
