package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net"
	"runtime"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	UDPBeaconPort      = 53318
	udpMulticastGroup  = "239.255.83.17"
	udpBeaconMagic     = "lanbridge-v1"
	beaconTypeAnnounce = "announce"
	beaconTypeProbe    = "probe"
	beaconTypeBye      = "bye"
)

var (
	udpLimitedBroadcastIP = net.IPv4(255, 255, 255, 255)
	udpMulticastIP        = net.ParseIP(udpMulticastGroup)
)

type udpBeaconPacket struct {
	Magic       string `json:"m"`
	Type        string `json:"t"`
	DeviceID    string `json:"id"`
	DeviceName  string `json:"name"`
	OS          string `json:"os"`
	Port        int    `json:"port"`
	ReplyPort   int    `json:"rp,omitempty"`
	Fingerprint string `json:"fp,omitempty"`
	GroupHash   string `json:"gh,omitempty"`
	JoinHash    string `json:"jh,omitempty"`
}

type udpBeacon struct {
	svc        *Service
	conn       *net.UDPConn
	pconn      *ipv4.PacketConn
	actualPort int
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	replyWg    sync.WaitGroup
}

func newUDPBeacon(svc *Service) (*udpBeacon, error) {
	svc.mu.RLock()
	listenPort := svc.udpPort
	preferred := svc.preferredIface
	svc.mu.RUnlock()

	lc := net.ListenConfig{
		Control: setReuseSocketOptions,
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", listenPort))
	if err != nil {
		return nil, fmt.Errorf("listen udp4 :%d: %w", listenPort, err)
	}
	udpConn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("unexpected packet conn type %T", pc)
	}

	actualPort := listenPort
	if addr, ok := udpConn.LocalAddr().(*net.UDPAddr); ok && addr != nil && addr.Port > 0 {
		actualPort = addr.Port
	}

	pconn := ipv4.NewPacketConn(udpConn)
	candidates := SelectedCandidates(preferred)
	if udpMulticastIP != nil {
		for _, cand := range candidates {
			if err := pconn.JoinGroup(&cand.Interface, &net.UDPAddr{IP: udpMulticastIP}); err != nil {
				log.Printf("[discovery] udp multicast join failed on %s: %v", cand.Interface.Name, err)
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	b := &udpBeacon{
		svc:        svc,
		conn:       udpConn,
		pconn:      pconn,
		actualPort: actualPort,
		ctx:        ctx,
		cancel:     cancel,
	}
	b.wg.Add(1)
	go b.recvLoop()
	return b, nil
}

func (b *udpBeacon) recvLoop() {
	defer b.wg.Done()
	buf := make([]byte, 4096)

	for {
		n, remoteAddr, err := b.conn.ReadFromUDP(buf)
		if err != nil {
			if b.ctx.Err() != nil {
				return
			}
			continue
		}
		if n <= 0 || remoteAddr == nil || remoteAddr.IP == nil {
			continue
		}

		var pkt udpBeaconPacket
		if err := json.Unmarshal(buf[:n], &pkt); err != nil {
			continue
		}
		if pkt.Magic != udpBeaconMagic || pkt.DeviceID == "" {
			continue
		}

		b.svc.mu.RLock()
		selfID := b.svc.deviceID
		selfGroupHash := b.svc.groupHash
		allowLoopback := b.svc.allowLoopback
		targetPort := b.svc.udpPort
		b.svc.mu.RUnlock()

		if pkt.DeviceID == selfID {
			continue
		}

		remoteIP := remoteAddr.IP.To4()
		if remoteIP == nil {
			continue
		}
		if !allowLoopback && (remoteIP.IsLoopback() || remoteIP.IsLinkLocalUnicast()) {
			continue
		}

		switch pkt.Type {
		case beaconTypeBye:
			b.svc.removePeerByID(pkt.DeviceID)
		case beaconTypeAnnounce, beaconTypeProbe:
			if pkt.Port <= 0 || pkt.Port > 65535 {
				continue
			}
			name := pkt.DeviceName
			if name == "" {
				name = remoteIP.String()
			}
			osName := pkt.OS
			if osName == "" {
				osName = "unknown"
			}
			ipStr := remoteIP.String()
			peer := PeerInfo{
				DeviceID:    pkt.DeviceID,
				DeviceName:  name,
				OS:          osName,
				IP:          ipStr,
				Port:        pkt.Port,
				Addr:        net.JoinHostPort(ipStr, strconv.Itoa(pkt.Port)),
				Fingerprint: pkt.Fingerprint,
				GroupHash:   pkt.GroupHash,
				JoinHash:    pkt.JoinHash,
				IsSameGroup: selfGroupHash != "" && pkt.GroupHash == selfGroupHash,
				LastSeen:    time.Now().Unix(),
			}
			b.svc.upsertPeer(peer)

			if pkt.Type == beaconTypeProbe {
				replyPort := pkt.ReplyPort
				if replyPort <= 0 {
					replyPort = targetPort
				}
				if replyPort > 0 && replyPort <= 65535 {
					ipCopy := make(net.IP, len(remoteIP))
					copy(ipCopy, remoteIP)
					dst := &net.UDPAddr{IP: ipCopy, Port: replyPort}
					b.replyWg.Add(1)
					go func() {
						defer b.replyWg.Done()
						jitter := time.Duration(5+rand.Intn(41)) * time.Millisecond
						t := time.NewTimer(jitter)
						defer t.Stop()
						select {
						case <-b.ctx.Done():
							return
						case <-t.C:
						}
						b.sendUnicastAnnounce(dst)
					}()
				}
			}
		}
	}
}

func (b *udpBeacon) buildPacket(msgType string) ([]byte, int) {
	b.svc.mu.RLock()
	pkt := udpBeaconPacket{
		Magic:       udpBeaconMagic,
		Type:        msgType,
		DeviceID:    b.svc.deviceID,
		DeviceName:  b.svc.deviceName,
		OS:          runtime.GOOS,
		Port:        b.svc.port,
		ReplyPort:   b.actualPort,
		Fingerprint: b.svc.fpPrefix,
		GroupHash:   b.svc.groupHash,
		JoinHash:    b.svc.joinHash,
	}
	targetPort := b.svc.udpPort
	b.svc.mu.RUnlock()

	data, err := json.Marshal(pkt)
	if err != nil {
		return nil, targetPort
	}
	return data, targetPort
}

func (b *udpBeacon) sendUnicastAnnounce(dst *net.UDPAddr) {
	if b.ctx.Err() != nil || dst == nil {
		return
	}
	data, _ := b.buildPacket(beaconTypeAnnounce)
	if len(data) == 0 {
		return
	}
	_, _ = b.conn.WriteToUDP(data, dst)
}

func (b *udpBeacon) broadcastPacket(msgType string) {
	data, targetPort := b.buildPacket(msgType)
	if len(data) == 0 {
		return
	}

	b.svc.mu.RLock()
	testTargets := append([]*net.UDPAddr(nil), b.svc.testBroadcastTargets...)
	preferred := b.svc.preferredIface
	b.svc.mu.RUnlock()

	if len(testTargets) > 0 {
		for _, dst := range testTargets {
			if dst != nil {
				_, _ = b.conn.WriteToUDP(data, dst)
			}
		}
		return
	}

	if targetPort <= 0 {
		targetPort = UDPBeaconPort
	}

	candidates := SelectedCandidates(preferred)
	limitedDst := &net.UDPAddr{IP: udpLimitedBroadcastIP, Port: targetPort}
	mcastDst := &net.UDPAddr{IP: udpMulticastIP, Port: targetPort}

	for _, cand := range candidates {
		// Binding to cand.IPv4 ensures Windows, macOS, and Linux transmit out of this exact physical NIC.
		tx, err := net.ListenUDP("udp4", &net.UDPAddr{IP: cand.IPv4, Port: 0})
		if err != nil {
			continue
		}
		if bcast := BroadcastAddr(cand.IPNet); bcast != nil {
			_, _ = tx.WriteToUDP(data, &net.UDPAddr{IP: bcast, Port: targetPort})
		}
		_, _ = tx.WriteToUDP(data, limitedDst)

		if udpMulticastIP != nil {
			pconn := ipv4.NewPacketConn(tx)
			_ = pconn.SetMulticastInterface(&cand.Interface)
			_ = pconn.SetMulticastTTL(2)
			_, _ = tx.WriteToUDP(data, mcastDst)
		}
		_ = tx.Close()
	}

	// For probes, also send unicast directly to known non-manual peers so Wi-Fi multicast loss cannot drop them.
	if msgType == beaconTypeProbe {
		b.svc.mu.RLock()
		var peerIPs []string
		for _, p := range b.svc.peers {
			if !p.Manual && p.IP != "" {
				peerIPs = append(peerIPs, p.IP)
			}
		}
		b.svc.mu.RUnlock()

		for _, ipStr := range peerIPs {
			ip := net.ParseIP(ipStr).To4()
			if ip == nil {
				continue
			}
			_, _ = b.conn.WriteToUDP(data, &net.UDPAddr{IP: ip, Port: targetPort})
		}
	}
}

func (b *udpBeacon) stop(sendBye bool) {
	if sendBye {
		b.broadcastPacket(beaconTypeBye)
		time.Sleep(40 * time.Millisecond)
		b.broadcastPacket(beaconTypeBye)
	}
	b.cancel()
	_ = b.conn.Close()
	b.wg.Wait()
	b.replyWg.Wait()
}
