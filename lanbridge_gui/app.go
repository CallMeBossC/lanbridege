package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"lanbridge/internal/config"
	lcrypto "lanbridge/internal/crypto"
	"lanbridge/internal/discovery"
	"lanbridge/internal/transfer"
)

// LocalInfo provides local node metadata for the GUI sidebar card.
type LocalInfo struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	OS          string `json:"os"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint"`
}

// FilePreview describes a selected or dropped file/folder for the pending queue.
type FilePreview struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"is_dir"`
}

// App is the Wails bridge struct whose exported methods are bound to the frontend.
type App struct {
	ctx      context.Context
	cfgMgr   *config.Manager
	identity *lcrypto.TLSIdentity
	disc     *discovery.Service
	xferMgr  *transfer.Manager
	server   *transfer.Server
	client   *transfer.Client
}

// NewApp creates an uninitialized App instance.
func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	// Register native OS file drop handler
	runtime.OnFileDrop(ctx, func(_ int, _ int, paths []string) {
		if len(paths) > 0 {
			runtime.EventsEmit(ctx, "files:dropped", paths)
		}
	})

	cfgMgr, err := config.NewManager()
	if err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("初始化配置失败: %v", err),
		})
		return
	}
	a.cfgMgr = cfgMgr
	cfg := cfgMgr.Get()

	identity, err := lcrypto.LoadOrCreateIdentity(cfgMgr.Dir(), cfg.DeviceID)
	if err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("初始化 TLS 证书失败: %v", err),
		})
		return
	}
	a.identity = identity

	a.xferMgr = transfer.NewManager(&wailsEventSink{ctx: ctx})

	a.disc = discovery.NewService(
		cfg.DeviceID,
		cfg.DeviceName,
		cfg.Port,
		identity.ShortFP,
		cfg.PreferredIface,
		func(peers []discovery.PeerInfo) {
			runtime.EventsEmit(ctx, "peers:updated", peers)
		},
	)
	if err := a.disc.Start(); err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("启动 mDNS 服务发现失败: %v", err),
		})
	}

	a.server = transfer.NewServer(a.xferMgr, a.cfgMgr, a.identity, a.disc)
	if err := a.server.Start(cfg.Port); err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("启动 HTTPS 接收服务失败 (端口 %d): %v", cfg.Port, err),
		})
	}

	a.client = transfer.NewClient(a.xferMgr, a.cfgMgr, a.identity)
}

func (a *App) shutdown(_ context.Context) {
	if a.disc != nil {
		a.disc.Stop()
	}
	if a.server != nil {
		a.server.Stop()
	}
	if a.xferMgr != nil {
		a.xferMgr.Stop()
	}
}

// GetConfig returns the current application configuration.
func (a *App) GetConfig() config.AppConfig {
	if a.cfgMgr == nil {
		return config.AppConfig{}
	}
	return a.cfgMgr.Get()
}

// SaveConfig persists updated configuration and hot-reloads mDNS/server if needed.
func (a *App) SaveConfig(cfg config.AppConfig) error {
	if a.cfgMgr == nil {
		return fmt.Errorf("config manager not initialized")
	}
	old := a.cfgMgr.Get()
	if err := a.cfgMgr.Save(cfg); err != nil {
		return err
	}
	updated := a.cfgMgr.Get()

	if a.disc != nil && (old.DeviceName != updated.DeviceName || old.Port != updated.Port || old.PreferredIface != updated.PreferredIface) {
		if err := a.disc.UpdateConfig(updated.DeviceName, updated.Port, updated.PreferredIface); err != nil {
			return err
		}
	}

	if a.server != nil && old.Port != updated.Port {
		a.server.Stop()
		if err := a.server.Start(updated.Port); err != nil {
			return err
		}
	}
	return nil
}

// GetNetworkInterfaces returns available physical IPv4 network interfaces.
func (a *App) GetNetworkInterfaces() []string {
	return discovery.ListPhysicalInterfaces()
}

// GetLocalInfo returns local node information for the sidebar header card.
func (a *App) GetLocalInfo() LocalInfo {
	cfg := a.GetConfig()
	ipStr := "127.0.0.1"
	if cand, err := discovery.SelectBestInterface(cfg.PreferredIface); err == nil {
		ipStr = cand.IPv4.String()
	}
	fp := ""
	if a.identity != nil {
		fp = a.identity.ShortFP
	}
	return LocalInfo{
		DeviceID:    cfg.DeviceID,
		DeviceName:  cfg.DeviceName,
		OS:          goruntime.GOOS,
		IP:          ipStr,
		Port:        cfg.Port,
		Fingerprint: fp,
	}
}

// GetPeers returns the currently discovered LAN peers.
func (a *App) GetPeers() []discovery.PeerInfo {
	if a.disc == nil {
		return nil
	}
	return a.disc.GetPeers()
}

// AddManualPeer adds a peer by IP:Port for networks where multicast is isolated.
func (a *App) AddManualPeer(addr string) (discovery.PeerInfo, error) {
	if a.disc == nil {
		return discovery.PeerInfo{}, fmt.Errorf("discovery service not initialized")
	}
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return discovery.PeerInfo{}, fmt.Errorf("请输入有效的 IP:端口")
	}
	return a.disc.AddManualPeer(trimmed, ""), nil
}

// SelectFiles opens the native multi-file selection dialog.
func (a *App) SelectFiles() ([]string, error) {
	return runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择要发送的文件",
	})
}

// SelectFolder opens the native directory selection dialog.
func (a *App) SelectFolder() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择要发送的文件夹",
	})
}

// SelectSaveDir opens the native directory selection dialog for default SaveDir.
func (a *App) SelectSaveDir() (string, error) {
	defaultDir := ""
	if a.cfgMgr != nil {
		defaultDir = a.cfgMgr.Get().SaveDir
	}
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            "选择默认保存目录",
		DefaultDirectory: defaultDir,
	})
}

// StatPaths returns metadata previews for selected or dropped paths.
func (a *App) StatPaths(paths []string) []FilePreview {
	out := make([]FilePreview, 0, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		out = append(out, FilePreview{
			Path:  p,
			Name:  filepath.Base(p),
			Size:  info.Size(),
			IsDir: info.IsDir(),
		})
	}
	return out
}

// SendFiles sends selected files/folders to targetAddr (IP:Port) and returns sessionID.
func (a *App) SendFiles(targetAddr string, paths []string) (string, error) {
	if a.client == nil {
		return "", fmt.Errorf("transfer client not initialized")
	}
	return a.client.SendFiles(targetAddr, paths)
}

// RespondIncoming accepts or rejects an incoming transfer request.
func (a *App) RespondIncoming(sessionID string, accept bool) error {
	if a.xferMgr == nil {
		return fmt.Errorf("transfer manager not initialized")
	}
	return a.xferMgr.RespondIncoming(sessionID, accept)
}

// CancelTransfer cancels an active send or receive transfer session.
func (a *App) CancelTransfer(sessionID string) error {
	if a.xferMgr == nil {
		return fmt.Errorf("transfer manager not initialized")
	}
	return a.xferMgr.CancelTransfer(sessionID)
}

// OpenSaveFolder opens the OS file manager at the saved file's directory.
func (a *App) OpenSaveFolder(filePath string) error {
	target := filePath
	if target == "" && a.cfgMgr != nil {
		target = a.cfgMgr.Get().SaveDir
	}
	if target == "" {
		return fmt.Errorf("invalid path")
	}

	dir := target
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		dir = filepath.Dir(target)
	}

	switch goruntime.GOOS {
	case "windows":
		if _, err := os.Stat(target); err == nil {
			return exec.Command("explorer", "/select,", target).Start()
		}
		return exec.Command("explorer", dir).Start()
	case "darwin":
		if _, err := os.Stat(target); err == nil {
			return exec.Command("open", "-R", target).Start()
		}
		return exec.Command("open", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}

type wailsEventSink struct {
	ctx context.Context
}

func (s *wailsEventSink) OnIncoming(ev transfer.IncomingTransferEvent) {
	runtime.EventsEmit(s.ctx, "transfer:incoming", ev)
}

func (s *wailsEventSink) OnProgress(ev transfer.ProgressEvent) {
	runtime.EventsEmit(s.ctx, "transfer:progress", ev)
}

func (s *wailsEventSink) OnError(ev transfer.ErrorEvent) {
	runtime.EventsEmit(s.ctx, "transfer:error", ev)
}
