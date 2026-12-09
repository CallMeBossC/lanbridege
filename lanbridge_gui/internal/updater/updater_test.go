package updater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.0.2", "1.0.1", 1},
		{"v1.0.2", "1.0.2", 0},
		{"1.0.1", "v1.0.2", -1},
		{"v1.10.0", "v1.2.0", 1},
		{"2.0.0-rc.1", "1.9.9", 1},
		{"1.2", "1.2.0", 0},
	}
	for _, tc := range tests {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSelectAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "LANBridge-amd64-installer.exe", BrowserDownloadURL: "https://github.com/a/b/win.exe", Size: 7000000},
		{Name: "LANBridge-linux-amd64", BrowserDownloadURL: "https://github.com/a/b/linux", Size: 12000000},
		{Name: "LANBridge.zip", BrowserDownloadURL: "https://github.com/a/b/mac.zip", Size: 4700000},
	}

	win, ok := SelectAsset(assets, "windows", "amd64")
	if !ok || win.Name != "LANBridge-amd64-installer.exe" {
		t.Fatalf("windows asset = %+v, ok=%v", win, ok)
	}
	mac, ok := SelectAsset(assets, "darwin", "arm64")
	if !ok || mac.Name != "LANBridge.zip" {
		t.Fatalf("darwin asset = %+v, ok=%v", mac, ok)
	}
	lin, ok := SelectAsset(assets, "linux", "amd64")
	if !ok || lin.Name != "LANBridge-linux-amd64" {
		t.Fatalf("linux asset = %+v, ok=%v", lin, ok)
	}
}

func TestValidateDownloadURL(t *testing.T) {
	if err := ValidateDownloadURL("https://github.com/CallMeBossC/lanbridege/releases/download/v1.0.2/LANBridge.zip"); err != nil {
		t.Fatalf("expected valid github.com URL, got %v", err)
	}
	if err := ValidateDownloadURL("https://objects.githubusercontent.com/some/asset.exe"); err != nil {
		t.Fatalf("expected valid githubusercontent.com URL, got %v", err)
	}
	if err := ValidateDownloadURL("http://github.com/foo/bar"); err == nil {
		t.Fatalf("expected error for non-HTTPS URL")
	}
	if err := ValidateDownloadURL("https://evil.example.com/payload.exe"); err == nil {
		t.Fatalf("expected error for untrusted host")
	}
}

func TestCheckLatestAndDownload(t *testing.T) {
	payload := []byte("fake-update-binary-payload")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(githubReleaseResp{
				TagName: "v1.0.3",
				HTMLURL: "https://github.com/CallMeBossC/lanbridege/releases/tag/v1.0.3",
				Body:    "Bug fixes",
				Assets: []ReleaseAsset{
					{Name: "LANBridge-amd64-installer.exe", BrowserDownloadURL: srv.URL + "/dl/win.exe", Size: int64(len(payload))},
					{Name: "LANBridge.zip", BrowserDownloadURL: srv.URL + "/dl/mac.zip", Size: int64(len(payload))},
					{Name: "LANBridge-linux-amd64", BrowserDownloadURL: srv.URL + "/dl/linux", Size: int64(len(payload))},
				},
			})
		case "/dl/mac.zip", "/dl/win.exe", "/dl/linux":
			w.Header().Set("Content-Length", "26")
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	info, err := checkLatestFromURL(ctx, srv.URL+"/releases/latest", "1.0.2")
	if err != nil {
		t.Fatalf("checkLatestFromURL failed: %v", err)
	}
	if !info.HasUpdate || info.LatestVersion != "1.0.3" || info.AssetURL == "" {
		t.Fatalf("unexpected UpdateInfo: %+v", info)
	}
	if !strings.HasPrefix(info.AssetURL, srv.URL) {
		t.Fatalf("unexpected AssetURL: %q", info.AssetURL)
	}

	var lastDown int64
	path, err := downloadAssetUnchecked(ctx, info.AssetURL, info.AssetName, func(downloaded, total int64) {
		lastDown = downloaded
	})
	if err != nil {
		t.Fatalf("downloadAssetUnchecked failed: %v", err)
	}
	defer os.RemoveAll(path)

	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(payload) || lastDown != int64(len(payload)) {
		t.Fatalf("downloaded mismatch: got=%q lastDown=%d err=%v", string(got), lastDown, err)
	}
}
