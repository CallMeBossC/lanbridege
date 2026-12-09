//go:build windows

package updater

import (
	"fmt"
	"os/exec"
	"syscall"
)

// ApplyUpdate launches the downloaded NSIS installer so Windows updates LANBridge cleanly.
func ApplyUpdate(downloadedPath string) error {
	cmd := exec.Command("cmd", "/c", "start", "", downloadedPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动安装程序失败: %w", err)
	}
	return nil
}
