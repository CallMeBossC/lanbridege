//go:build windows || linux

package tray

import (
	goruntime "runtime"
	"sync"
	"sync/atomic"

	"fyne.io/systray"
)

// Manager manages the system tray icon and menu on Windows and Linux via
// fyne.io/systray running on its own dedicated locked OS thread.
type Manager struct {
	cb         Callbacks
	mu         sync.Mutex
	autoAccept bool
	autoItem   *systray.MenuItem
	available  atomic.Bool
	started    atomic.Bool
	startOnce  sync.Once
	stopOnce   sync.Once
	stopCh     chan struct{}
}

// New creates a new tray Manager for Windows/Linux.
func New(initialAutoAccept bool, cb Callbacks) *Manager {
	return &Manager{
		cb:         cb,
		autoAccept: initialAutoAccept,
		stopCh:     make(chan struct{}),
	}
}

// Start launches systray.Run in a single dedicated OS-locked goroutine so that
// Win32 CreateWindowExW and GetMessageW always share the same thread.
func (m *Manager) Start() {
	m.startOnce.Do(func() {
		if !canStartSystray() {
			return
		}
		m.started.Store(true)
		m.available.Store(true)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					m.available.Store(false)
				}
			}()
			goruntime.LockOSThread()
			defer goruntime.UnlockOSThread()
			systray.Run(m.onReady, m.onExit)
		}()
	})
}

// Stop tears down the system tray icon and exits the tray event loop.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		m.available.Store(false)
		close(m.stopCh)
		if m.started.Load() {
			systray.Quit()
		}
	})
}

// Available reports whether the system tray icon is active.
func (m *Manager) Available() bool {
	return m != nil && m.available.Load()
}

// SetAutoAccept updates the checkmark state of the "自动接收文件" menu item.
func (m *Manager) SetAutoAccept(enabled bool) {
	m.mu.Lock()
	m.autoAccept = enabled
	item := m.autoItem
	m.mu.Unlock()

	if item == nil {
		return
	}
	if enabled {
		item.Check()
	} else {
		item.Uncheck()
	}
}

func (m *Manager) getAutoAccept() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.autoAccept
}

func (m *Manager) onReady() {
	systray.SetIcon(platformIcon())
	systray.SetTitle("LANBridge")
	systray.SetTooltip("LANBridge - 局域网文件与剪贴板传输")
	systray.SetOnTapped(func() {
		safeGo(m.cb.OnShowWindow)
	})

	mShow := systray.AddMenuItem("显示主窗口", "打开 LANBridge 主界面")
	mHide := systray.AddMenuItem("隐藏到托盘", "将主窗口隐藏到系统托盘")
	mOpenDir := systray.AddMenuItem("打开保存目录", "在文件管理器中打开默认保存目录")
	mRefresh := systray.AddMenuItem("刷新局域网设备", "重新检测网络并扫描局域网设备")
	systray.AddSeparator()
	mAutoAccept := systray.AddMenuItemCheckbox("自动接收文件", "收到文件时免弹窗自动接收", m.getAutoAccept())
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("退出 LANBridge", "彻底退出 LANBridge 程序")

	m.mu.Lock()
	m.autoItem = mAutoAccept
	currentAuto := m.autoAccept
	m.mu.Unlock()
	if currentAuto {
		mAutoAccept.Check()
	} else {
		mAutoAccept.Uncheck()
	}

	go func() {
		for {
			select {
			case <-m.stopCh:
				return
			case <-mShow.ClickedCh:
				safeGo(m.cb.OnShowWindow)
			case <-mHide.ClickedCh:
				safeGo(m.cb.OnHideWindow)
			case <-mOpenDir.ClickedCh:
				safeGo(m.cb.OnOpenSaveDir)
			case <-mRefresh.ClickedCh:
				safeGo(m.cb.OnRefreshNetwork)
			case <-mAutoAccept.ClickedCh:
				next := !m.getAutoAccept()
				m.SetAutoAccept(next)
				if m.cb.OnToggleAutoAccept != nil {
					safeGo(func() { m.cb.OnToggleAutoAccept(next) })
				}
			case <-mQuit.ClickedCh:
				safeGo(m.cb.OnQuit)
			}
		}
	}()
}

func (m *Manager) onExit() {
	m.available.Store(false)
}
