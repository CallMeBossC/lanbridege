//go:build darwin

package tray

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#include "tray_darwin.h"
*/
import "C"

import (
	"sync"
	"sync/atomic"
	"unsafe"
)

var (
	activeMu  sync.RWMutex
	activeMgr *Manager
)

// Manager manages the native macOS NSStatusBar tray icon and menu without
// touching NSApplication's delegate.
type Manager struct {
	cb         Callbacks
	mu         sync.Mutex
	autoAccept bool
	available  atomic.Bool
	startOnce  sync.Once
	stopOnce   sync.Once
}

// New creates a new macOS tray Manager.
func New(initialAutoAccept bool, cb Callbacks) *Manager {
	return &Manager{
		cb:         cb,
		autoAccept: initialAutoAccept,
	}
}

// Start registers the status bar item on the main AppKit thread.
func (m *Manager) Start() {
	m.startOnce.Do(func() {
		activeMu.Lock()
		activeMgr = m
		activeMu.Unlock()

		m.mu.Lock()
		checked := 0
		if m.autoAccept {
			checked = 1
		}
		m.mu.Unlock()

		icon := TemplatePNGIcon()
		var ptr unsafe.Pointer
		if len(icon) > 0 {
			ptr = unsafe.Pointer(&icon[0])
		}
		m.available.Store(true)
		C.lanbridgeTrayStart(ptr, C.int(len(icon)), C.int(checked))
	})
}

// Stop removes the status bar item from the macOS menu bar.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		m.available.Store(false)
		activeMu.Lock()
		if activeMgr == m {
			activeMgr = nil
		}
		activeMu.Unlock()
		C.lanbridgeTrayStop()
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
	m.mu.Unlock()

	if !m.available.Load() {
		return
	}
	checked := 0
	if enabled {
		checked = 1
	}
	C.lanbridgeTraySetAutoAccept(C.int(checked))
}

func (m *Manager) handleAction(action int) {
	switch action {
	case actionShow:
		safeGo(m.cb.OnShowWindow)
	case actionHide:
		safeGo(m.cb.OnHideWindow)
	case actionOpenSaveDir:
		safeGo(m.cb.OnOpenSaveDir)
	case actionRefresh:
		safeGo(m.cb.OnRefreshNetwork)
	case actionToggleAutoAccept:
		m.mu.Lock()
		next := !m.autoAccept
		m.autoAccept = next
		m.mu.Unlock()

		checked := 0
		if next {
			checked = 1
		}
		C.lanbridgeTraySetAutoAccept(C.int(checked))
		if m.cb.OnToggleAutoAccept != nil {
			safeGo(func() { m.cb.OnToggleAutoAccept(next) })
		}
	case actionQuit:
		safeGo(m.cb.OnQuit)
	}
}

//export lanbridgeTrayActionCallback
func lanbridgeTrayActionCallback(action C.int) {
	activeMu.RLock()
	mgr := activeMgr
	activeMu.RUnlock()
	if mgr == nil {
		return
	}
	mgr.handleAction(int(action))
}
