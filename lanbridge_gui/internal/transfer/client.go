package transfer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lanbridge/internal/config"
	lcrypto "lanbridge/internal/crypto"
	"lanbridge/internal/discovery"
	"lanbridge/internal/fsutil"
)

const (
	chunkUploadTimeout = 30 * time.Second
	maxChunkRetries    = 3
	uploadWorkers      = 4
)

// Client handles outgoing P2P file transfers over HTTPS.
type Client struct {
	mgr      *Manager
	cfgMgr   *config.Manager
	identity *lcrypto.TLSIdentity
	disc     *discovery.Service
}

// NewClient creates a P2P transfer client.
func NewClient(mgr *Manager, cfgMgr *config.Manager, identity *lcrypto.TLSIdentity, disc *discovery.Service) *Client {
	return &Client{
		mgr:      mgr,
		cfgMgr:   cfgMgr,
		identity: identity,
		disc:     disc,
	}
}

type localFileEntry struct {
	Meta      FileMeta
	LocalPath string
}

// SendFiles expands paths (files and directories), hashes them stream-wise,
// initiates a P2P session with targetAddr (IP:Port), and uploads in background.
func (c *Client) SendFiles(targetAddr string, paths []string) (string, error) {
	if targetAddr == "" {
		return "", errors.New("未选择目标设备")
	}
	if len(paths) == 0 {
		return "", errors.New("未选择任何文件")
	}

	var missing []string
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("文件无法找到（可能已被删除或移动）：\n%s", strings.Join(missing, "\n"))
	}

	entries, totalBytes, err := collectFiles(paths)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "", errors.New("所选目录中没有可发送的文件")
	}

	localSessionID := uuid.NewString()
	filesMap := make(map[string]*FileState, len(entries))
	fileOrder := make([]string, 0, len(entries))
	prepareFiles := make([]FileMeta, 0, len(entries))

	for _, e := range entries {
		filesMap[e.Meta.FileID] = &FileState{
			Meta:           e.Meta,
			LocalPath:      e.LocalPath,
			TotalChunks:    CalcTotalChunks(e.Meta.Size),
			ReceivedChunks: make(map[int]bool),
		}
		fileOrder = append(fileOrder, e.Meta.FileID)
		prepareFiles = append(prepareFiles, e.Meta)
	}

	cfg := c.cfgMgr.Get()
	receiverName := targetAddr
	var peerID string
	if c.disc != nil {
		for _, p := range c.disc.GetPeers() {
			if p.Addr == targetAddr {
				peerID = p.DeviceID
				if p.DeviceName != "" {
					receiverName = p.DeviceName
				}
				break
			}
		}
	}
	localIP := "127.0.0.1"
	if cand, err := discovery.SelectBestInterface(cfg.PreferredIface); err == nil {
		localIP = cand.IPv4.String()
	}
	senderAddr := fmt.Sprintf("%s:%d", localIP, cfg.Port)

	ctx, cancel := context.WithCancel(context.Background())
	session := &SessionState{
		ID:           localSessionID,
		Direction:    DirectionSend,
		PeerID:       peerID,
		PeerName:     receiverName,
		PeerAddr:     targetAddr,
		SenderName:   cfg.DeviceName,
		SenderAddr:   senderAddr,
		ReceiverName: receiverName,
		ReceiverAddr: targetAddr,
		SourcePaths:  append([]string(nil), paths...),
		Status:       StatusPendingApproval,
		Files:        filesMap,
		FileOrder:    fileOrder,
		TotalBytes:   totalBytes,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	session.SetCancel(cancel)
	c.mgr.AddSession(session)
	c.mgr.EmitProgressNow(session)

	go c.runSend(ctx, session, targetAddr, prepareFiles)
	return localSessionID, nil
}

func (c *Client) runSend(ctx context.Context, session *SessionState, targetAddr string, prepareFiles []FileMeta) {
	var peerFP string
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: lcrypto.ClientTLSConfig(func(fp string) {
				peerFP = fp
			}),
			DialContext: (&net.Dialer{
				Timeout: 10 * time.Second,
			}).DialContext,
		},
	}

	cfg := c.cfgMgr.Get()
	var selfFP string
	if c.identity != nil {
		selfFP = c.identity.Fingerprint
	}

	prepReq := PrepareRequest{
		SenderID:          cfg.DeviceID,
		SenderName:        cfg.DeviceName,
		SenderFingerprint: selfFP,
		GroupHash:         config.GroupHash(cfg.GroupID),
		Files:             prepareFiles,
	}

	baseURL := "https://" + targetAddr
	prepResp, err := doPrepare(ctx, httpClient, baseURL, prepReq)
	if err != nil {
		if ctx.Err() != nil {
			c.mgr.MarkStatus(session, StatusCancelled)
			return
		}
		c.mgr.MarkFailed(session, fmt.Sprintf("连接目标失败: %v", err))
		return
	}

	session.mu.Lock()
	session.Fingerprint = peerFP
	session.Status = prepResp.Status
	session.mu.Unlock()
	c.mgr.EmitProgressNow(session)

	remoteSessionID := prepResp.SessionID
	var receivedMap map[string][]int

	if prepResp.Status == StatusPendingApproval {
		statusResp, err := waitApproval(ctx, httpClient, baseURL, remoteSessionID)
		if err != nil {
			if ctx.Err() != nil {
				c.mgr.MarkStatus(session, StatusCancelled)
				return
			}
			c.mgr.MarkFailed(session, fmt.Sprintf("等待对方确认失败: %v", err))
			return
		}
		if statusResp.Status == StatusRejected {
			c.mgr.MarkStatus(session, StatusRejected)
			c.mgr.EmitError(session.ID, "对方拒绝了接收")
			return
		}
		if statusResp.Status == StatusCancelled {
			c.mgr.MarkStatus(session, StatusCancelled)
			return
		}
		receivedMap = statusResp.ReceivedChunks
	} else if prepResp.Status == StatusRejected {
		c.mgr.MarkStatus(session, StatusRejected)
		c.mgr.EmitError(session.ID, "对方拒绝了接收")
		return
	}

	c.mgr.MarkStatus(session, StatusAccepted)

	// Configure rate limiter from current config
	speedLimitMB := c.cfgMgr.Get().SpeedLimitMB
	var limiter *tokenBucket
	if speedLimitMB > 0 {
		limiter = newTokenBucket(int64(speedLimitMB) * 1024 * 1024)
	}

	for _, fid := range session.FileOrder {
		if ctx.Err() != nil {
			c.mgr.MarkStatus(session, StatusCancelled)
			return
		}
		session.mu.RLock()
		fstate := session.Files[fid]
		session.mu.RUnlock()

		already := make(map[int]bool)
		if receivedMap != nil {
			for _, idx := range receivedMap[fid] {
				already[idx] = true
			}
		}

		if err := c.uploadFile(ctx, httpClient, baseURL, remoteSessionID, session, fstate, already, limiter); err != nil {
			if ctx.Err() != nil {
				c.mgr.MarkStatus(session, StatusCancelled)
				return
			}
			c.mgr.MarkFailed(session, fmt.Sprintf("发送文件 %s 失败: %v", filepath.Base(fstate.LocalPath), err))
			return
		}
	}

	c.mgr.MarkStatus(session, StatusCompleted)
}

func (c *Client) uploadFile(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	remoteSessionID string,
	session *SessionState,
	fstate *FileState,
	already map[int]bool,
	limiter *tokenBucket,
) error {
	f, err := os.Open(fstate.LocalPath)
	if err != nil {
		return err
	}
	defer f.Close()

	baseName := filepath.Base(fstate.LocalPath)
	totalChunks := fstate.TotalChunks

	// Account for chunks already present on receiver (resume)
	var skippedBytes int64
	pending := make([]int, 0, totalChunks)
	for i := 0; i < totalChunks; i++ {
		if already[i] {
			chunkLen := ChunkSize
			rem := fstate.Meta.Size - int64(i)*ChunkSize
			if rem < chunkLen {
				chunkLen = rem
			}
			skippedBytes += chunkLen
		} else {
			pending = append(pending, i)
		}
	}
	if skippedBytes > 0 {
		session.AddTransferredBytes(skippedBytes, baseName)
	}

	if len(pending) > 0 {
		jobs := make(chan int, len(pending))
		for _, idx := range pending {
			jobs <- idx
		}
		close(jobs)

		workerCount := uploadWorkers
		if len(pending) < workerCount {
			workerCount = len(pending)
		}

		var wg sync.WaitGroup
		var firstErr error
		var errOnce sync.Once
		uploadCtx, cancelUpload := context.WithCancel(ctx)
		defer cancelUpload()

		for w := 0; w < workerCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if uploadCtx.Err() != nil {
						return
					}
					if err := uploadChunkWithRetry(uploadCtx, httpClient, baseURL, remoteSessionID, session, fstate, f, idx, limiter, baseName); err != nil {
						errOnce.Do(func() {
							firstErr = err
							cancelUpload()
						})
						return
					}
				}
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return firstErr
		}
	}

	// Notify receiver that all chunks for this file are complete
	return doComplete(ctx, httpClient, baseURL, CompleteRequest{
		SessionID: remoteSessionID,
		FileID:    fstate.Meta.FileID,
	})
}

func uploadChunkWithRetry(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	remoteSessionID string,
	session *SessionState,
	fstate *FileState,
	f *os.File,
	chunkIdx int,
	limiter *tokenBucket,
	baseName string,
) error {
	offset := int64(chunkIdx) * ChunkSize
	chunkLen := ChunkSize
	rem := fstate.Meta.Size - offset
	if rem < chunkLen {
		chunkLen = rem
	}

	var lastErr error
	for attempt := 0; attempt <= maxChunkRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt > 0 {
			backoff := time.Duration(500<<(attempt-1)) * time.Millisecond
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, chunkUploadTimeout)
		secReader := io.NewSectionReader(f, offset, chunkLen)
		var attemptBytes int64
		bodyReader := &throttledReader{
			ctx:     reqCtx,
			r:       secReader,
			limiter: limiter,
			onRead: func(n int) {
				attemptBytes += int64(n)
				session.AddTransferredBytes(int64(n), baseName)
			},
		}

		url := fmt.Sprintf("%s/api/v1/p2p/upload?session_id=%s&file_id=%s&chunk_index=%d",
			baseURL, remoteSessionID, fstate.Meta.FileID, chunkIdx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bodyReader)
		if err != nil {
			cancel()
			return err
		}
		req.ContentLength = chunkLen
		req.Header.Set("Content-Type", "application/octet-stream")

		resp, err := httpClient.Do(req)
		cancel()
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		// Roll back bytes counted in this failed attempt before retrying
		if attemptBytes > 0 {
			session.AddTransferredBytes(-attemptBytes, baseName)
		}
	}
	return fmt.Errorf("chunk %d failed after %d retries: %w", chunkIdx, maxChunkRetries, lastErr)
}

// JoinGroup exchanges a temporary join code with targetAddr for its permanent group_id.
func (c *Client) JoinGroup(ctx context.Context, targetAddr, code string) (string, error) {
	raw, err := json.Marshal(GroupJoinRequest{Code: code})
	if err != nil {
		return "", err
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: lcrypto.ClientTLSConfig(nil),
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
		},
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "https://"+targetAddr+"/api/v1/p2p/group/join", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		trimmedMsg := strings.TrimSpace(string(msg))
		if trimmedMsg != "" {
			return "", errors.New(trimmedMsg)
		}
		return "", fmt.Errorf("加入分组失败 (%d)", resp.StatusCode)
	}

	var out GroupJoinResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.GroupID) == "" {
		return "", errors.New("对方未返回有效的分组标识")
	}
	return strings.TrimSpace(out.GroupID), nil
}

// SendClipboard sends text or a URL to targetAddr over HTTPS and returns the recorded entry.
func (c *Client) SendClipboard(ctx context.Context, targetAddr, text string, autoSync bool) (ClipboardEntry, error) {
	if targetAddr == "" {
		return ClipboardEntry{}, errors.New("未选择目标设备")
	}
	if strings.TrimSpace(text) == "" {
		return ClipboardEntry{}, errors.New("文本内容不能为空")
	}
	if len(text) > 1024*1024 {
		return ClipboardEntry{}, errors.New("文本内容过大（上限 1MB）")
	}

	cfg := c.cfgMgr.Get()
	receiverName := targetAddr
	isSameGroup := false
	if c.disc != nil {
		for _, p := range c.disc.GetPeers() {
			if p.Addr == targetAddr {
				if p.DeviceName != "" {
					receiverName = p.DeviceName
				}
				isSameGroup = p.IsSameGroup
				break
			}
		}
	}
	localIP := "127.0.0.1"
	if cand, err := discovery.SelectBestInterface(cfg.PreferredIface); err == nil {
		localIP = cand.IPv4.String()
	}
	senderAddr := fmt.Sprintf("%s:%d", localIP, cfg.Port)

	raw, err := json.Marshal(ClipboardSendRequest{
		SenderID:   cfg.DeviceID,
		SenderName: cfg.DeviceName,
		GroupHash:  config.GroupHash(cfg.GroupID),
		Text:       text,
		AutoSync:   autoSync,
	})
	if err != nil {
		return ClipboardEntry{}, err
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: lcrypto.ClientTLSConfig(nil),
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
		},
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "https://"+targetAddr+"/api/v1/p2p/clipboard", bytes.NewReader(raw))
	if err != nil {
		return ClipboardEntry{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return ClipboardEntry{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		trimmedMsg := strings.TrimSpace(string(msg))
		if trimmedMsg != "" {
			return ClipboardEntry{}, errors.New(trimmedMsg)
		}
		return ClipboardEntry{}, fmt.Errorf("发送剪贴板失败 (%d)", resp.StatusCode)
	}

	return ClipboardEntry{
		ID:           uuid.NewString(),
		Direction:    string(DirectionSend),
		SenderID:     cfg.DeviceID,
		SenderName:   cfg.DeviceName,
		SenderAddr:   senderAddr,
		ReceiverName: receiverName,
		ReceiverAddr: targetAddr,
		Text:         text,
		IsSameGroup:  isSameGroup,
		AutoSync:     autoSync,
		CreatedAt:    time.Now().Unix(),
	}, nil
}

func doPrepare(ctx context.Context, client *http.Client, baseURL string, reqBody PrepareRequest) (PrepareResponse, error) {
	var out PrepareResponse
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return out, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/api/v1/p2p/prepare", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		trimmedMsg := strings.TrimSpace(string(msg))
		if resp.StatusCode == http.StatusForbidden && trimmedMsg != "" {
			return out, errors.New(trimmedMsg)
		}
		return out, fmt.Errorf("prepare failed (%d): %s", resp.StatusCode, trimmedMsg)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func waitApproval(ctx context.Context, client *http.Client, baseURL, sessionID string) (StatusResponse, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		statusResp, err := getStatus(ctx, client, baseURL, sessionID)
		if err != nil {
			return StatusResponse{}, err
		}
		if statusResp.Status != StatusPendingApproval {
			return statusResp, nil
		}
		select {
		case <-ctx.Done():
			return StatusResponse{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func getStatus(ctx context.Context, client *http.Client, baseURL, sessionID string) (StatusResponse, error) {
	var out StatusResponse
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/api/v1/p2p/session/%s/status", baseURL, sessionID), nil)
	if err != nil {
		return out, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("status HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func doComplete(ctx context.Context, client *http.Client, baseURL string, reqBody CompleteRequest) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/api/v1/p2p/complete", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("complete failed (%d): %s", resp.StatusCode, string(msg))
	}
	return nil
}

func collectFiles(paths []string) ([]localFileEntry, int64, error) {
	var entries []localFileEntry
	var totalBytes int64
	fileIdx := 0

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, 0, fmt.Errorf("无法访问 %s: %w", p, err)
		}
		if !info.IsDir() {
			sum, err := hashFileStream(p)
			if err != nil {
				return nil, 0, err
			}
			fileIdx++
			entries = append(entries, localFileEntry{
				LocalPath: p,
				Meta: FileMeta{
					FileID:       fmt.Sprintf("f%d", fileIdx),
					RelativePath: filepath.Base(p),
					Size:         info.Size(),
					SHA256:       sum,
				},
			})
			totalBytes += info.Size()
			continue
		}

		parentDir := filepath.Dir(p)
		err = filepath.WalkDir(p, func(cur string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() {
				return nil
			}
			finfo, err := d.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(parentDir, cur)
			if err != nil {
				return err
			}
			normRel, err := fsutil.NormalizeRelativePath(rel)
			if err != nil {
				return err
			}
			sum, err := hashFileStream(cur)
			if err != nil {
				return err
			}
			fileIdx++
			entries = append(entries, localFileEntry{
				LocalPath: cur,
				Meta: FileMeta{
					FileID:       fmt.Sprintf("f%d", fileIdx),
					RelativePath: normRel,
					Size:         finfo.Size(),
					SHA256:       sum,
				},
			})
			totalBytes += finfo.Size()
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}

	return entries, totalBytes, nil
}

// throttledReader wraps a Reader with optional token-bucket rate limiting.
type throttledReader struct {
	ctx     context.Context
	r       io.Reader
	limiter *tokenBucket
	onRead  func(int)
}

func (t *throttledReader) Read(p []byte) (int, error) {
	if len(p) > StreamBufSize {
		p = p[:StreamBufSize]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		if t.limiter != nil {
			if werr := t.limiter.WaitN(t.ctx, n); werr != nil {
				return 0, werr
			}
		}
		if t.onRead != nil {
			t.onRead(n)
		}
	}
	return n, err
}

// tokenBucket implements a simple thread-safe byte-rate limiter.
type tokenBucket struct {
	mu         sync.Mutex
	ratePerSec float64
	capacity   float64
	tokens     float64
	last       time.Time
}

func newTokenBucket(bytesPerSec int64) *tokenBucket {
	r := float64(bytesPerSec)
	capBytes := float64(StreamBufSize * 2)
	if r > capBytes {
		capBytes = r / 4
	}
	return &tokenBucket{
		ratePerSec: r,
		capacity:   capBytes,
		tokens:     capBytes,
		last:       time.Now(),
	}
}

func (tb *tokenBucket) WaitN(ctx context.Context, n int) error {
	need := float64(n)
	for {
		tb.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(tb.last).Seconds()
		tb.last = now
		tb.tokens += elapsed * tb.ratePerSec
		if tb.tokens > tb.capacity {
			tb.tokens = tb.capacity
		}
		if tb.tokens >= need {
			tb.tokens -= need
			tb.mu.Unlock()
			return nil
		}
		deficit := need - tb.tokens
		waitDur := time.Duration((deficit / tb.ratePerSec) * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		tb.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitDur):
		}
	}
}

func newTLSListener(inner net.Listener, cfg *tls.Config) net.Listener {
	return tls.NewListener(inner, cfg)
}
