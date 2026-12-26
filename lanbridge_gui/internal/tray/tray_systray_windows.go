//go:build windows

package tray

func platformIcon() []byte {
	return ICOIcon()
}

func canStartSystray() bool {
	return true
}
