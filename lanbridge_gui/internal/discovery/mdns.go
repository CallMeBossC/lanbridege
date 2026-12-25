package discovery

import (
	"context"
	"fmt"
	"log"
	"net"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

const (
	MDNSService         = "_lanbridge._tcp"
	MDNSDomain          = "local."
	udpAnnounceInterval = 5 * time.Second
	mdnsScanInterval    = 12 * time.Second
	mdnsScanTimeout     = 4 * time.Second
	refreshScanTimeout  = 2500 * time.Millisecond
	peerSoftStaleAfter  = 35 * time.Second
	peerHardExpireAfter = 75 * time.Second
	verifyProbeTimeout  = 1500 * time.Millisecond
	maxVerifyMisses     = 2
	sleepJumpThreshold  = 15 * time.Second
)

// PeerInfo describes a discovered or manually added LANBridge peer.
type PeerInfo struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	OS          string `json:"os"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Addr        string `json:"addr"`
	Fingerprint string `json:"fingerprint"`
	GroupHash   string `json:"group_hash,omitempty"`
	JoinHash    string `json:"join_hash,omitempty"`
	IsSameGroup bool   `json:"is_same_group"`
	LastSeen    int64  `json:"last_seen"`
	Manual      bool   `json:"manual"`
}

// Service manages dual-channel LAN discovery (UDP beacon + mDNS),
// active HTTPS liveness verification, and the thread-safe peer table.
type Service struct {
	mu              sync.RWMutex
	peers           map[string]PeerInfo
	peerMisses      map[string]int
	cancel          context.CancelFunc
	onChange        func([]PeerInfo)
	onNetworkChange func()

	deviceID       string
	deviceName     string
	port           int
	fpPrefix       string
	preferredIface string
	groupHash      string
	joinHash       string
	lastIPSig      string
	mdnsReady      bool

	serverMu sync.Mutex
	server   *zeroconf.Server

	scanMu sync.Mutex

	beaconMu sync.Mutex
	beacon   *udpBeacon

	// Defaults set by NewService; overridable in unit tests.
	udpPort              int
	allowLoopback        bool
	testBroadcastTargets []*net.UDPAddr
	probePeerFn          func(ctx context.Context, peer PeerInfo, selfGroupHash string) (PeerInfo, bool)
	disableMDNS          bool
	registerMDNSFn       func() error
}

// SetOnNetworkChange registers a callback invoked when local physical IPv4 addresses change.
func (s *Service) SetOnNetworkChange(fn func()) {
	s.mu.Lock()
	s.onNetworkChange = fn
	s.mu.Unlock()
}

// ActiveJoinHash returns the currently advertised temporary group join code hash, if any.
func (s *Service) ActiveJoinHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.joinHash
}

// TouchPeer refreshes LastSeen and resets miss counters for an active peer (e.g. during transfer).
func (s *Service) TouchPeer(deviceID string) {
	if deviceID == "" {
		return
	}
	s.mu.Lock()
	if p, ok := s.peers[deviceID]; ok {
		p.LastSeen = time.Now().Unix()
		s.peers[deviceID] = p
		delete(s.peerMisses, deviceID)
	}
	s.mu.Unlock()
}

// NewService creates a new dual-channel LAN discovery service.
func NewService(deviceID, deviceName string, port int, fpPrefix, preferredIface, groupHash string, onChange func([]PeerInfo)) *Service {
	return &Service{
		peers:          make(map[string]PeerInfo),
		peerMisses:     make(map[string]int),
		onChange:       onChange,
		deviceID:       deviceID,
		deviceName:     deviceName,
		port:           port,
		fpPrefix:       fpPrefix,
		preferredIface: preferredIface,
		groupHash:      groupHash,
		udpPort:        UDPBeaconPort,
		probePeerFn:    defaultProbePeer,
	}
}

// Start initializes UDP beacon and mDNS registration and begins the background discovery loop.
// Even if one or both channels initially fail (e.g. Wi-Fi not ready at boot), the loop still starts
// so discovery recovers automatically once a network interface becomes available.
func (s *Service) Start() error {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	preferred := s.preferredIface
	s.lastIPSig = ActiveIPv4Signature(preferred)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	disableMDNS := s.disableMDNS
	s.mu.Unlock()

	beaconErr := s.startBeacon()
	var mdnsErr error
	if !disableMDNS {
		mdnsErr = s.registerMDNSServer()
	}

	s.sendUDPBurst(ctx, true)
	go s.loop(ctx, false)

	if beaconErr != nil && (disableMDNS || mdnsErr != nil) {
		if mdnsErr != nil {
			return fmt.Errorf("start discovery failed (udp: %v; mdns: %w)", beaconErr, mdnsErr)
		}
		return fmt.Errorf("start discovery failed (udp: %w)", beaconErr)
	}
	return nil
}

func (s *Service) startBeacon() error {
	s.beaconMu.Lock()
	defer s.beaconMu.Unlock()

	if s.beacon != nil {
		s.beacon.stop(false)
		s.beacon = nil
	}
	b, err := newUDPBeacon(s)
	if err != nil {
		log.Printf("[discovery] start udp beacon failed: %v", err)
		return err
	}
	s.beacon = b
	return nil
}

func (s *Service) restartBeacon(sendBye bool) error {
	s.beaconMu.Lock()
	defer s.beaconMu.Unlock()

	if s.beacon != nil {
		s.beacon.stop(sendBye)
		s.beacon = nil
	}
	b, err := newUDPBeacon(s)
	if err != nil {
		log.Printf("[discovery] restart udp beacon failed: %v", err)
		return err
	}
	s.beacon = b
	return nil
}

func (s *Service) stopBeacon(sendBye bool) {
	s.beaconMu.Lock()
	defer s.beaconMu.Unlock()

	if s.beacon != nil {
		s.beacon.stop(sendBye)
		s.beacon = nil
	}
}

func (s *Service) broadcastUDP(msgType string) {
	s.beaconMu.Lock()
	b := s.beacon
	s.beaconMu.Unlock()
	if b != nil {
		b.broadcastPacket(msgType)
	}
}

func (s *Service) sendUDPBurst(ctx context.Context, includeProbe bool) {
	s.broadcastUDP(beaconTypeAnnounce)
	if includeProbe {
		s.broadcastUDP(beaconTypeProbe)
	}

	go func() {
		for _, d := range []time.Duration{250 * time.Millisecond, 550 * time.Millisecond} {
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			s.broadcastUDP(beaconTypeAnnounce)
			if includeProbe {
				s.broadcastUDP(beaconTypeProbe)
			}
		}
	}()
}

func (s *Service) registerMDNSServer() error {
	s.mu.RLock()
	fn := s.registerMDNSFn
	disable := s.disableMDNS
	s.mu.RUnlock()

	if disable {
		return nil
	}
	if fn != nil {
		err := fn()
		s.mu.Lock()
		s.mdnsReady = err == nil
		s.mu.Unlock()
		return err
	}

	s.mu.RLock()
	deviceID := s.deviceID
	deviceName := s.deviceName
	port := s.port
	fpPrefix := s.fpPrefix
	preferred := s.preferredIface
	groupHash := s.groupHash
	joinHash := s.joinHash
	s.mu.RUnlock()

	ifaces := SelectedInterfaces(preferred)
	txt := []string{
		"id=" + deviceID,
		"os=" + runtime.GOOS,
		"name=" + deviceName,
		"fp=" + fpPrefix,
	}
	if groupHash != "" {
		txt = append(txt, "gh="+groupHash)
	}
	if joinHash != "" {
		txt = append(txt, "jh="+joinHash)
	}
	instance := fmt.Sprintf("LANBridge-%s-%s", sanitizeInstance(deviceName), shortID(deviceID))

	s.serverMu.Lock()
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
	srv, err := zeroconf.Register(instance, MDNSService, MDNSDomain, port, txt, ifaces)
	if err != nil && len(ifaces) > 0 {
		log.Printf("[discovery] mdns register on selected interfaces failed (%v), retrying with default interfaces", err)
		srv, err = zeroconf.Register(instance, MDNSService, MDNSDomain, port, txt, nil)
	}
	if err == nil {
		s.server = srv
	}
	s.serverMu.Unlock()

	s.mu.Lock()
	s.mdnsReady = err == nil
	s.mu.Unlock()

	if err != nil {
		log.Printf("[discovery] register mdns failed: %v", err)
		return fmt.Errorf("register mdns: %w", err)
	}
	return nil
}

func (s *Service) stopMDNSServer() {
	s.serverMu.Lock()
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
	s.serverMu.Unlock()

	s.mu.Lock()
	s.mdnsReady = false
	s.mu.Unlock()
}

// UpdateConfig updates advertised metadata and refreshes mDNS/UDP announcements without wiping peers.
func (s *Service) UpdateConfig(deviceName string, port int, preferredIface, groupHash, joinHash string) error {
	s.mu.Lock()
	groupChanged := s.groupHash != groupHash
	ifaceChanged := s.preferredIface != preferredIface
	s.deviceName = deviceName
	s.port = port
	s.preferredIface = preferredIface
	s.groupHash = groupHash
	s.joinHash = joinHash
	disableMDNS := s.disableMDNS
	var list []PeerInfo
	if groupChanged {
		for id, p := range s.peers {
			p.IsSameGroup = groupHash != "" && p.GroupHash == groupHash
			s.peers[id] = p
		}
		list = s.snapshotLocked()
	}
	onChange := s.onChange
	s.mu.Unlock()

	if groupChanged && onChange != nil {
		onChange(list)
	}

	var mdnsErr error
	if !disableMDNS {
		mdnsErr = s.registerMDNSServer()
	}

	s.beaconMu.Lock()
	hasBeacon := s.beacon != nil
	s.beaconMu.Unlock()

	if ifaceChanged || !hasBeacon {
		_ = s.restartBeacon(false)
	}
	s.broadcastUDP(beaconTypeAnnounce)
	return mdnsErr
}

// FindPeerByJoinHash locates a peer advertising the given join code hash,
// checking the cached peer table first and probing over both UDP and mDNS if needed.
func (s *Service) FindPeerByJoinHash(ctx context.Context, joinHash string) (PeerInfo, bool) {
	if joinHash == "" {
		return PeerInfo{}, false
	}
	if p, ok := s.findPeerByJoinHashOnce(joinHash); ok {
		return p, true
	}

	s.sendUDPBurst(ctx, true)
	// Fast check for UDP unicast replies before/alongside mDNS scan.
	if p, ok := s.waitForJoinHash(ctx, joinHash, 350*time.Millisecond); ok {
		return p, true
	}

	s.scanOnce(ctx)
	if p, ok := s.findPeerByJoinHashOnce(joinHash); ok {
		return p, true
	}

	select {
	case <-ctx.Done():
		return PeerInfo{}, false
	case <-time.After(600 * time.Millisecond):
	}
	s.broadcastUDP(beaconTypeProbe)
	if p, ok := s.waitForJoinHash(ctx, joinHash, 250*time.Millisecond); ok {
		return p, true
	}
	s.scanOnce(ctx)
	return s.findPeerByJoinHashOnce(joinHash)
}

func (s *Service) waitForJoinHash(ctx context.Context, joinHash string, maxWait time.Duration) (PeerInfo, bool) {
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		if p, ok := s.findPeerByJoinHashOnce(joinHash); ok {
			return p, true
		}
		select {
		case <-ctx.Done():
			return PeerInfo{}, false
		case <-deadline.C:
			return PeerInfo{}, false
		case <-ticker.C:
		}
	}
}

func (s *Service) findPeerByJoinHashOnce(joinHash string) (PeerInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.peers {
		if p.JoinHash == joinHash {
			return p, true
		}
	}
	return PeerInfo{}, false
}

// Stop shuts down background scanning, UDP beacon (sending bye packets), and mDNS registration.
func (s *Service) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.mu.Unlock()

	s.stopBeacon(true)
	s.stopMDNSServer()
}

// Refresh clears stale auto-discovered peers, re-binds discovery sockets to current interfaces,
// and synchronously runs an active scan so peers on the new LAN are discovered immediately.
func (s *Service) Refresh() error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshScanTimeout)
	defer cancel()
	return s.RefreshWithContext(ctx)
}

// RefreshWithContext clears stale auto-discovered peers, re-registers UDP beacon and mDNS,
// and synchronously scans within ctx without overlapping background scans.
func (s *Service) RefreshWithContext(ctx context.Context) error {
	s.mu.Lock()
	for id, p := range s.peers {
		if !p.Manual {
			delete(s.peers, id)
			delete(s.peerMisses, id)
		}
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	preferred := s.preferredIface
	s.lastIPSig = ActiveIPv4Signature(preferred)
	disableMDNS := s.disableMDNS
	list := s.snapshotLocked()
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange(list)
	}

	beaconErr := s.restartBeacon(false)
	var mdnsErr error
	if !disableMDNS {
		mdnsErr = s.registerMDNSServer()
	}

	loopCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel = cancel
	s.mu.Unlock()

	s.sendUDPBurst(loopCtx, true)
	if !disableMDNS {
		s.scanOnceWithTimeout(ctx, refreshScanTimeout, true)
	}
	if onChange != nil {
		onChange(s.GetPeers())
	}

	go s.loop(loopCtx, true)

	if mdnsErr != nil {
		return mdnsErr
	}
	return beaconErr
}

// GetPeers returns a sorted snapshot of currently known peers.
func (s *Service) GetPeers() []PeerInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

// AddManualPeer adds or updates a manually specified peer (e.g. from IP:Port dialog).
func (s *Service) AddManualPeer(addr, name string) PeerInfo {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	port := 53317
	if err == nil && portStr != "" {
		_, _ = fmt.Sscanf(portStr, "%d", &port)
	} else {
		host = strings.TrimSpace(addr)
	}
	if name == "" {
		name = host
	}
	key := "manual:" + net.JoinHostPort(host, fmt.Sprintf("%d", port))
	peer := PeerInfo{
		DeviceID:   key,
		DeviceName: name,
		OS:         "unknown",
		IP:         host,
		Port:       port,
		Addr:       net.JoinHostPort(host, fmt.Sprintf("%d", port)),
		LastSeen:   time.Now().Unix(),
		Manual:     true,
	}

	s.mu.Lock()
	s.peers[key] = peer
	list := s.snapshotLocked()
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange(list)
	}
	return peer
}

func (s *Service) loop(ctx context.Context, skipInitialScan bool) {
	lastWall := time.Now()
	lastMDNSScan := time.Now()

	s.mu.RLock()
	disableMDNS := s.disableMDNS
	s.mu.RUnlock()

	if !skipInitialScan && !disableMDNS {
		s.scanOnce(ctx)
		lastMDNSScan = time.Now()
	}

	ticker := time.NewTicker(udpAnnounceInterval)
	defer ticker.Stop()

	tickCount := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			if now.Sub(lastWall) > sleepJumpThreshold {
				s.handleWakeFromSleep(ctx)
				lastMDNSScan = time.Now()
			}
			lastWall = now
			tickCount++

			s.checkLocalIPChange()

			s.mu.RLock()
			needMDNSRetry := !s.mdnsReady && !s.disableMDNS
			disableMDNS = s.disableMDNS
			s.mu.RUnlock()

			if needMDNSRetry {
				_ = s.registerMDNSServer()
			}

			s.broadcastUDP(beaconTypeAnnounce)
			if tickCount%2 == 0 {
				s.broadcastUDP(beaconTypeProbe)
			}

			if !disableMDNS && time.Since(lastMDNSScan) >= mdnsScanInterval {
				lastMDNSScan = time.Now()
				go s.scanOnceWithTimeout(ctx, mdnsScanTimeout, false)
			}

			s.pruneOrVerifyExpired(ctx)
		}
	}
}

func (s *Service) handleWakeFromSleep(ctx context.Context) {
	log.Printf("[discovery] detected wake from sleep, rebinding discovery sockets")
	_ = s.restartBeacon(false)
	s.mu.RLock()
	disableMDNS := s.disableMDNS
	s.mu.RUnlock()
	if !disableMDNS {
		_ = s.registerMDNSServer()
	}
	s.sendUDPBurst(ctx, true)
	if !disableMDNS {
		s.scanOnce(ctx)
	}
}

func (s *Service) checkLocalIPChange() {
	s.mu.RLock()
	preferred := s.preferredIface
	lastSig := s.lastIPSig
	disableMDNS := s.disableMDNS
	s.mu.RUnlock()

	curSig := ActiveIPv4Signature(preferred)
	if curSig == "" || curSig == lastSig {
		return
	}

	curCandidates := SelectedCandidates(preferred)

	s.mu.Lock()
	if curSig == s.lastIPSig {
		s.mu.Unlock()
		return
	}
	// Always advance lastIPSig before restarting transports so a registration failure
	// cannot trigger an infinite peer-wipe loop on subsequent ticks.
	s.lastIPSig = curSig
	changed := false
	for id, p := range s.peers {
		if p.Manual {
			continue
		}
		if !IPInCandidatesSubnet(net.ParseIP(p.IP), curCandidates) {
			delete(s.peers, id)
			delete(s.peerMisses, id)
			changed = true
		}
	}
	var list []PeerInfo
	if changed {
		list = s.snapshotLocked()
	}
	onChange := s.onChange
	onNetChange := s.onNetworkChange
	s.mu.Unlock()

	_ = s.restartBeacon(false)
	if !disableMDNS {
		_ = s.registerMDNSServer()
	}
	s.broadcastUDP(beaconTypeAnnounce)
	s.broadcastUDP(beaconTypeProbe)

	if changed && onChange != nil {
		onChange(list)
	}
	if onNetChange != nil {
		onNetChange()
	}
}

func (s *Service) scanOnce(parent context.Context) {
	s.scanOnceWithTimeout(parent, mdnsScanTimeout, false)
}

func (s *Service) scanOnceWithTimeout(parent context.Context, timeout time.Duration, waitForLock bool) {
	s.mu.RLock()
	if s.disableMDNS {
		s.mu.RUnlock()
		return
	}
	preferred := s.preferredIface
	selfID := s.deviceID
	selfGroupHash := s.groupHash
	s.mu.RUnlock()

	if waitForLock {
		s.scanMu.Lock()
	} else if !s.scanMu.TryLock() {
		return
	}
	defer s.scanMu.Unlock()

	candidates := SelectedCandidates(preferred)
	var ifaces []net.Interface
	var localIP net.IP
	if len(candidates) > 0 {
		localIP = candidates[0].IPv4
		ifaces = make([]net.Interface, 0, len(candidates))
		for _, c := range candidates {
			ifaces = append(ifaces, c.Interface)
		}
	}

	opts := []zeroconf.ClientOption{
		zeroconf.SelectIPTraffic(zeroconf.IPv4),
	}
	if len(ifaces) > 0 {
		opts = append(opts, zeroconf.SelectIfaces(ifaces))
	}
	resolver, err := zeroconf.NewResolver(opts...)
	if err != nil && len(ifaces) > 0 {
		log.Printf("[discovery] mdns resolver with selected interfaces failed (%v), retrying default", err)
		resolver, err = zeroconf.NewResolver(zeroconf.SelectIPTraffic(zeroconf.IPv4))
	}
	if err != nil {
		log.Printf("[discovery] mdns resolver init failed: %v", err)
		return
	}

	entries := make(chan *zeroconf.ServiceEntry, 16)
	scanCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for entry := range entries {
			if entry == nil {
				continue
			}
			peer, ok := parseEntryWithCandidates(entry, selfID, selfGroupHash, localIP, candidates)
			if !ok {
				continue
			}
			s.upsertPeer(peer)
		}
	}()

	if err := resolver.Browse(scanCtx, MDNSService, MDNSDomain, entries); err != nil {
		log.Printf("[discovery] mdns browse error: %v", err)
	}
	<-scanCtx.Done()
	wg.Wait()
}

func (s *Service) upsertPeer(peer PeerInfo) {
	s.mu.Lock()
	prev, exists := s.peers[peer.DeviceID]
	changed := !exists ||
		prev.DeviceName != peer.DeviceName ||
		prev.IP != peer.IP ||
		prev.Port != peer.Port ||
		prev.OS != peer.OS ||
		prev.Fingerprint != peer.Fingerprint ||
		prev.GroupHash != peer.GroupHash ||
		prev.JoinHash != peer.JoinHash ||
		prev.IsSameGroup != peer.IsSameGroup
	s.peers[peer.DeviceID] = peer
	delete(s.peerMisses, peer.DeviceID)
	var list []PeerInfo
	if changed {
		list = s.snapshotLocked()
	}
	onChange := s.onChange
	s.mu.Unlock()

	if changed && onChange != nil {
		onChange(list)
	}
}

func (s *Service) removePeerByID(deviceID string) {
	if deviceID == "" {
		return
	}
	s.mu.Lock()
	p, exists := s.peers[deviceID]
	if !exists || p.Manual {
		s.mu.Unlock()
		return
	}
	delete(s.peers, deviceID)
	delete(s.peerMisses, deviceID)
	list := s.snapshotLocked()
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange(list)
	}
}

func (s *Service) pruneOrVerifyExpired(parent context.Context) {
	now := time.Now().Unix()
	softCutoff := now - int64(peerSoftStaleAfter.Seconds())
	hardCutoff := now - int64(peerHardExpireAfter.Seconds())

	s.mu.RLock()
	probeFn := s.probePeerFn
	selfGroupHash := s.groupHash
	var stale []PeerInfo
	for _, p := range s.peers {
		if p.Manual {
			continue
		}
		if p.LastSeen <= softCutoff {
			stale = append(stale, p)
		}
	}
	s.mu.RUnlock()

	if len(stale) == 0 {
		return
	}

	if probeFn == nil {
		probeFn = defaultProbePeer
	}

	type probeResult struct {
		oldPeer PeerInfo
		newPeer PeerInfo
		ok      bool
	}

	results := make([]probeResult, len(stale))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, p := range stale {
		wg.Add(1)
		go func(idx int, peer PeerInfo) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-parent.Done():
				return
			}
			pctx, cancel := context.WithTimeout(parent, verifyProbeTimeout)
			refreshed, ok := probeFn(pctx, peer, selfGroupHash)
			cancel()
			results[idx] = probeResult{
				oldPeer: peer,
				newPeer: refreshed,
				ok:      ok,
			}
		}(i, p)
	}
	wg.Wait()

	if parent.Err() != nil {
		return
	}

	for _, res := range results {
		if res.ok {
			if res.newPeer.DeviceID != "" && res.newPeer.DeviceID != res.oldPeer.DeviceID {
				s.removePeerByID(res.oldPeer.DeviceID)
				s.upsertPeer(res.newPeer)
			} else {
				if res.newPeer.DeviceID == "" {
					res.newPeer = res.oldPeer
					res.newPeer.LastSeen = time.Now().Unix()
				}
				s.upsertPeer(res.newPeer)
			}
			continue
		}

		s.mu.Lock()
		cur, exists := s.peers[res.oldPeer.DeviceID]
		if !exists || cur.Manual || cur.LastSeen > softCutoff {
			s.mu.Unlock()
			continue
		}
		s.peerMisses[res.oldPeer.DeviceID]++
		misses := s.peerMisses[res.oldPeer.DeviceID]
		shouldDelete := misses >= maxVerifyMisses || cur.LastSeen <= hardCutoff
		var list []PeerInfo
		onChange := s.onChange
		if shouldDelete {
			delete(s.peers, res.oldPeer.DeviceID)
			delete(s.peerMisses, res.oldPeer.DeviceID)
			list = s.snapshotLocked()
		}
		s.mu.Unlock()

		if shouldDelete && onChange != nil {
			onChange(list)
		}
	}
}

func (s *Service) snapshotLocked() []PeerInfo {
	out := make([]PeerInfo, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsSameGroup != out[j].IsSameGroup {
			return out[i].IsSameGroup
		}
		if out[i].DeviceName != out[j].DeviceName {
			return out[i].DeviceName < out[j].DeviceName
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}

func parseEntry(entry *zeroconf.ServiceEntry, selfID, selfGroupHash string, localIP net.IP) (PeerInfo, bool) {
	return parseEntryWithCandidates(entry, selfID, selfGroupHash, localIP, nil)
}

func parseEntryWithCandidates(entry *zeroconf.ServiceEntry, selfID, selfGroupHash string, localIP net.IP, candidates []IfaceCandidate) (PeerInfo, bool) {
	txt := parseTXT(entry.Text)
	id := txt["id"]
	if id == "" || id == selfID {
		return PeerInfo{}, false
	}
	peerGH := txt["gh"]
	peerJH := txt["jh"]
	sameGroup := selfGroupHash != "" && peerGH == selfGroupHash

	ipStr := selectPeerIPv4WithCandidates(entry.AddrIPv4, localIP, candidates)
	if ipStr == "" {
		return PeerInfo{}, false
	}

	name := txt["name"]
	if name == "" {
		name = entry.Instance
	}
	osName := txt["os"]
	if osName == "" {
		osName = "unknown"
	}

	return PeerInfo{
		DeviceID:    id,
		DeviceName:  name,
		OS:          osName,
		IP:          ipStr,
		Port:        entry.Port,
		Addr:        net.JoinHostPort(ipStr, fmt.Sprintf("%d", entry.Port)),
		Fingerprint: txt["fp"],
		GroupHash:   peerGH,
		JoinHash:    peerJH,
		IsSameGroup: sameGroup,
		LastSeen:    time.Now().Unix(),
	}, true
}

func selectPeerIPv4(addrs []net.IP, localIP net.IP) string {
	return selectPeerIPv4WithCandidates(addrs, localIP, nil)
}

func selectPeerIPv4WithCandidates(addrs []net.IP, localIP net.IP, candidates []IfaceCandidate) string {
	var local4 net.IP
	if localIP != nil {
		local4 = localIP.To4()
	}

	var firstValidIP []net.IP
	for _, ip := range addrs {
		if ip == nil {
			continue
		}
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
			continue
		}
		firstValidIP = append(firstValidIP, ip4)
	}

	// Pass 1: exact subnet match using real netmasks (supports /16, /20, /22, /23, /24, etc.).
	if len(candidates) > 0 {
		for _, ip4 := range firstValidIP {
			if IPInCandidatesSubnet(ip4, candidates) {
				return ip4.String()
			}
		}
	}

	// Pass 2: /24 fallback match against preferred localIP.
	if local4 != nil {
		for _, ip4 := range firstValidIP {
			if ip4[0] == local4[0] && ip4[1] == local4[1] && ip4[2] == local4[2] {
				return ip4.String()
			}
		}
	}

	// Pass 3: prefer private LAN addresses, then first valid IPv4.
	var firstPrivate, firstValid string
	for _, ip4 := range firstValidIP {
		s := ip4.String()
		if firstPrivate == "" && isPrivateLANIP(ip4) {
			firstPrivate = s
		}
		if firstValid == "" {
			firstValid = s
		}
	}
	if firstPrivate != "" {
		return firstPrivate
	}
	return firstValid
}

func parseTXT(records []string) map[string]string {
	m := make(map[string]string, len(records))
	for _, r := range records {
		idx := strings.IndexByte(r, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(r[:idx])
		v := strings.TrimSpace(r[idx+1:])
		m[k] = v
	}
	return m
}

func sanitizeInstance(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "Node"
	}
	s := b.String()
	if len(s) > 20 {
		return s[:20]
	}
	return s
}

func shortID(id string) string {
	clean := strings.ReplaceAll(id, "-", "")
	if len(clean) > 8 {
		return clean[:8]
	}
	return clean
}
