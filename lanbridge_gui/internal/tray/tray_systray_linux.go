//go:build linux

package tray

import "github.com/godbus/dbus/v5"

func platformIcon() []byte {
	return PNGIcon()
}

func canStartSystray() bool {
	conn, err := dbus.SessionBus()
	return err == nil && conn != nil
}
