package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"lanbridge/internal/config"
	lcrypto "lanbridge/internal/crypto"
	"lanbridge/internal/discovery"
	"lanbridge/internal/notify"
	"lanbridge/internal/transfer"
	"lanbridge/internal/tray"
	"lanbridge/internal/updater"
	"lanbridge/internal/version"
)

const (
	inviteTTL         = 10 * time.Minute
	maxInviteFailures = 10
)

// LocalInfo provides local node metadata for the GUI sidebar card.
type LocalInfo struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	OS          string `json:"os"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint"`
	HasGroup    bool   `json:"has_group"`
	GroupHash   string `json:"group_hash"`
	Version     string `json:"version"`
}

// RefreshResult returns updated local node info and freshly discovered peers.
type RefreshResult struct {
	Local LocalInfo            `json:"local"`
	Peers []discovery.PeerInfo `json:"peers"`
}

// InviteStatus describes the currently active temporary 10-minute group join code.
type InviteStatus struct {
	Active    bool   `json:"active"`
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expires_at"`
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
	xferMgr         *transfer.Manager
	history         *transfer.HistoryStore
	clipStore       *transfer.ClipboardStore
	server          *transfer.Server
	client          *transfer.Client
	inviteMu        sync.Mutex
	inviteCode      string
	inviteExpiresAt time.Time
	inviteFailures  int
	inviteTimer     *time.Timer
	clipMu           sync.Mutex
	lastClipText     string
	clipStopCh       chan struct{}
	clipStopOnce     sync.Once
	wailsNotifyReady bool
	popupMu          sync.Mutex
	popupTimer       *time.Timer
	shuttingDown     bool
	trayMgr          *tray.Manager
	forceQuit        atomic.Bool
	trayHintOnce     sync.Once
}

// NewApp creates an uninitialized App instance.
func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	if err := runtime.InitializeNotifications(ctx); err == nil {
		a.wailsNotifyReady = true
		go func() {
			_, _ = runtime.RequestNotificationAuthorization(ctx)
		}()
		runtime.OnNotificationResponse(ctx, func(_ runtime.NotificationResult) {
			a.bringWindowToFront()
		})
	}

	cfgMgr, err := config.NewManager()
	if err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("初始化配置失败: %v", err),
		})
		return
	}
	a.cfgMgr = cfgMgr
	cfg := cfgMgr.Get()

	a.trayMgr = tray.New(cfg.AutoAccept, tray.Callbacks{
		OnShowWindow: a.ShowWindow,
		OnHideWindow: a.HideToTray,
		OnOpenSaveDir: func() {
			_ = a.OpenSaveFolder("")
		},
		OnRefreshNetwork: func() {
			res, err := a.RefreshNetwork()
			if err == nil && a.ctx != nil {
				runtime.EventsEmit(a.ctx, "network:changed", res.Local)
				runtime.EventsEmit(a.ctx, "peers:updated", res.Peers)
			}
		},
		OnToggleAutoAccept: func(enabled bool) {
			if a.cfgMgr == nil {
				return
			}
			cur := a.cfgMgr.Get()
			cur.AutoAccept = enabled
			if err := a.SaveConfig(cur); err != nil {
				return
			}
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "config:updated", a.GetConfig())
			}
		},
		OnQuit: a.RequestQuit,
	})
	a.trayMgr.Start()

	identity, err := lcrypto.LoadOrCreateIdentity(cfgMgr.Dir(), cfg.DeviceID)
	if err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("初始化 TLS 证书失败: %v", err),
		})
		return
	}
	a.identity = identity

	a.xferMgr = transfer.NewManager(&wailsEventSink{
		ctx:      ctx,
		notifyFn: a.sendSystemNotification,
		popupFn:  a.handleIncomingPopup,
	})
	if history, err := transfer.NewHistoryStore(cfgMgr.Dir()); err == nil {
		a.history = history
		a.xferMgr.SetHistory(history)
	}
	if clipStore, err := transfer.NewClipboardStore(cfgMgr.Dir()); err == nil {
		a.clipStore = clipStore
	}

	a.disc = discovery.NewService(
		cfg.DeviceID,
		cfg.DeviceName,
		cfg.Port,
		identity.ShortFP,
		cfg.PreferredIface,
		config.GroupHash(cfg.GroupID),
		func(peers []discovery.PeerInfo) {
			runtime.EventsEmit(ctx, "peers:updated", peers)
		},
	)
	a.disc.SetOnNetworkChange(func() {
		runtime.EventsEmit(ctx, "network:changed", a.GetLocalInfo())
	})
	if err := a.disc.Start(); err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("启动 mDNS 服务发现失败: %v", err),
		})
	}

	a.server = transfer.NewServer(a.xferMgr, a.cfgMgr, a.identity, a.disc)
	a.server.SetInviteValidator(a)
	a.server.SetClipboardHandler(a.onClipboardReceived)
	if err := a.server.Start(cfg.Port); err != nil {
		runtime.EventsEmit(ctx, "transfer:error", transfer.ErrorEvent{
			Message: fmt.Sprintf("启动 HTTPS 接收服务失败 (端口 %d): %v", cfg.Port, err),
		})
	}

	a.client = transfer.NewClient(a.xferMgr, a.cfgMgr, a.identity, a.disc)

	a.clipStopCh = make(chan struct{})
	if curClip, err := runtime.ClipboardGetText(ctx); err == nil {
		a.clipMu.Lock()
		a.lastClipText = curClip
		a.clipMu.Unlock()
	}
	go a.clipboardWatchLoop()
}

func (a *App) shutdown(_ context.Context) {
	a.forceQuit.Store(true)
	a.popupMu.Lock()
	a.shuttingDown = true
	if a.popupTimer != nil {
		a.popupTimer.Stop()
		a.popupTimer = nil
	}
	a.popupMu.Unlock()

	if a.trayMgr != nil {
		a.trayMgr.Stop()
	}

	if a.wailsNotifyReady && a.ctx != nil {
		runtime.CleanupNotifications(a.ctx)
	}
	a.clipStopOnce.Do(func() {
		if a.clipStopCh != nil {
			close(a.clipStopCh)
		}
	})
	a.inviteMu.Lock()
	if a.inviteTimer != nil {
		a.inviteTimer.Stop()
		a.inviteTimer = nil
	}
	a.inviteMu.Unlock()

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

	if !old.AutoSyncClipboard && updated.AutoSyncClipboard && a.ctx != nil {
		if curClip, err := runtime.ClipboardGetText(a.ctx); err == nil {
			a.clipMu.Lock()
			a.lastClipText = curClip
			a.clipMu.Unlock()
		}
	}

	if a.disc != nil && (old.DeviceName != updated.DeviceName || old.Port != updated.Port || old.PreferredIface != updated.PreferredIface || old.GroupID != updated.GroupID) {
		if err := a.disc.UpdateConfig(updated.DeviceName, updated.Port, updated.PreferredIface, config.GroupHash(updated.GroupID), a.activeJoinHash()); err != nil {
			return err
		}
	}

	if a.server != nil && old.Port != updated.Port {
		a.server.Stop()
		if err := a.server.Start(updated.Port); err != nil {
			return err
		}
	}
	if a.trayMgr != nil {
		a.trayMgr.SetAutoAccept(updated.AutoAccept)
	}
	return nil
}

func (a *App) activeJoinHash() string {
	a.inviteMu.Lock()
	defer a.inviteMu.Unlock()
	if a.inviteCode == "" || time.Now().After(a.inviteExpiresAt) {
		return ""
	}
	return config.JoinHash(a.inviteCode)
}

func (a *App) clearInviteLocked() {
	if a.inviteTimer != nil {
		a.inviteTimer.Stop()
		a.inviteTimer = nil
	}
	a.inviteCode = ""
	a.inviteExpiresAt = time.Time{}
	a.inviteFailures = 0
}

// ValidateJoinCode checks whether code matches the active temporary 10-minute join code.
func (a *App) ValidateJoinCode(code string) (string, bool) {
	norm := config.NormalizeJoinCode(code)
	if norm == "" || a.cfgMgr == nil {
		return "", false
	}

	a.inviteMu.Lock()
	if a.inviteCode == "" || time.Now().After(a.inviteExpiresAt) {
		a.inviteMu.Unlock()
		return "", false
	}
	matched := subtle.ConstantTimeCompare([]byte(norm), []byte(a.inviteCode)) == 1
	if !matched {
		a.inviteFailures++
		tooMany := a.inviteFailures >= maxInviteFailures
		if tooMany {
			a.clearInviteLocked()
		}
		a.inviteMu.Unlock()
		if tooMany {
			go a.handleInviteExpired()
		}
		return "", false
	}
	a.inviteMu.Unlock()

	gid := strings.TrimSpace(a.cfgMgr.Get().GroupID)
	if gid == "" {
		return "", false
	}
	return gid, true
}

// GetInviteStatus returns the current temporary 10-minute join code state.
func (a *App) GetInviteStatus() InviteStatus {
	a.inviteMu.Lock()
	defer a.inviteMu.Unlock()
	if a.inviteCode == "" || time.Now().After(a.inviteExpiresAt) {
		return InviteStatus{Active: false}
	}
	return InviteStatus{
		Active:    true,
		Code:      a.inviteCode,
		ExpiresAt: a.inviteExpiresAt.Unix(),
	}
}

// CreateGroupInvite creates a permanent group ID (if not already in a group)
// and generates a 10-minute random join code for other devices to join.
func (a *App) CreateGroupInvite() (InviteStatus, error) {
	if a.cfgMgr == nil {
		return InviteStatus{}, fmt.Errorf("config manager not initialized")
	}
	cfg := a.cfgMgr.Get()
	if strings.TrimSpace(cfg.GroupID) == "" {
		cfg.GroupID = uuid.NewString()
		if err := a.cfgMgr.Save(cfg); err != nil {
			return InviteStatus{}, err
		}
		cfg = a.cfgMgr.Get()
	}

	code, err := config.GenerateJoinCode()
	if err != nil {
		return InviteStatus{}, err
	}
	exp := time.Now().Add(inviteTTL)

	a.inviteMu.Lock()
	a.clearInviteLocked()
	a.inviteCode = code
	a.inviteExpiresAt = exp
	a.inviteTimer = time.AfterFunc(inviteTTL, a.handleInviteExpired)
	a.inviteMu.Unlock()

	if a.disc != nil {
		if err := a.disc.UpdateConfig(cfg.DeviceName, cfg.Port, cfg.PreferredIface, config.GroupHash(cfg.GroupID), config.JoinHash(code)); err != nil {
			return InviteStatus{}, err
		}
	}

	return InviteStatus{
		Active:    true,
		Code:      code,
		ExpiresAt: exp.Unix(),
	}, nil
}

// JoinGroup locates the peer advertising the 10-minute join code, exchanges it
// for the permanent group ID, and persists it locally.
func (a *App) JoinGroup(code string) (LocalInfo, error) {
	if a.cfgMgr == nil || a.client == nil || a.disc == nil {
		return LocalInfo{}, fmt.Errorf("service not initialized")
	}
	norm := config.NormalizeJoinCode(code)
	if norm == "" {
		return LocalInfo{}, fmt.Errorf("请输入加入口令")
	}

	jh := config.JoinHash(norm)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var groupID string
	if peer, found := a.disc.FindPeerByJoinHash(ctx, jh); found {
		gid, err := a.client.JoinGroup(ctx, peer.Addr, norm)
		if err != nil {
			return LocalInfo{}, err
		}
		groupID = gid
	} else {
		var lastErr error
		for _, p := range a.disc.GetPeers() {
			if !p.Manual {
				continue
			}
			gid, err := a.client.JoinGroup(ctx, p.Addr, norm)
			if err == nil && gid != "" {
				groupID = gid
				break
			}
			if err != nil {
				lastErr = err
			}
		}
		if groupID == "" {
			if lastErr != nil {
				return LocalInfo{}, lastErr
			}
			return LocalInfo{}, fmt.Errorf("未在局域网找到对应口令的设备，请确认口令未过期且在同一局域网")
		}
	}

	a.inviteMu.Lock()
	a.clearInviteLocked()
	a.inviteMu.Unlock()

	cfg := a.cfgMgr.Get()
	cfg.GroupID = groupID
	if err := a.cfgMgr.Save(cfg); err != nil {
		return LocalInfo{}, err
	}
	updated := a.cfgMgr.Get()
	if err := a.disc.UpdateConfig(updated.DeviceName, updated.Port, updated.PreferredIface, config.GroupHash(updated.GroupID), ""); err != nil {
		return LocalInfo{}, err
	}
	return a.GetLocalInfo(), nil
}

// LeaveGroup clears the local permanent group membership.
func (a *App) LeaveGroup() (LocalInfo, error) {
	if a.cfgMgr == nil {
		return LocalInfo{}, fmt.Errorf("config manager not initialized")
	}
	a.inviteMu.Lock()
	a.clearInviteLocked()
	a.inviteMu.Unlock()

	cfg := a.cfgMgr.Get()
	cfg.GroupID = ""
	if err := a.cfgMgr.Save(cfg); err != nil {
		return LocalInfo{}, err
	}
	updated := a.cfgMgr.Get()
	if a.disc != nil {
		if err := a.disc.UpdateConfig(updated.DeviceName, updated.Port, updated.PreferredIface, "", ""); err != nil {
			return LocalInfo{}, err
		}
	}
	return a.GetLocalInfo(), nil
}

func (a *App) handleInviteExpired() {
	a.inviteMu.Lock()
	a.clearInviteLocked()
	a.inviteMu.Unlock()

	if a.cfgMgr != nil && a.disc != nil {
		cfg := a.cfgMgr.Get()
		_ = a.disc.UpdateConfig(cfg.DeviceName, cfg.Port, cfg.PreferredIface, config.GroupHash(cfg.GroupID), "")
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "invite:expired", InviteStatus{Active: false})
	}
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
	gh := config.GroupHash(cfg.GroupID)
	return LocalInfo{
		DeviceID:    cfg.DeviceID,
		DeviceName:  cfg.DeviceName,
		OS:          goruntime.GOOS,
		IP:          ipStr,
		Port:        cfg.Port,
		Fingerprint: fp,
		HasGroup:    gh != "",
		GroupHash:   gh,
		Version:     version.Version,
	}
}

// GetAppVersion returns the current semantic application version.
func (a *App) GetAppVersion() string {
	return version.Version
}

// CheckForUpdate queries GitHub Releases for a newer version of LANBridge.
func (a *App) CheckForUpdate() (updater.UpdateInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return updater.CheckLatest(ctx, version.Version, version.Repo)
}

// DownloadAndInstallUpdate downloads the release asset, applies the platform update,
// and quits the current instance so the new version can launch.
func (a *App) DownloadAndInstallUpdate(assetURL, assetName string) error {
	if strings.TrimSpace(assetURL) == "" {
		return fmt.Errorf("当前平台暂无可用的自动更新包")
	}
	emitProgress := func(p updater.UpdateProgress) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "update:progress", p)
		}
	}

	emitProgress(updater.UpdateProgress{
		Stage:   "downloading",
		Percent: 0,
		Message: "正在下载更新包...",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	downloadedPath, err := updater.DownloadAsset(ctx, assetURL, assetName, func(downloaded, total int64) {
		pct := 0
		if total > 0 {
			pct = int((downloaded * 100) / total)
			if pct > 100 {
				pct = 100
			}
		}
		emitProgress(updater.UpdateProgress{
			Stage:      "downloading",
			Percent:    pct,
			Downloaded: downloaded,
			Total:      total,
			Message:    fmt.Sprintf("正在下载更新包 (%d%%)...", pct),
		})
	})
	if err != nil {
		return err
	}

	emitProgress(updater.UpdateProgress{
		Stage:   "installing",
		Percent: 100,
		Message: "下载完成，正在安装并重启...",
	})

	if err := updater.ApplyUpdate(downloadedPath); err != nil {
		return err
	}

	emitProgress(updater.UpdateProgress{
		Stage:   "restarting",
		Percent: 100,
		Message: "即将重启应用...",
	})

	time.AfterFunc(400*time.Millisecond, func() {
		a.RequestQuit()
	})
	return nil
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

// RefreshNetwork re-detects local network interfaces, restarts mDNS discovery,
// and runs an immediate LAN scan to return updated local IP and peers.
func (a *App) RefreshNetwork() (RefreshResult, error) {
	if a.disc == nil {
		return RefreshResult{Local: a.GetLocalInfo()}, fmt.Errorf("discovery service not initialized")
	}
	err := a.disc.Refresh()
	return RefreshResult{
		Local: a.GetLocalInfo(),
		Peers: a.GetPeers(),
	}, err
}

// SendFiles sends selected files/folders to targetAddr (IP:Port) and returns sessionID.
func (a *App) SendFiles(targetAddr string, paths []string) (string, error) {
	if a.client == nil {
		return "", fmt.Errorf("transfer client not initialized")
	}
	return a.client.SendFiles(targetAddr, paths)
}

// RetryTransfer re-sends a failed/rejected/cancelled send session, resolving the
// receiver's latest LAN address by PeerID if available.
func (a *App) RetryTransfer(sessionID string) (string, error) {
	if a.client == nil || a.xferMgr == nil {
		return "", fmt.Errorf("transfer service not initialized")
	}

	var targetAddr, peerID string
	var sourcePaths []string

	if s, ok := a.xferMgr.GetSession(sessionID); ok {
		if s.Direction == transfer.DirectionSend {
			targetAddr = s.ReceiverAddr
			if targetAddr == "" {
				targetAddr = s.PeerAddr
			}
			peerID = s.PeerID
			sourcePaths = append([]string(nil), s.SourcePaths...)
		}
	}

	if len(sourcePaths) == 0 && a.history != nil {
		for _, e := range a.history.List() {
			if e.ID == sessionID && e.Direction == string(transfer.DirectionSend) {
				targetAddr = e.ReceiverAddr
				peerID = e.PeerID
				sourcePaths = append([]string(nil), e.SourcePaths...)
				break
			}
		}
	}

	if len(sourcePaths) == 0 {
		return "", fmt.Errorf("未找到可重发的源文件记录")
	}

	if peerID != "" && a.disc != nil {
		for _, p := range a.disc.GetPeers() {
			if p.DeviceID == peerID && p.Addr != "" {
				targetAddr = p.Addr
				break
			}
		}
	}

	if targetAddr == "" {
		return "", fmt.Errorf("未找到目标设备地址")
	}
	return a.client.SendFiles(targetAddr, sourcePaths)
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

// GetTransferHistory returns persisted transfer log entries (newest first).
func (a *App) GetTransferHistory() []transfer.TransferLogEntry {
	if a.history == nil {
		return []transfer.TransferLogEntry{}
	}
	return a.history.List()
}

// ClearTransferHistory clears all persisted transfer log entries.
func (a *App) ClearTransferHistory() error {
	if a.history == nil {
		return nil
	}
	if err := a.history.Clear(); err != nil {
		return err
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "history:updated", []transfer.TransferLogEntry{})
	}
	return nil
}

// SendClipboardText sends text or a URL to targetAddr and records it in clipboard history.
func (a *App) SendClipboardText(targetAddr, text string) (transfer.ClipboardEntry, error) {
	if a.client == nil {
		return transfer.ClipboardEntry{}, fmt.Errorf("transfer client not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	entry, err := a.client.SendClipboard(ctx, targetAddr, text, false)
	if err != nil {
		return transfer.ClipboardEntry{}, err
	}
	a.recordClipboardEntry(entry)
	return entry, nil
}

// SendSystemClipboard reads the current OS clipboard text and sends it to targetAddr.
func (a *App) SendSystemClipboard(targetAddr string) (transfer.ClipboardEntry, error) {
	if a.ctx == nil {
		return transfer.ClipboardEntry{}, fmt.Errorf("application context not ready")
	}
	text, err := runtime.ClipboardGetText(a.ctx)
	if err != nil {
		return transfer.ClipboardEntry{}, fmt.Errorf("读取系统剪贴板失败: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return transfer.ClipboardEntry{}, fmt.Errorf("当前系统剪贴板没有文本内容")
	}
	return a.SendClipboardText(targetAddr, text)
}

// CopyTextToClipboard writes text to the OS clipboard while preventing auto-sync echo.
func (a *App) CopyTextToClipboard(text string) error {
	if a.ctx == nil {
		return fmt.Errorf("application context not ready")
	}
	a.clipMu.Lock()
	a.lastClipText = text
	a.clipMu.Unlock()
	return runtime.ClipboardSetText(a.ctx, text)
}

// OpenURL opens an http/https URL in the user's default browser.
func (a *App) OpenURL(rawURL string) error {
	if a.ctx == nil {
		return fmt.Errorf("application context not ready")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("无效的链接地址")
	}
	runtime.BrowserOpenURL(a.ctx, u.String())
	return nil
}

// GetClipboardHistory returns persisted clipboard/text history entries (newest first).
func (a *App) GetClipboardHistory() []transfer.ClipboardEntry {
	if a.clipStore == nil {
		return []transfer.ClipboardEntry{}
	}
	return a.clipStore.List()
}

// ClearClipboardHistory clears all persisted clipboard/text history entries.
func (a *App) ClearClipboardHistory() error {
	if a.clipStore == nil {
		return nil
	}
	if err := a.clipStore.Clear(); err != nil {
		return err
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "clipboard:updated", []transfer.ClipboardEntry{})
	}
	return nil
}

func (a *App) recordClipboardEntry(entry transfer.ClipboardEntry) {
	if a.clipStore != nil {
		_ = a.clipStore.Add(entry)
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "clipboard:updated", a.clipStore.List())
		}
	}
}

func (a *App) onClipboardReceived(entry transfer.ClipboardEntry) {
	if entry.IsSameGroup && a.ctx != nil {
		a.clipMu.Lock()
		a.lastClipText = entry.Text
		a.clipMu.Unlock()
		if err := runtime.ClipboardSetText(a.ctx, entry.Text); err != nil {
			entry.AutoCopied = false
		}
	}
	a.recordClipboardEntry(entry)
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "clipboard:received", entry)
	}

	preview := truncateClipboardPreview(entry.Text, 60)
	if entry.AutoCopied {
		a.sendSystemNotification("LANBridge · 已同步剪贴板", fmt.Sprintf("来自 %s：%s", entry.SenderName, preview))
	} else {
		a.sendSystemNotification("LANBridge · 收到文本/链接", fmt.Sprintf("来自 %s：%s", entry.SenderName, preview))
	}
}

func (a *App) sendSystemNotification(title, body string) {
	ctx := a.ctx
	ready := a.wailsNotifyReady
	go func() {
		if ready && ctx != nil {
			err := runtime.SendNotification(ctx, runtime.NotificationOptions{
				ID:    uuid.NewString(),
				Title: title,
				Body:  body,
			})
			if err == nil {
				return
			}
		}
		notify.Send(title, body)
	}()
}

func (a *App) handleIncomingPopup() {
	if a.cfgMgr != nil && !a.cfgMgr.Get().AutoPopup {
		return
	}
	a.bringWindowToFront()
}

// ShowWindow restores and brings the main window to the foreground.
func (a *App) ShowWindow() {
	a.bringWindowToFront()
}

// HideToTray hides the main window while keeping LANBridge running in the tray.
func (a *App) HideToTray() {
	a.popupMu.Lock()
	if a.shuttingDown || a.ctx == nil {
		a.popupMu.Unlock()
		return
	}
	ctx := a.ctx
	a.popupMu.Unlock()

	if goruntime.GOOS == "darwin" {
		runtime.Hide(ctx)
		return
	}
	runtime.WindowHide(ctx)
}

// RequestQuit bypasses close-to-tray interception and quits the application.
func (a *App) RequestQuit() {
	a.forceQuit.Store(true)
	a.popupMu.Lock()
	ctx := a.ctx
	a.popupMu.Unlock()
	if ctx != nil {
		runtime.Quit(ctx)
	}
}

func (a *App) shouldHideOnClose() bool {
	return !a.forceQuit.Load() &&
		a.cfgMgr != nil &&
		a.cfgMgr.Get().CloseToTray &&
		a.trayMgr != nil &&
		a.trayMgr.Available()
}

func (a *App) beforeClose(_ context.Context) bool {
	if a.shouldHideOnClose() {
		a.HideToTray()
		a.trayHintOnce.Do(func() {
			a.sendSystemNotification("LANBridge 已最小化到系统托盘", "程序仍在后台运行以接收文件与剪贴板，可在系统托盘中打开或退出")
		})
		return true
	}
	return false
}

func (a *App) bringWindowToFront() {
	a.popupMu.Lock()
	if a.shuttingDown || a.ctx == nil {
		a.popupMu.Unlock()
		return
	}
	ctx := a.ctx
	a.popupMu.Unlock()

	go func() {
		a.popupMu.Lock()
		if a.shuttingDown || a.ctx == nil {
			a.popupMu.Unlock()
			return
		}
		a.popupMu.Unlock()

		if runtime.WindowIsMinimised(ctx) {
			runtime.WindowUnminimise(ctx)
		}
		runtime.Show(ctx)
		runtime.WindowShow(ctx)

		if !runtime.WindowIsFullscreen(ctx) {
			runtime.WindowSetAlwaysOnTop(ctx, true)
			a.popupMu.Lock()
			if a.shuttingDown {
				a.popupMu.Unlock()
				return
			}
			if a.popupTimer != nil {
				a.popupTimer.Stop()
			}
			a.popupTimer = time.AfterFunc(250*time.Millisecond, func() {
				a.popupMu.Lock()
				if a.shuttingDown || a.ctx == nil {
					a.popupTimer = nil
					a.popupMu.Unlock()
					return
				}
				c := a.ctx
				a.popupTimer = nil
				a.popupMu.Unlock()
				runtime.WindowSetAlwaysOnTop(c, false)
			})
			a.popupMu.Unlock()
		}
	}()
}

func (a *App) clipboardWatchLoop() {
	ticker := time.NewTicker(1200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-a.clipStopCh:
			return
		case <-ticker.C:
			if a.cfgMgr == nil || a.disc == nil || a.client == nil || a.ctx == nil {
				continue
			}
			cfg := a.cfgMgr.Get()
			if !cfg.AutoSyncClipboard || strings.TrimSpace(cfg.GroupID) == "" {
				continue
			}
			var targets []string
			for _, p := range a.disc.GetPeers() {
				if p.IsSameGroup {
					targets = append(targets, p.Addr)
				}
			}
			if len(targets) == 0 {
				continue
			}
			cur, err := runtime.ClipboardGetText(a.ctx)
			if err != nil || strings.TrimSpace(cur) == "" || len(cur) > 1024*1024 {
				continue
			}
			a.clipMu.Lock()
			if cur == a.lastClipText {
				a.clipMu.Unlock()
				continue
			}
			a.lastClipText = cur
			a.clipMu.Unlock()

			for _, addr := range targets {
				targetAddr := addr
				text := cur
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					if entry, err := a.client.SendClipboard(ctx, targetAddr, text, true); err == nil {
						a.recordClipboardEntry(entry)
					}
				}()
			}
		}
	}
}

func truncateClipboardPreview(s string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	return string(runes[:maxRunes]) + "..."
}

// OpenSaveFolder opens the OS file manager at the saved file's directory.
func (a *App) OpenSaveFolder(filePath string) error {
	target := strings.TrimSpace(filePath)
	if target != "" {
		info, err := os.Stat(target)
		if err != nil {
			return fmt.Errorf("文件无法找到（可能已被删除或移动）：\n%s", target)
		}
		dir := target
		if !info.IsDir() {
			dir = filepath.Dir(target)
		}
		return openOSPath(target, dir)
	}

	if a.cfgMgr != nil {
		target = a.cfgMgr.Get().SaveDir
	}
	if target == "" {
		return fmt.Errorf("无法找到保存目录")
	}
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("目录无法找到（可能已被删除或移动）：\n%s", target)
	}
	return openOSPath(target, target)
}

func openOSPath(target, dir string) error {
	switch goruntime.GOOS {
	case "windows":
		if _, err := os.Stat(target); err == nil && target != dir {
			return exec.Command("explorer", "/select,", target).Start()
		}
		return exec.Command("explorer", dir).Start()
	case "darwin":
		if _, err := os.Stat(target); err == nil && target != dir {
			return exec.Command("open", "-R", target).Start()
		}
		return exec.Command("open", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}

type wailsEventSink struct {
	ctx      context.Context
	notifyFn func(title, body string)
	popupFn  func()
}

func (s *wailsEventSink) OnIncoming(ev transfer.IncomingTransferEvent) {
	runtime.EventsEmit(s.ctx, "transfer:incoming", ev)
	if s.popupFn != nil {
		s.popupFn()
	}
	title, body := formatIncomingNotification(ev)
	if s.notifyFn != nil {
		s.notifyFn(title, body)
	} else {
		notify.Send(title, body)
	}
}

func (s *wailsEventSink) OnProgress(ev transfer.ProgressEvent) {
	runtime.EventsEmit(s.ctx, "transfer:progress", ev)
	if ev.Direction == transfer.DirectionReceive && ev.Status == transfer.StatusCompleted {
		title, body := formatCompletedNotification(ev)
		if s.notifyFn != nil {
			s.notifyFn(title, body)
		} else {
			notify.Send(title, body)
		}
	}
}

func formatNotifyTime(unixSec int64) string {
	var t time.Time
	if unixSec > 0 {
		t = time.Unix(unixSec, 0).Local()
	} else {
		t = time.Now()
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatIncomingNotification(ev transfer.IncomingTransferEvent) (string, string) {
	title := "LANBridge · 收到文件传输请求"
	if ev.AutoAccepted {
		title = "LANBridge · 正在自动接收文件"
	}
	fileDesc := fmt.Sprintf("%d 个文件", ev.FileCount)
	if len(ev.Files) > 0 {
		firstName := filepath.Base(ev.Files[0].RelativePath)
		if ev.FileCount == 1 {
			fileDesc = firstName
		} else {
			fileDesc = fmt.Sprintf("%s 等 %d 个文件", firstName, ev.FileCount)
		}
	}
	body := fmt.Sprintf("来自 %s · %s (%s) · 发送时间 %s", ev.SenderName, fileDesc, formatNotifyBytes(ev.TotalSize), formatNotifyTime(ev.StartedAt))
	return title, body
}

func formatCompletedNotification(ev transfer.ProgressEvent) (string, string) {
	fileDesc := fmt.Sprintf("%d 个文件", ev.FileCount)
	if ev.FileName != "" {
		if ev.FileCount <= 1 {
			fileDesc = ev.FileName
		} else {
			fileDesc = fmt.Sprintf("%s 等 %d 个文件", ev.FileName, ev.FileCount)
		}
	}
	body := fmt.Sprintf("已接收来自 %s 的 %s (%s) · 发送时间 %s", ev.SenderName, fileDesc, formatNotifyBytes(ev.TotalBytes), formatNotifyTime(ev.StartedAt))
	return "LANBridge · 文件接收完成", body
}

func (s *wailsEventSink) OnError(ev transfer.ErrorEvent) {
	runtime.EventsEmit(s.ctx, "transfer:error", ev)
}

func (s *wailsEventSink) OnHistoryUpdated(entries []transfer.TransferLogEntry) {
	runtime.EventsEmit(s.ctx, "history:updated", entries)
}

func formatNotifyBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	val := float64(b)
	idx := 0
	for val >= 1024 && idx < len(units)-1 {
		val /= 1024
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%d B", b)
	}
	return fmt.Sprintf("%.1f %s", val, units[idx])
}
