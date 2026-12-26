package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"lanbridge/internal/config"
	"lanbridge/internal/transfer"
	"lanbridge/internal/tray"
)

func TestFormatNotifyTime(t *testing.T) {
	const ts int64 = 1766587350 // fixed unix timestamp
	want := time.Unix(ts, 0).Local().Format("2006-01-02 15:04:05")
	if got := formatNotifyTime(ts); got != want {
		t.Fatalf("formatNotifyTime(%d) = %q, want %q", ts, got, want)
	}

	fallback := formatNotifyTime(0)
	re := regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)
	if !re.MatchString(fallback) {
		t.Fatalf("formatNotifyTime(0) = %q, want YYYY-MM-DD HH:MM:SS", fallback)
	}
}

func TestFormatIncomingNotification(t *testing.T) {
	const ts int64 = 1766587350
	wantTime := time.Unix(ts, 0).Local().Format("2006-01-02 15:04:05")

	t.Run("single file", func(t *testing.T) {
		title, body := formatIncomingNotification(transfer.IncomingTransferEvent{
			SenderName:   "Alice-PC",
			AutoAccepted: false,
			StartedAt:    ts,
			FileCount:    1,
			TotalSize:    2048,
			Files: []transfer.IncomingFileSummary{
				{RelativePath: "docs/report.pdf", Size: 2048},
			},
		})
		if title != "LANBridge · 收到文件传输请求" {
			t.Fatalf("unexpected title: %q", title)
		}
		for _, sub := range []string{"Alice-PC", "report.pdf", "2.0 KB", "发送时间 " + wantTime} {
			if !strings.Contains(body, sub) {
				t.Fatalf("body %q missing %q", body, sub)
			}
		}
	})

	t.Run("multiple files auto accepted", func(t *testing.T) {
		title, body := formatIncomingNotification(transfer.IncomingTransferEvent{
			SenderName:   "Bob-Mac",
			AutoAccepted: true,
			StartedAt:    ts,
			FileCount:    3,
			TotalSize:    1024 * 1024,
			Files: []transfer.IncomingFileSummary{
				{RelativePath: "photos/a.png", Size: 512},
			},
		})
		if title != "LANBridge · 正在自动接收文件" {
			t.Fatalf("unexpected title: %q", title)
		}
		for _, sub := range []string{"Bob-Mac", "a.png 等 3 个文件", "1.0 MB", "发送时间 " + wantTime} {
			if !strings.Contains(body, sub) {
				t.Fatalf("body %q missing %q", body, sub)
			}
		}
	})
}

func TestFormatCompletedNotification(t *testing.T) {
	const ts int64 = 1766587350
	wantTime := time.Unix(ts, 0).Local().Format("2006-01-02 15:04:05")

	t.Run("single file", func(t *testing.T) {
		title, body := formatCompletedNotification(transfer.ProgressEvent{
			SenderName: "Alice-PC",
			FileName:   "report.pdf",
			FileCount:  1,
			TotalBytes: 2048,
			StartedAt:  ts,
		})
		if title != "LANBridge · 文件接收完成" {
			t.Fatalf("unexpected title: %q", title)
		}
		for _, sub := range []string{"Alice-PC", "report.pdf", "2.0 KB", "发送时间 " + wantTime} {
			if !strings.Contains(body, sub) {
				t.Fatalf("body %q missing %q", body, sub)
			}
		}
	})

	t.Run("multiple files", func(t *testing.T) {
		title, body := formatCompletedNotification(transfer.ProgressEvent{
			SenderName: "Bob-Mac",
			FileName:   "a.png",
			FileCount:  3,
			TotalBytes: 1024 * 1024,
			StartedAt:  ts,
		})
		if title != "LANBridge · 文件接收完成" {
			t.Fatalf("unexpected title: %q", title)
		}
		for _, sub := range []string{"Bob-Mac", "a.png 等 3 个文件", "1.0 MB", "发送时间 " + wantTime} {
			if !strings.Contains(body, sub) {
				t.Fatalf("body %q missing %q", body, sub)
			}
		}
	})
}

func TestPopupGuards(t *testing.T) {
	// nil ctx should safely no-op.
	a := NewApp()
	a.bringWindowToFront()
	a.handleIncomingPopup()

	// shuttingDown should safely no-op.
	a.shuttingDown = true
	a.bringWindowToFront()

	// AutoPopup == false should safely no-op without calling runtime.
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(filepath.Join(t.TempDir(), "cfg"))
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.AutoPopup = false
	cfg.SaveDir = t.TempDir()
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	a2 := &App{cfgMgr: cfgMgr}
	a2.handleIncomingPopup()
}

func TestBeforeCloseAndQuitGuards(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfgMgr, err := config.NewManagerInDir(filepath.Join(t.TempDir(), "cfg"))
	if err != nil {
		t.Fatalf("NewManagerInDir failed: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.SaveDir = t.TempDir()
	cfg.CloseToTray = true
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Without an active tray manager, closing must NOT hide into nowhere.
	a := &App{cfgMgr: cfgMgr}
	if a.shouldHideOnClose() {
		t.Fatal("expected shouldHideOnClose=false when trayMgr is nil")
	}
	if a.beforeClose(nil) {
		t.Fatal("expected beforeClose=false when trayMgr is nil")
	}

	// With CloseToTray=true and tray not started (Available=false), must allow close.
	a.trayMgr = tray.New(false, tray.Callbacks{})
	if a.shouldHideOnClose() {
		t.Fatal("expected shouldHideOnClose=false when tray is unavailable")
	}
	if a.beforeClose(nil) {
		t.Fatal("expected beforeClose=false when tray is unavailable")
	}

	// With CloseToTray=false, must allow close even if forceQuit is false.
	cfg.CloseToTray = false
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save(CloseToTray=false) failed: %v", err)
	}
	if a.shouldHideOnClose() {
		t.Fatal("expected shouldHideOnClose=false when CloseToTray=false")
	}
	if a.beforeClose(nil) {
		t.Fatal("expected beforeClose=false when CloseToTray=false")
	}

	// With forceQuit=true, must allow close even when CloseToTray=true.
	cfg.CloseToTray = true
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("Save(CloseToTray=true) failed: %v", err)
	}
	a.forceQuit.Store(true)
	if a.shouldHideOnClose() {
		t.Fatal("expected shouldHideOnClose=false when forceQuit=true")
	}
	if a.beforeClose(nil) {
		t.Fatal("expected beforeClose=false when forceQuit=true")
	}
}
