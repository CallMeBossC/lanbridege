package discovery

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

const (
	MDNSService     = "_lanbridge._tcp"
	MDNSDomain      = "local."
	scanInterval    = 8 * time.Second
	scanTimeout     = 3 * time.Second
	peerExpireAfter = 25 * time.Second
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
	LastSeen    int64  `json:"last_seen"`
	Manual      bool   `json:"manual"`
}

// Service manages mDNS registration, periodic scanning, and the thread-safe peer table.
type Service struct {
	mu       sync.RWMutex
	peers    map[string]PeerInfo
	server   *zeroconf.Server
	cancel   context.CancelFunc
	onChange func([]PeerInfo)

	deviceID       string
	deviceName     string
	port           int
	fpPrefix       string
	preferredIface string
}

// NewService creates a new mDNS discovery service.
func NewService(deviceID, deviceName string, port int, fpPrefix, preferredIface string, onChange func([]PeerInfo)) *Service {
	return &Service{
		peers:          make(map[string]PeerInfo),
		onChange:       onChange,
		deviceID:       deviceID,
		deviceName:     deviceName,
		port:           port,
		fpPrefix:       fpPrefix,
		preferredIface: preferredIface,
	}
}

// Start registers this node over mDNS and begins periodic LAN discovery.
func (s *Service) Start() error {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}

	ifaces := SelectedInterfaces(s.preferredIface)
	txt := []string{
		"id=" + s.deviceID,
		"os=" + runtime.GOOS,
		"name=" + s.deviceName,
		"fp=" + s.fpPrefix,
	}
	instance := fmt.Sprintf("LANBridge-%s-%s", sanitizeInstance(s.deviceName), shortID(s.deviceID))

	srv, err := zeroconf.Register(instance, MDNSService, MDNSDomain, s.port, txt, ifaces)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("register mdns: %w", err)
	}
	s.server = srv

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()

	go s.loop(ctx)
	return nil
}

// UpdateConfig updates advertised metadata and restarts mDNS registration.
func (s *Service) UpdateConfig(deviceName string, port int, preferredIface string) error {
	s.mu.Lock()
	s.deviceName = deviceName
	s.port = port
	s.preferredIface = preferredIface
	s.mu.Unlock()
	return s.Start()
}

// Stop shuts down mDNS registration and background scanning.
func (s *Service) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
	s.mu.Unlock()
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
	s.mu.Unlock()

	if s.onChange != nil {
		s.onChange(list)
	}
	return peer
}

func (s *Service) loop(ctx context.Context) {
	s.scanOnce(ctx)
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.scanOnce(ctx)
			s.pruneExpired()
		}
	}
}

func (s *Service) scanOnce(parent context.Context) {
	s.mu.RLock()
	ifaces := SelectedInterfaces(s.preferredIface)
	selfID := s.deviceID
	s.mu.RUnlock()

	var opts []zeroconf.ClientOption
	if len(ifaces) > 0 {
		opts = append(opts, zeroconf.SelectIfaces(ifaces))
	}
	resolver, err := zeroconf.NewResolver(opts...)
	if err != nil {
		return
	}

	entries := make(chan *zeroconf.ServiceEntry, 16)
	scanCtx, cancel := context.WithTimeout(parent, scanTimeout)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for entry := range entries {
			if entry == nil {
				continue
			}
			peer, ok := parseEntry(entry, selfID)
			if !ok {
				continue
			}
			s.upsertPeer(peer)
		}
	}()

	_ = resolver.Browse(scanCtx, MDNSService, MDNSDomain, entries)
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
		prev.Fingerprint != peer.Fingerprint
	s.peers[peer.DeviceID] = peer
	var list []PeerInfo
	if changed {
		list = s.snapshotLocked()
	}
	s.mu.Unlock()

	if changed && s.onChange != nil {
		s.onChange(list)
	}
}

func (s *Service) pruneExpired() {
	cutoff := time.Now().Add(-peerExpireAfter).Unix()
	s.mu.Lock()
	changed := false
	for id, p := range s.peers {
		if p.Manual {
			continue
		}
		if p.LastSeen < cutoff {
			delete(s.peers, id)
			changed = true
		}
	}
	var list []PeerInfo
	if changed {
		list = s.snapshotLocked()
	}
	s.mu.Unlock()

	if changed && s.onChange != nil {
		s.onChange(list)
	}
}

func (s *Service) snapshotLocked() []PeerInfo {
	out := make([]PeerInfo, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeviceName != out[j].DeviceName {
			return out[i].DeviceName < out[j].DeviceName
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}

func parseEntry(entry *zeroconf.ServiceEntry, selfID string) (PeerInfo, bool) {
	txt := parseTXT(entry.Text)
	id := txt["id"]
	if id == "" || id == selfID {
		return PeerInfo{}, false
	}

	var ipStr string
	for _, ip := range entry.AddrIPv4 {
		if ip != nil && !ip.IsLoopback() {
			ipStr = ip.String()
			break
		}
	}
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
		LastSeen:    time.Now().Unix(),
	}, true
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
