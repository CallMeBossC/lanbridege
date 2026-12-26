package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"
)

const (
	AppDirName     = "LANBridge"
	ConfigFileName = "config.json"
	DefaultPort    = 53317
)

// AppConfig holds all persistent application settings.
type AppConfig struct {
	DeviceID          string `json:"device_id"`
	DeviceName        string `json:"device_name"`
	Port              int    `json:"port"`
	SaveDir           string `json:"save_dir"`
	AutoAccept        bool   `json:"auto_accept"`
	AutoPopup         bool   `json:"auto_popup"`
	CloseToTray       bool   `json:"close_to_tray"`
	AutoSyncClipboard bool   `json:"auto_sync_clipboard"`
	SpeedLimitMB      int    `json:"speed_limit_mb"`
	PreferredIface    string `json:"preferred_iface"`
	GroupID           string `json:"group_id"`
}

const joinCodeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

// GroupHash returns a domain-separated 12-char lowercase hex SHA-256 prefix
// for the trimmed group ID, or "" when group ID is empty.
func GroupHash(groupID string) string {
	trimmed := strings.TrimSpace(groupID)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("lanbridge-group-v1:" + trimmed))
	return hex.EncodeToString(sum[:6])
}

// NormalizeJoinCode trims and uppercases a temporary group join code.
func NormalizeJoinCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// JoinHash returns a domain-separated 12-char lowercase hex SHA-256 prefix
// for the normalized join code, or "" when empty.
func JoinHash(code string) string {
	norm := NormalizeJoinCode(code)
	if norm == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("lanbridge-join-v1:" + norm))
	return hex.EncodeToString(sum[:6])
}

// GenerateJoinCode creates a random high-entropy join code formatted as LB-XXXX-XXXX.
func GenerateJoinCode() (string, error) {
	buf := make([]byte, 8)
	max := big.NewInt(int64(len(joinCodeAlphabet)))
	for i := range buf {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		buf[i] = joinCodeAlphabet[n.Int64()]
	}
	return "LB-" + string(buf[:4]) + "-" + string(buf[4:]), nil
}

// Manager provides thread-safe access to AppConfig persistence.
type Manager struct {
	mu         sync.RWMutex
	configDir  string
	configPath string
	cfg        AppConfig
}

// ConfigDir returns the application configuration directory path.
// Windows: %APPDATA%/LANBridge, Linux/macOS: ~/.config/LANBridge.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, AppDirName), nil
}

// DefaultSaveDir returns the default download directory ~/Downloads/LANBridge.
func DefaultSaveDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", AppDirName)
	}
	return filepath.Join(home, "Downloads", AppDirName)
}

// NewManager initializes the config manager, loading or creating config.json.
func NewManager() (*Manager, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return NewManagerInDir(dir)
}

// NewManagerInDir initializes the config manager in a specified directory.
func NewManagerInDir(dir string) (*Manager, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	m := &Manager{
		configDir:  dir,
		configPath: filepath.Join(dir, ConfigFileName),
	}

	if err := m.loadOrCreate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Dir returns the configuration directory path.
func (m *Manager) Dir() string {
	return m.configDir
}

// Get returns a copy of the current configuration.
func (m *Manager) Get() AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// Save validates, persists, and updates the active configuration.
func (m *Manager) Save(cfg AppConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.DeviceID == "" {
		cfg.DeviceID = m.cfg.DeviceID
		if cfg.DeviceID == "" {
			cfg.DeviceID = uuid.NewString()
		}
	}
	if cfg.DeviceName == "" {
		cfg.DeviceName = defaultDeviceName()
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = DefaultPort
	}
	if cfg.SaveDir == "" {
		cfg.SaveDir = DefaultSaveDir()
	}
	if cfg.SpeedLimitMB < 0 {
		cfg.SpeedLimitMB = 0
	}
	cfg.GroupID = strings.TrimSpace(cfg.GroupID)

	if err := os.MkdirAll(cfg.SaveDir, 0o755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.configPath, data, 0o600); err != nil {
		return err
	}

	m.cfg = cfg
	return nil
}

func (m *Manager) loadOrCreate() error {
	data, err := os.ReadFile(m.configPath)
	if err == nil {
		var cfg AppConfig
		if jerr := json.Unmarshal(data, &cfg); jerr == nil {
			changed := false
			var raw map[string]json.RawMessage
			if rerr := json.Unmarshal(data, &raw); rerr == nil {
				if _, exists := raw["auto_popup"]; !exists {
					cfg.AutoPopup = true
					changed = true
				}
				if _, exists := raw["close_to_tray"]; !exists {
					cfg.CloseToTray = true
					changed = true
				}
			}
			if cfg.DeviceID == "" {
				cfg.DeviceID = uuid.NewString()
				changed = true
			}
			if cfg.DeviceName == "" {
				cfg.DeviceName = defaultDeviceName()
				changed = true
			}
			if cfg.Port <= 0 || cfg.Port > 65535 {
				cfg.Port = DefaultPort
				changed = true
			}
			if cfg.SaveDir == "" {
				cfg.SaveDir = DefaultSaveDir()
				changed = true
			}
			if cfg.SpeedLimitMB < 0 {
				cfg.SpeedLimitMB = 0
				changed = true
			}
			if trimmed := strings.TrimSpace(cfg.GroupID); trimmed != cfg.GroupID {
				cfg.GroupID = trimmed
				changed = true
			}
			_ = os.MkdirAll(cfg.SaveDir, 0o755)
			m.cfg = cfg
			if changed {
				return m.Save(cfg)
			}
			return nil
		}
	}

	def := AppConfig{
		DeviceID:       uuid.NewString(),
		DeviceName:     defaultDeviceName(),
		Port:           DefaultPort,
		SaveDir:        DefaultSaveDir(),
		AutoAccept:     false,
		AutoPopup:      true,
		CloseToTray:    true,
		SpeedLimitMB:   0,
		PreferredIface: "",
	}
	return m.Save(def)
}

func defaultDeviceName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "LANBridge-Device"
	}
	return host
}
