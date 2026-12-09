package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	certFileName = "cert.pem"
	keyFileName  = "key.pem"
	certValidity = 10 * 365 * 24 * time.Hour
)

// TLSIdentity holds the node's self-signed TLS certificate and SHA-256 fingerprint.
type TLSIdentity struct {
	Certificate tls.Certificate
	Fingerprint string
	ShortFP     string
}

// LoadOrCreateIdentity loads cert.pem and key.pem from configDir, or generates
// a new ECDSA P-256 self-signed certificate valid for 10 years.
func LoadOrCreateIdentity(configDir, deviceID string) (*TLSIdentity, error) {
	certPath := filepath.Join(configDir, certFileName)
	keyPath := filepath.Join(configDir, keyFileName)

	if fileExists(certPath) && fileExists(keyPath) {
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err == nil && len(cert.Certificate) > 0 {
			fp := FingerprintDER(cert.Certificate[0])
			return &TLSIdentity{
				Certificate: cert,
				Fingerprint: fp,
				ShortFP:     shortFingerprint(fp),
			}, nil
		}
	}

	if err := generateSelfSignedCert(certPath, keyPath, deviceID); err != nil {
		return nil, fmt.Errorf("generate self-signed cert: %w", err)
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load generated cert: %w", err)
	}
	if len(cert.Certificate) == 0 {
		return nil, errors.New("loaded certificate chain is empty")
	}

	fp := FingerprintDER(cert.Certificate[0])
	return &TLSIdentity{
		Certificate: cert,
		Fingerprint: fp,
		ShortFP:     shortFingerprint(fp),
	}, nil
}

// ServerTLSConfig returns a TLS configuration for the P2P HTTPS server.
func (id *TLSIdentity) ServerTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{id.Certificate},
		MinVersion:   tls.VersionTLS12,
	}
}

// ClientTLSConfig returns a TLS configuration for P2P HTTPS requests.
// Self-signed peer certificates are accepted at the transport layer and their
// SHA-256 fingerprint is captured via onPeerCert for display/verification.
func ClientTLSConfig(onPeerCert func(fp string)) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // Self-signed LAN peers verified by SHA-256 fingerprint
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("peer presented no TLS certificate")
			}
			if onPeerCert != nil {
				onPeerCert(FingerprintDER(rawCerts[0]))
			}
			return nil
		},
	}
}

// FingerprintDER formats the SHA-256 digest of a DER-encoded X.509 certificate
// as colon-separated uppercase hexadecimal bytes.
func FingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

func shortFingerprint(fp string) string {
	clean := strings.ReplaceAll(fp, ":", "")
	if len(clean) > 16 {
		return clean[:16]
	}
	return clean
}

func generateSelfSignedCert(certPath, keyPath, deviceID string) error {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serialNumber, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return err
	}

	now := time.Now().Add(-1 * time.Hour)
	tmpl := x509.Certificate{
		SerialNumber: serialNumber,
		Subject: pkix.Name{
			CommonName:   "LANBridge-" + deviceID,
			Organization: []string{"LANBridge"},
		},
		NotBefore:             now,
		NotAfter:              now.Add(certValidity),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return err
	}

	certOut, err := os.OpenFile(certPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer certOut.Close()
	if err := pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: derBytes}); err != nil {
		return err
	}

	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return err
	}
	keyOut, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer keyOut.Close()
	return pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
