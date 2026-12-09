package notify

import (
	"strings"
)

// Send dispatches a native OS desktop notification asynchronously.
func Send(title, body string) {
	t := sanitizeText(title)
	b := sanitizeText(body)
	if t == "" && b == "" {
		return
	}
	go sendPlatform(t, b)
}

func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
