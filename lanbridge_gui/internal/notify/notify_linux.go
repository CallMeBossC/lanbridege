//go:build linux

package notify

import "os/exec"

func sendPlatform(title, body string) {
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	_ = exec.Command(path, "-a", "LANBridge", title, body).Run()
}
