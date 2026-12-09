package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ReleaseAsset describes a downloadable asset from a GitHub Release.
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// UpdateInfo summarizes the result of checking the latest GitHub Release.
type UpdateInfo struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	HasUpdate      bool   `json:"has_update"`
	ReleaseNotes   string `json:"release_notes"`
	ReleaseURL     string `json:"release_url"`
	AssetName      string `json:"asset_name"`
	AssetURL       string `json:"asset_url"`
	AssetSize      int64  `json:"asset_size"`
}

// UpdateProgress is emitted to the frontend during update download/install.
type UpdateProgress struct {
	Stage      string `json:"stage"` // downloading | installing | restarting
	Percent    int    `json:"percent"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Message    string `json:"message"`
}

type githubReleaseResp struct {
	TagName string         `json:"tag_name"`
	HTMLURL string         `json:"html_url"`
	Body    string         `json:"body"`
	Assets  []ReleaseAsset `json:"assets"`
}

// CompareVersions compares two semver strings (ignoring leading 'v' and pre-release suffixes).
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersions(a, b string) int {
	pa := parseVersionParts(a)
	pb := parseVersionParts(b)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func parseVersionParts(v string) []int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	if v == "" {
		return []int{0}
	}
	raw := strings.Split(v, ".")
	out := make([]int, 0, len(raw))
	for _, s := range raw {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 0 {
			n = 0
		}
		out = append(out, n)
	}
	return out
}

// SelectAsset picks the best matching release asset for the given OS and architecture.
func SelectAsset(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, bool) {
	switch goos {
	case "windows":
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.HasSuffix(lower, ".exe") && strings.Contains(lower, "installer") && strings.Contains(lower, goarch) {
				return a, true
			}
		}
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.HasSuffix(lower, ".exe") && strings.Contains(lower, "installer") {
				return a, true
			}
		}
		for _, a := range assets {
			if strings.HasSuffix(strings.ToLower(a.Name), ".exe") {
				return a, true
			}
		}
	case "darwin":
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.HasSuffix(lower, ".zip") && (strings.Contains(lower, goarch) || strings.Contains(lower, "universal")) {
				return a, true
			}
		}
		for _, a := range assets {
			if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
				return a, true
			}
		}
	case "linux":
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.Contains(lower, "linux") && strings.Contains(lower, goarch) && !strings.HasSuffix(lower, ".exe") && !strings.HasSuffix(lower, ".zip") {
				return a, true
			}
		}
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.Contains(lower, "linux") && !strings.HasSuffix(lower, ".exe") && !strings.HasSuffix(lower, ".zip") {
				return a, true
			}
		}
	}
	return ReleaseAsset{}, false
}

// ValidateDownloadURL ensures the update asset URL uses HTTPS on GitHub domains.
func ValidateDownloadURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("无效的下载地址: %w", err)
	}
	if u.Scheme != "https" {
		return errors.New("仅允许 HTTPS 更新地址")
	}
	host := strings.ToLower(u.Hostname())
	if host == "github.com" || strings.HasSuffix(host, ".github.com") || strings.HasSuffix(host, ".githubusercontent.com") {
		return nil
	}
	return fmt.Errorf("不受信任的更新域名: %s", host)
}

// CheckLatest queries GitHub Releases API for the latest release of repo.
func CheckLatest(ctx context.Context, currentVersion, repo string) (UpdateInfo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", strings.TrimSpace(repo))
	return checkLatestFromURL(ctx, apiURL, currentVersion)
}

func checkLatestFromURL(ctx context.Context, apiURL, currentVersion string) (UpdateInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return UpdateInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LANBridge-Updater/"+currentVersion)

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return UpdateInfo{}, fmt.Errorf("检查更新失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return UpdateInfo{
			CurrentVersion: currentVersion,
			LatestVersion:  currentVersion,
			HasUpdate:      false,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return UpdateInfo{}, fmt.Errorf("GitHub API 返回状态 %d", resp.StatusCode)
	}

	var rel githubReleaseResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&rel); err != nil {
		return UpdateInfo{}, fmt.Errorf("解析版本信息失败: %w", err)
	}

	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	hasUpdate := latest != "" && CompareVersions(latest, currentVersion) > 0

	info := UpdateInfo{
		CurrentVersion: currentVersion,
		LatestVersion:  latest,
		HasUpdate:      hasUpdate,
		ReleaseNotes:   strings.TrimSpace(rel.Body),
		ReleaseURL:     rel.HTMLURL,
	}
	if asset, ok := SelectAsset(rel.Assets, runtime.GOOS, runtime.GOARCH); ok {
		info.AssetName = asset.Name
		info.AssetURL = asset.BrowserDownloadURL
		info.AssetSize = asset.Size
	}
	return info, nil
}

// DownloadAsset downloads assetURL into a temporary directory while reporting progress.
func DownloadAsset(ctx context.Context, assetURL, assetName string, onProgress func(downloaded, total int64)) (string, error) {
	if err := ValidateDownloadURL(assetURL); err != nil {
		return "", err
	}
	return downloadAssetUnchecked(ctx, assetURL, assetName, onProgress)
}

func downloadAssetUnchecked(ctx context.Context, assetURL, assetName string, onProgress func(downloaded, total int64)) (string, error) {
	if strings.TrimSpace(assetName) == "" {
		assetName = "lanbridge-update"
	}
	baseName := filepath.Base(assetName)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "LANBridge-Updater")

	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载更新失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载更新失败 (HTTP %d)", resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp("", "lanbridge-update-*")
	if err != nil {
		return "", err
	}
	destPath := filepath.Join(tmpDir, baseName)
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return "", err
	}

	total := resp.ContentLength
	var downloaded int64
	lastReport := time.Now()
	buf := make([]byte, 64*1024)

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", werr
			}
			downloaded += int64(n)
			if onProgress != nil && time.Since(lastReport) >= 100*time.Millisecond {
				onProgress(downloaded, total)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = f.Close()
			return "", readErr
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if onProgress != nil {
		onProgress(downloaded, total)
	}
	return destPath, nil
}
