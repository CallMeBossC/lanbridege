package discovery

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type pingPayload struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	OS          string `json:"os"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint,omitempty"`
	GroupHash   string `json:"group_hash,omitempty"`
	JoinHash    string `json:"join_hash,omitempty"`
}

func shortCertFP(der []byte) string {
	sum := sha256.Sum256(der)
	s := strings.ToUpper(hex.EncodeToString(sum[:]))
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

func defaultProbePeer(ctx context.Context, peer PeerInfo, selfGroupHash string) (PeerInfo, bool) {
	if peer.IP == "" || peer.Port <= 0 || peer.Port > 65535 {
		return PeerInfo{}, false
	}

	var certShortFP string
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: (&net.Dialer{
			Timeout: verifyProbeTimeout,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec // Self-signed LAN peers verified by certificate fingerprint
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return errors.New("peer presented no TLS certificate")
				}
				certShortFP = shortCertFP(rawCerts[0])
				return nil
			},
		},
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   verifyProbeTimeout,
	}

	addr := net.JoinHostPort(peer.IP, strconv.Itoa(peer.Port))
	url := "https://" + addr + "/api/v1/p2p/ping"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return PeerInfo{}, false
	}

	resp, err := client.Do(req)
	if err != nil {
		return PeerInfo{}, false
	}
	defer resp.Body.Close()

	now := time.Now().Unix()

	if resp.StatusCode == http.StatusOK {
		var p pingPayload
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&p); err != nil {
			return PeerInfo{}, false
		}
		if p.DeviceID == "" {
			return PeerInfo{}, false
		}
		port := p.Port
		if port <= 0 || port > 65535 {
			port = peer.Port
		}
		name := p.DeviceName
		if name == "" {
			name = peer.DeviceName
		}
		osName := p.OS
		if osName == "" {
			osName = peer.OS
		}
		fp := p.Fingerprint
		if fp == "" {
			fp = certShortFP
		}
		return PeerInfo{
			DeviceID:    p.DeviceID,
			DeviceName:  name,
			OS:          osName,
			IP:          peer.IP,
			Port:        port,
			Addr:        net.JoinHostPort(peer.IP, strconv.Itoa(port)),
			Fingerprint: fp,
			GroupHash:   p.GroupHash,
			JoinHash:    p.JoinHash,
			IsSameGroup: selfGroupHash != "" && p.GroupHash == selfGroupHash,
			LastSeen:    now,
		}, true
	}

	// Backward compatibility with v1.0.1-v1.0.3 peers without /api/v1/p2p/ping.
	if resp.StatusCode == http.StatusNotFound {
		if peer.Fingerprint == "" || strings.EqualFold(certShortFP, peer.Fingerprint) {
			peer.LastSeen = now
			return peer, true
		}
		return PeerInfo{}, false
	}

	return PeerInfo{}, false
}
