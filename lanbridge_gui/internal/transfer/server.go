package transfer

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"lanbridge/internal/config"
	lcrypto "lanbridge/internal/crypto"
	"lanbridge/internal/discovery"
	"lanbridge/internal/fsutil"
)

// InviteValidator validates temporary group join codes and returns the permanent group ID.
type InviteValidator interface {
	ValidateJoinCode(code string) (groupID string, ok bool)
}

// Server is the P2P HTTPS receiver listening on :53317.
type Server struct {
	mgr              *Manager
	cfgMgr           *config.Manager
	identity         *lcrypto.TLSIdentity
	disc             *discovery.Service
	inviteValidator  InviteValidator
	clipboardHandler func(ClipboardEntry)

	httpSrv *http.Server
	ln      net.Listener
}

// SetInviteValidator registers the validator for temporary group join codes.
func (s *Server) SetInviteValidator(v InviteValidator) {
	s.inviteValidator = v
}

// SetClipboardHandler registers a callback invoked when clipboard text/links arrive.
func (s *Server) SetClipboardHandler(fn func(ClipboardEntry)) {
	s.clipboardHandler = fn
}

// NewServer creates a P2P HTTPS server.
func NewServer(mgr *Manager, cfgMgr *config.Manager, identity *lcrypto.TLSIdentity, disc *discovery.Service) *Server {
	return &Server{
		mgr:      mgr,
		cfgMgr:   cfgMgr,
		identity: identity,
		disc:     disc,
	}
}

// Start binds 0.0.0.0:<port> and serves P2P HTTPS endpoints.
func (s *Server) Start(port int) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/p2p/ping", s.handlePing)
	mux.HandleFunc("POST /api/v1/p2p/prepare", s.handlePrepare)
	mux.HandleFunc("GET /api/v1/p2p/session/{session_id}/status", s.handleStatus)
	mux.HandleFunc("POST /api/v1/p2p/upload", s.handleUpload)
	mux.HandleFunc("POST /api/v1/p2p/complete", s.handleComplete)
	mux.HandleFunc("POST /api/v1/p2p/group/join", s.handleGroupJoin)
	mux.HandleFunc("POST /api/v1/p2p/clipboard", s.handleClipboard)

	addr := fmt.Sprintf("0.0.0.0:%d", port)
	rawLn, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	tlsLn := net.Listener(rawLn)
	if s.identity != nil {
		tlsLn = newTLSListener(rawLn, s.identity.ServerTLSConfig())
	}

	s.ln = tlsLn
	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		err := s.httpSrv.Serve(tlsLn)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mgr.EmitError("", fmt.Sprintf("HTTPS 服务异常: %v", err))
		}
	}()
	return nil
}

// Stop gracefully shuts down the HTTPS server.
func (s *Server) Stop() {
	if s.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(ctx)
	}
}

func (s *Server) handlePrepare(w http.ResponseWriter, r *http.Request) {
	var req PrepareRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	if len(req.Files) == 0 {
		http.Error(w, "files list is empty", http.StatusBadRequest)
		return
	}

	if s.disc != nil && req.SenderID != "" {
		s.disc.TouchPeer(req.SenderID)
	}
	cfg := s.cfgMgr.Get()
	localGH := config.GroupHash(cfg.GroupID)
	isSameGroup := localGH != "" && subtle.ConstantTimeCompare([]byte(req.GroupHash), []byte(localGH)) == 1

	sessionID := uuid.NewString()

	fp := req.SenderFingerprint
	if fp == "" && s.disc != nil {
		for _, p := range s.disc.GetPeers() {
			if p.DeviceID == req.SenderID && p.Fingerprint != "" {
				fp = p.Fingerprint
				break
			}
		}
	}
	if fp == "" {
		fp = "未知 (手动连接或未提供指纹)"
	}

	filesMap := make(map[string]*FileState, len(req.Files))
	fileOrder := make([]string, 0, len(req.Files))
	summaries := make([]IncomingFileSummary, 0, len(req.Files))
	var totalBytes int64

	for _, fm := range req.Files {
		if fm.FileID == "" || fm.Size < 0 {
			http.Error(w, "invalid file metadata", http.StatusBadRequest)
			return
		}
		resolved, err := fsutil.ResolveSavePath(cfg.SaveDir, fm.RelativePath)
		if err != nil {
			http.Error(w, "unsafe relative_path", http.StatusBadRequest)
			return
		}
		uniqueTarget := fsutil.UniqueFilePath(resolved)
		partPath := fmt.Sprintf("%s.%s.part", uniqueTarget, sessionID)

		filesMap[fm.FileID] = &FileState{
			Meta:           fm,
			LocalPath:      uniqueTarget,
			PartPath:       partPath,
			TotalChunks:    CalcTotalChunks(fm.Size),
			ReceivedChunks: make(map[int]bool),
		}
		fileOrder = append(fileOrder, fm.FileID)
		summaries = append(summaries, IncomingFileSummary{
			RelativePath: fm.RelativePath,
			Size:         fm.Size,
		})
		totalBytes += fm.Size
	}

	status := StatusPendingApproval
	if cfg.AutoAccept {
		status = StatusAccepted
	}

	senderName := req.SenderName
	if senderName == "" {
		senderName = r.RemoteAddr
	}
	localIP := "127.0.0.1"
	if cand, err := discovery.SelectBestInterface(cfg.PreferredIface); err == nil {
		localIP = cand.IPv4.String()
	}
	localAddr := fmt.Sprintf("%s:%d", localIP, cfg.Port)

	now := time.Now()
	session := &SessionState{
		ID:           sessionID,
		Direction:    DirectionReceive,
		PeerID:       req.SenderID,
		PeerName:     senderName,
		PeerAddr:     r.RemoteAddr,
		SenderName:   senderName,
		SenderAddr:   r.RemoteAddr,
		ReceiverName: cfg.DeviceName,
		ReceiverAddr: localAddr,
		Fingerprint:  fp,
		SaveDir:      cfg.SaveDir,
		Status:       status,
		Files:        filesMap,
		FileOrder:    fileOrder,
		TotalBytes:   totalBytes,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	s.mgr.AddSession(session)

	s.mgr.EmitIncoming(IncomingTransferEvent{
		SessionID:    sessionID,
		SenderID:     req.SenderID,
		SenderName:   senderName,
		SenderAddr:   r.RemoteAddr,
		IsSameGroup:  isSameGroup,
		AutoAccepted: cfg.AutoAccept,
		StartedAt:    now.Unix(),
		FileCount:    len(req.Files),
		TotalSize:    totalBytes,
		Files:        summaries,
		Fingerprint:  fp,
	})
	if status != StatusPendingApproval {
		s.mgr.EmitProgressNow(session)
	}

	writeJSON(w, http.StatusOK, PrepareResponse{
		SessionID: sessionID,
		Status:    status,
		ChunkSize: ChunkSize,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	if sessionID == "" {
		http.Error(w, "missing session_id", http.StatusBadRequest)
		return
	}
	session, ok := s.mgr.GetSession(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	session.mu.RLock()
	status := session.Status
	session.mu.RUnlock()

	writeJSON(w, http.StatusOK, StatusResponse{
		Status:         status,
		ReceivedChunks: session.GetReceivedChunksSnapshot(),
	})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sessionID := q.Get("session_id")
	fileID := q.Get("file_id")
	chunkIdxStr := q.Get("chunk_index")

	chunkIdx, err := strconv.Atoi(chunkIdxStr)
	if err != nil || chunkIdx < 0 {
		http.Error(w, "invalid chunk_index", http.StatusBadRequest)
		return
	}

	session, ok := s.mgr.GetSession(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	session.mu.RLock()
	status := session.Status
	fs, fileOK := session.Files[fileID]
	session.mu.RUnlock()

	if status != StatusAccepted {
		http.Error(w, "session not accepted", http.StatusConflict)
		return
	}
	if !fileOK {
		http.Error(w, "file not found in session", http.StatusNotFound)
		return
	}
	if chunkIdx >= fs.TotalChunks {
		http.Error(w, "chunk_index out of range", http.StatusBadRequest)
		return
	}

	expectedLen := ChunkSize
	remaining := fs.Meta.Size - int64(chunkIdx)*ChunkSize
	if remaining < expectedLen {
		expectedLen = remaining
	}

	fs.mu.Lock()
	if fs.PartFile == nil {
		if err := os.MkdirAll(filepath.Dir(fs.PartPath), 0o755); err != nil {
			fs.mu.Unlock()
			http.Error(w, "failed to create directory", http.StatusInternalServerError)
			return
		}
		f, err := os.OpenFile(fs.PartPath, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			fs.mu.Unlock()
			http.Error(w, "failed to open part file", http.StatusInternalServerError)
			return
		}
		fs.PartFile = f
	}
	partFile := fs.PartFile
	alreadyHad := fs.ReceivedChunks[chunkIdx]
	fs.mu.Unlock()

	buf := make([]byte, StreamBufSize)
	baseOffset := int64(chunkIdx) * ChunkSize
	var written int64
	baseName := filepath.Base(fs.Meta.RelativePath)

	for {
		n, readErr := r.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > expectedLen {
				http.Error(w, "chunk exceeds expected size", http.StatusBadRequest)
				return
			}
			if _, werr := partFile.WriteAt(buf[:n], baseOffset+written); werr != nil {
				http.Error(w, "disk write error", http.StatusInternalServerError)
				return
			}
			written += int64(n)
			if !alreadyHad {
				session.AddTransferredBytes(int64(n), baseName)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			http.Error(w, "stream read error", http.StatusBadRequest)
			return
		}
	}

	if written != expectedLen {
		http.Error(w, fmt.Sprintf("incomplete chunk: got %d, want %d", written, expectedLen), http.StatusBadRequest)
		return
	}

	fs.mu.Lock()
	fs.ReceivedChunks[chunkIdx] = true
	fs.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

func (s *Server) handlePing(w http.ResponseWriter, _ *http.Request) {
	cfg := s.cfgMgr.Get()
	fp := ""
	if s.identity != nil {
		fp = s.identity.ShortFP
	}
	jh := ""
	if s.disc != nil {
		jh = s.disc.ActiveJoinHash()
	}
	writeJSON(w, http.StatusOK, PingResponse{
		DeviceID:    cfg.DeviceID,
		DeviceName:  cfg.DeviceName,
		OS:          runtime.GOOS,
		Port:        cfg.Port,
		Fingerprint: fp,
		GroupHash:   config.GroupHash(cfg.GroupID),
		JoinHash:    jh,
	})
}

func (s *Server) handleGroupJoin(w http.ResponseWriter, r *http.Request) {
	if s.inviteValidator == nil {
		http.Error(w, "当前未开启加入口令", http.StatusForbidden)
		return
	}
	var req GroupJoinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	groupID, ok := s.inviteValidator.ValidateJoinCode(req.Code)
	if !ok || groupID == "" {
		http.Error(w, "加入口令无效或已过期", http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, GroupJoinResponse{GroupID: groupID})
}

func (s *Server) handleClipboard(w http.ResponseWriter, r *http.Request) {
	var req ClipboardSendRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024*1024+4096)).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	if s.disc != nil && req.SenderID != "" {
		s.disc.TouchPeer(req.SenderID)
	}
	if strings.TrimSpace(req.Text) == "" {
		http.Error(w, "文本内容不能为空", http.StatusBadRequest)
		return
	}
	if len(req.Text) > 1024*1024 {
		http.Error(w, "文本内容过大（上限 1MB）", http.StatusRequestEntityTooLarge)
		return
	}

	cfg := s.cfgMgr.Get()
	localGH := config.GroupHash(cfg.GroupID)
	isSameGroup := localGH != "" && subtle.ConstantTimeCompare([]byte(req.GroupHash), []byte(localGH)) == 1

	senderName := strings.TrimSpace(req.SenderName)
	if senderName == "" {
		senderName = r.RemoteAddr
	}
	localIP := "127.0.0.1"
	if cand, err := discovery.SelectBestInterface(cfg.PreferredIface); err == nil {
		localIP = cand.IPv4.String()
	}

	entry := ClipboardEntry{
		ID:           uuid.NewString(),
		Direction:    string(DirectionReceive),
		SenderID:     req.SenderID,
		SenderName:   senderName,
		SenderAddr:   r.RemoteAddr,
		ReceiverName: cfg.DeviceName,
		ReceiverAddr: fmt.Sprintf("%s:%d", localIP, cfg.Port),
		Text:         req.Text,
		IsSameGroup:  isSameGroup,
		AutoSync:     req.AutoSync,
		AutoCopied:   isSameGroup,
		CreatedAt:    time.Now().Unix(),
	}

	if s.clipboardHandler != nil {
		s.clipboardHandler(entry)
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleComplete(w http.ResponseWriter, r *http.Request) {
	var req CompleteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}

	session, ok := s.mgr.GetSession(req.SessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	session.mu.RLock()
	status := session.Status
	fs, fileOK := session.Files[req.FileID]
	session.mu.RUnlock()

	if status != StatusAccepted {
		http.Error(w, "session not accepted", http.StatusConflict)
		return
	}
	if !fileOK {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	fs.mu.Lock()
	for i := 0; i < fs.TotalChunks; i++ {
		if !fs.ReceivedChunks[i] {
			fs.mu.Unlock()
			http.Error(w, fmt.Sprintf("missing chunk %d", i), http.StatusBadRequest)
			return
		}
	}

	if fs.PartFile != nil {
		_ = fs.PartFile.Sync()
		_ = fs.PartFile.Close()
		fs.PartFile = nil
	} else if fs.Meta.Size == 0 {
		// Handle 0-byte file
		if err := os.MkdirAll(filepath.Dir(fs.PartPath), 0o755); err != nil {
			fs.mu.Unlock()
			http.Error(w, "failed to create directory", http.StatusInternalServerError)
			return
		}
		f, err := os.OpenFile(fs.PartPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
		if err != nil {
			fs.mu.Unlock()
			http.Error(w, "failed to create empty part file", http.StatusInternalServerError)
			return
		}
		_ = f.Close()
	}
	fs.mu.Unlock()

	// Stream-verify SHA-256 of the .part file using a 64KB buffer.
	actualHash, err := hashFileStream(fs.PartPath)
	if err != nil {
		s.mgr.MarkStatus(session, StatusFailed)
		s.mgr.EmitError(session.ID, fmt.Sprintf("校验文件失败: %v", err))
		http.Error(w, "hash verification read error", http.StatusInternalServerError)
		return
	}
	if !strings.EqualFold(actualHash, fs.Meta.SHA256) {
		_ = os.Remove(fs.PartPath)
		s.mgr.MarkStatus(session, StatusFailed)
		s.mgr.EmitError(session.ID, fmt.Sprintf("文件 %s SHA-256 校验失败", filepath.Base(fs.LocalPath)))
		http.Error(w, "sha256 mismatch", http.StatusBadRequest)
		return
	}

	finalPath := fsutil.UniqueFilePath(fs.LocalPath)
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		http.Error(w, "failed to create target dir", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(fs.PartPath, finalPath); err != nil {
		s.mgr.MarkStatus(session, StatusFailed)
		s.mgr.EmitError(session.ID, fmt.Sprintf("落盘重命名失败: %v", err))
		http.Error(w, "rename failed", http.StatusInternalServerError)
		return
	}

	fs.mu.Lock()
	fs.LocalPath = finalPath
	fs.Completed = true
	fs.mu.Unlock()

	allDone := true
	session.mu.Lock()
	session.LastSavePath = finalPath
	for _, f := range session.Files {
		f.mu.RLock()
		done := f.Completed
		f.mu.RUnlock()
		if !done {
			allDone = false
			break
		}
	}
	session.mu.Unlock()

	if allDone {
		s.mgr.MarkStatus(session, StatusCompleted)
	}

	w.WriteHeader(http.StatusOK)
}

func hashFileStream(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, StreamBufSize)
	if _, err := io.CopyBuffer(h, f, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
