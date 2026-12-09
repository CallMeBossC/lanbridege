//go:build darwin

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ApplyUpdate extracts the downloaded macOS zip, swaps the running .app bundle
// after this process exits, and relaunches it.
func ApplyUpdate(downloadedPath string) error {
	extractDir := filepath.Join(filepath.Dir(downloadedPath), "extracted")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("ditto", "-x", "-k", downloadedPath, extractDir).CombinedOutput(); err != nil {
		return fmt.Errorf("解压更新包失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	newApp, err := findAppBundle(extractDir)
	if err != nil {
		return err
	}

	currentApp, ok := currentAppBundle()
	if !ok {
		return fmt.Errorf("当前为开发模式运行，请手动打开下载的更新包: %s", downloadedPath)
	}

	script := `pid="$1"
cur="$2"
nxt="$3"
workdir="$4"
while kill -0 "$pid" 2>/dev/null; do
  sleep 0.2
done
rm -rf "${cur}.bak"
mv "$cur" "${cur}.bak" 2>/dev/null || true
if mv "$nxt" "$cur"; then
  rm -rf "${cur}.bak"
  xattr -cr "$cur" 2>/dev/null || true
  open "$cur"
else
  mv "${cur}.bak" "$cur" 2>/dev/null || true
fi
rm -rf "$workdir"
`
	cmd := exec.Command("/bin/sh", "-c", script, "lanbridge-updater", strconv.Itoa(os.Getpid()), currentApp, newApp, filepath.Dir(downloadedPath))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动更新脚本失败: %w", err)
	}
	return nil
}

func findAppBundle(root string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".app") {
			return filepath.Join(root, e.Name()), nil
		}
	}
	return "", fmt.Errorf("更新包中未找到 .app 应用")
}

func currentAppBundle() (string, bool) {
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := exe
	for {
		if strings.HasSuffix(strings.ToLower(dir), ".app") {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}
