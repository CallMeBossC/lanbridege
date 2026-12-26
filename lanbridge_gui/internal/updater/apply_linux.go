//go:build linux

package updater

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// ApplyUpdate atomically replaces the running Linux binary and relaunches it.
func ApplyUpdate(downloadedPath string) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	tmpTarget := filepath.Join(filepath.Dir(exePath), ".lanbridge-update.tmp")
	src, err := os.Open(downloadedPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(tmpTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("无法写入更新文件（可能需要写权限）: %w", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpTarget)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpTarget)
		return err
	}

	if err := os.Rename(tmpTarget, exePath); err != nil {
		_ = os.Remove(tmpTarget)
		return fmt.Errorf("替换可执行文件失败: %w", err)
	}
	_ = os.RemoveAll(filepath.Dir(downloadedPath))

	// Wait for the current process to exit before relaunching so SingleInstanceLock
	// does not block the updated binary.
	script := `pid="$1"
exe="$2"
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 100 ]; do
  sleep 0.2
  i=$((i+1))
done
exec "$exe"
`
	cmd := exec.Command("/bin/sh", "-c", script, "lanbridge-updater", strconv.Itoa(os.Getpid()), exePath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("重启新版本失败: %w", err)
	}
	return nil
}
