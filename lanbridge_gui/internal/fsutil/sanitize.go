package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

var ErrInvalidPath = errors.New("invalid or unsafe relative path")

// NormalizeRelativePath converts an OS-specific relative path to a clean
// slash-separated network path and rejects traversal attempts.
func NormalizeRelativePath(rel string) (string, error) {
	if rel == "" {
		return "", ErrInvalidPath
	}
	slash := filepath.ToSlash(rel)
	slash = strings.TrimPrefix(slash, "/")
	if slash == "" {
		return "", ErrInvalidPath
	}

	parts := strings.Split(slash, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", ErrInvalidPath
		}
		cleanParts = append(cleanParts, p)
	}
	return strings.Join(cleanParts, "/"), nil
}

// SanitizeSegment cleans a single path segment for safe filesystem storage.
// On Windows, invalid characters (< > : " / \ | ? * and control chars) are
// replaced with '_' and trailing spaces/dots are trimmed.
func SanitizeSegment(seg string) string {
	var b strings.Builder
	b.Grow(len(seg))
	for _, r := range seg {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			b.WriteByte('_')
			continue
		}
		if runtime.GOOS == "windows" {
			switch r {
			case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
				b.WriteByte('_')
				continue
			}
		} else if r == '/' || r == '\\' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}

	out := b.String()
	if runtime.GOOS == "windows" {
		out = strings.TrimRight(out, " .")
	}
	if out == "" || out == "." || out == ".." {
		return "_"
	}
	return out
}

// ResolveSavePath converts a network relative path (using '/' separators) into a
// sanitized absolute path strictly inside saveDir, defending against path traversal.
func ResolveSavePath(saveDir, relPath string) (string, error) {
	if saveDir == "" {
		return "", errors.New("saveDir cannot be empty")
	}
	norm, err := NormalizeRelativePath(relPath)
	if err != nil {
		return "", err
	}

	absBase, err := filepath.Abs(saveDir)
	if err != nil {
		return "", err
	}

	segments := strings.Split(norm, "/")
	for i, seg := range segments {
		segments[i] = SanitizeSegment(seg)
	}

	target := filepath.Join(append([]string{absBase}, segments...)...)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}

	relCheck, err := filepath.Rel(absBase, absTarget)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: escapes save directory", ErrInvalidPath)
	}
	return absTarget, nil
}

// UniqueFilePath returns targetPath if it does not exist, or appends " (1)",
// " (2)", etc. before the file extension to avoid silently overwriting files.
func UniqueFilePath(targetPath string) string {
	if _, err := os.Stat(targetPath); errors.Is(err, os.ErrNotExist) {
		return targetPath
	}

	dir := filepath.Dir(targetPath)
	base := filepath.Base(targetPath)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)

	for i := 1; ; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", name, i, ext))
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
}
