package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGroupAndJoinHashes(t *testing.T) {
	if got := GroupHash(""); got != "" {
		t.Fatalf("expected empty GroupHash for empty input, got %q", got)
	}
	if got := JoinHash("   "); got != "" {
		t.Fatalf("expected empty JoinHash for whitespace input, got %q", got)
	}

	g1 := GroupHash("550e8400-e29b-41d4-a716-446655440000")
	g2 := GroupHash("  550e8400-e29b-41d4-a716-446655440000  ")
	if g1 != g2 || len(g1) != 12 {
		t.Fatalf("unexpected GroupHash: %q vs %q", g1, g2)
	}
	if matched, _ := regexp.MatchString("^[0-9a-f]{12}$", g1); !matched {
		t.Fatalf("expected 12 lowercase hex chars, got %q", g1)
	}

	j1 := JoinHash("lb-abcd-efgh")
	j2 := JoinHash("  LB-ABCD-EFGH ")
	if j1 != j2 || len(j1) != 12 {
		t.Fatalf("expected JoinHash case-insensitive & trimmed: %q vs %q", j1, j2)
	}
	if GroupHash("LB-ABCD-EFGH") == j1 {
		t.Fatalf("GroupHash and JoinHash must use distinct domains")
	}
	if strings.Contains(j1, "ABCD") || strings.Contains(j1, "abcd") {
		t.Fatalf("JoinHash should not leak raw code: %q", j1)
	}
}

func TestGenerateJoinCode(t *testing.T) {
	re := regexp.MustCompile(`^LB-[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{4}-[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{4}$`)
	seen := make(map[string]bool)
	for i := 0; i < 20; i++ {
		code, err := GenerateJoinCode()
		if err != nil {
			t.Fatalf("GenerateJoinCode failed: %v", err)
		}
		if !re.MatchString(code) {
			t.Fatalf("unexpected format %q", code)
		}
		if seen[code] {
			t.Fatalf("duplicate join code generated: %q", code)
		}
		seen[code] = true
	}
}

func TestManagerGroupIDPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	mgr, err := NewManagerInDir(dir)
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}

	cfg := mgr.Get()
	cfg.GroupID = "  550e8400-e29b-41d4-a716-446655440000  "
	if err := mgr.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if got := mgr.Get().GroupID; got != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("expected trimmed GroupID in memory, got %q", got)
	}

	mgr2, err := NewManagerInDir(dir)
	if err != nil {
		t.Fatalf("reload NewManagerInDir failed: %v", err)
	}
	if got := mgr2.Get().GroupID; got != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("expected persisted GroupID %q, got %q", "550e8400-e29b-41d4-a716-446655440000", got)
	}
}

func TestAutoPopupDefaultAndMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Newly initialized config defaults AutoPopup to true.
	newDir := t.TempDir()
	mgr, err := NewManagerInDir(newDir)
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	if !mgr.Get().AutoPopup {
		t.Fatalf("expected new config AutoPopup=true, got false")
	}

	// Legacy config lacking "auto_popup" migrates to AutoPopup=true.
	legacyDir := t.TempDir()
	legacyJSON := `{
  "device_id": "legacy-id",
  "device_name": "Legacy-PC",
  "port": 53317,
  "save_dir": "` + filepath.ToSlash(t.TempDir()) + `",
  "auto_accept": false,
  "speed_limit_mb": 0
}`
	if err := os.WriteFile(filepath.Join(legacyDir, ConfigFileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy config failed: %v", err)
	}
	legacyMgr, err := NewManagerInDir(legacyDir)
	if err != nil {
		t.Fatalf("NewManagerInDir(legacy) failed: %v", err)
	}
	if !legacyMgr.Get().AutoPopup {
		t.Fatalf("expected migrated legacy config AutoPopup=true, got false")
	}

	// Explicit AutoPopup=false persists across reload.
	cfg := legacyMgr.Get()
	cfg.AutoPopup = false
	if err := legacyMgr.Save(cfg); err != nil {
		t.Fatalf("Save(AutoPopup=false) failed: %v", err)
	}
	reloaded, err := NewManagerInDir(legacyDir)
	if err != nil {
		t.Fatalf("reload legacyMgr failed: %v", err)
	}
	if reloaded.Get().AutoPopup {
		t.Fatalf("expected persisted AutoPopup=false, got true")
	}
}

func TestCloseToTrayDefaultAndMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Newly initialized config defaults CloseToTray to true.
	newDir := t.TempDir()
	mgr, err := NewManagerInDir(newDir)
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	if !mgr.Get().CloseToTray {
		t.Fatalf("expected new config CloseToTray=true, got false")
	}

	// Legacy config lacking "close_to_tray" migrates to CloseToTray=true.
	legacyDir := t.TempDir()
	legacyJSON := `{
  "device_id": "legacy-id",
  "device_name": "Legacy-PC",
  "port": 53317,
  "save_dir": "` + filepath.ToSlash(t.TempDir()) + `",
  "auto_accept": false,
  "auto_popup": true,
  "speed_limit_mb": 0
}`
	if err := os.WriteFile(filepath.Join(legacyDir, ConfigFileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy config failed: %v", err)
	}
	legacyMgr, err := NewManagerInDir(legacyDir)
	if err != nil {
		t.Fatalf("NewManagerInDir(legacy) failed: %v", err)
	}
	if !legacyMgr.Get().CloseToTray {
		t.Fatalf("expected migrated legacy config CloseToTray=true, got false")
	}

	// Explicit CloseToTray=false persists across reload.
	cfg := legacyMgr.Get()
	cfg.CloseToTray = false
	if err := legacyMgr.Save(cfg); err != nil {
		t.Fatalf("Save(CloseToTray=false) failed: %v", err)
	}
	reloaded, err := NewManagerInDir(legacyDir)
	if err != nil {
		t.Fatalf("reload legacyMgr failed: %v", err)
	}
	if reloaded.Get().CloseToTray {
		t.Fatalf("expected persisted CloseToTray=false, got true")
	}
}
