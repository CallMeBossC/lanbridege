//go:build darwin

package notify

import (
	"fmt"
	"os/exec"
	"strings"
)

func sendPlatform(title, body string) {
	script := fmt.Sprintf(
		`display notification "%s" with title "%s" sound name "default"`,
		escapeAppleScript(body),
		escapeAppleScript(title),
	)
	_ = exec.Command("osascript", "-e", script).Run()
}

func escapeAppleScript(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
