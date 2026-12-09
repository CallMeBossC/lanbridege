package transfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// EventSink receives real-time transfer events to forward to the GUI.
type EventSink interface {
	OnIncoming(IncomingTransferEvent)
	OnProgress(ProgressEvent)
	OnError(ErrorEvent)
	OnHistoryUpdated([]TransferLogEntry)
}

// Manager coordinates active and completed transfer sessions, chunk bitmaps,
// open file handles, and periodic progress reporting.
type Manager struct {
	mu       sync.RWMutex
	sessions map[string]*SessionState
	sink     EventSink
	history  *HistoryStore
	stopCh   chan struct{}
	stopOnce sync.Once
}

// SetHistory attaches a persistent HistoryStore for recording terminal transfer logs.
func (m *Manager) SetHistory(h *HistoryStore) {
	m.mu.Lock()
	m.history = h
	m.mu.Unlock()
}

// NewManager creates a transfer Manager and starts its 200ms progress reporter.
func NewManager(sink EventSink) *Manager {
	m := &Manager{
		sessions: make(map[string]*SessionState),
		sink:     sink,
		stopCh:   make(chan struct{}),
	}
	go m.progressLoop()
	return m
}

// Stop halts the progress loop and closes all open file handles gracefully.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.CloseAll()
}

// CloseAll cancels active sessions and closes every open .part file handle.
func (m *Manager) CloseAll() {
	m.mu.RLock()
	sessions := make([]*SessionState, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.RUnlock()

	for _, s := range sessions {
		s.mu.Lock()
		if s.cancel != nil {
			s.cancel()
		}
		for _, fs := range s.Files {
			fs.mu.Lock()
			if fs.PartFile != nil {
				_ = fs.PartFile.Close()
				fs.PartFile = nil
			}
			fs.mu.Unlock()
		}
		s.mu.Unlock()
	}
}

// AddSession registers a new session in the manager.
func (m *Manager) AddSession(s *SessionState) {
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.mu.Unlock()
}

// GetSession returns a session by ID.
func (m *Manager) GetSession(sessionID string) (*SessionState, bool) {
	m.mu.RLock()
	s, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	return s, ok
}

// RespondIncoming accepts or rejects a pending incoming transfer session.
func (m *Manager) RespondIncoming(sessionID string, accept bool) error {
	s, ok := m.GetSession(sessionID)
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}

	s.mu.Lock()
	if s.Status != StatusPendingApproval {
		s.mu.Unlock()
		return fmt.Errorf("session %s is not pending approval (status=%s)", sessionID, s.Status)
	}
	if accept {
		s.Status = StatusAccepted
	} else {
		s.Status = StatusRejected
	}
	s.UpdatedAt = time.Now()
	ev := s.toProgressEventLocked()
	var logEntry TransferLogEntry
	var shouldLog bool
	if !accept {
		s.ErrorMsg = "接收方已拒绝"
		ev.ErrorMsg = s.ErrorMsg
		logEntry, shouldLog = m.buildTerminalLogLocked(s)
	}
	s.mu.Unlock()

	if shouldLog {
		m.persistLog(logEntry)
	}
	if m.sink != nil {
		m.sink.OnProgress(ev)
	}
	return nil
}

// CancelTransfer cancels an active send or receive session and closes open handles.
func (m *Manager) CancelTransfer(sessionID string) error {
	s, ok := m.GetSession(sessionID)
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}

	s.mu.Lock()
	if s.Status == StatusCompleted || s.Status == StatusCancelled || s.Status == StatusRejected {
		s.mu.Unlock()
		return nil
	}
	s.Status = StatusCancelled
	s.UpdatedAt = time.Now()
	if s.cancel != nil {
		s.cancel()
	}
	for _, fs := range s.Files {
		fs.mu.Lock()
		if fs.PartFile != nil {
			_ = fs.PartFile.Close()
			fs.PartFile = nil
		}
		if fs.PartPath != "" && !fs.Completed {
			_ = os.Remove(fs.PartPath)
		}
		fs.mu.Unlock()
	}
	ev := s.toProgressEventLocked()
	logEntry, shouldLog := m.buildTerminalLogLocked(s)
	s.mu.Unlock()

	if shouldLog {
		m.persistLog(logEntry)
	}
	if m.sink != nil {
		m.sink.OnProgress(ev)
	}
	return nil
}

// EmitError forwards an error event to the frontend.
func (m *Manager) EmitError(sessionID, msg string) {
	if m.sink != nil {
		m.sink.OnError(ErrorEvent{
			SessionID: sessionID,
			Message:   msg,
		})
	}
}

// EmitIncoming forwards an incoming approval prompt to the frontend.
func (m *Manager) EmitIncoming(ev IncomingTransferEvent) {
	if m.sink != nil {
		m.sink.OnIncoming(ev)
	}
}

// EmitProgressNow immediately emits a progress snapshot for a session.
func (m *Manager) EmitProgressNow(s *SessionState) {
	if m.sink == nil || s == nil {
		return
	}
	s.mu.Lock()
	ev := s.toProgressEventLocked()
	s.mu.Unlock()
	m.sink.OnProgress(ev)
}

func (m *Manager) progressLoop() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.mu.RLock()
			active := make([]*SessionState, 0, len(m.sessions))
			for _, s := range m.sessions {
				active = append(active, s)
			}
			m.mu.RUnlock()

			for _, s := range active {
				s.mu.Lock()
				if s.Status == StatusAccepted || s.Status == StatusPendingApproval {
					s.updateSpeedLocked(time.Now())
					ev := s.toProgressEventLocked()
					s.mu.Unlock()
					if m.sink != nil {
						m.sink.OnProgress(ev)
					}
				} else {
					s.mu.Unlock()
				}
			}
		}
	}
}

func (s *SessionState) updateSpeedLocked(now time.Time) {
	if s.lastSampleTime.IsZero() {
		s.lastSampleTime = now
		s.lastSampleBytes = s.TransferredBytes
		return
	}
	elapsed := now.Sub(s.lastSampleTime).Seconds()
	if elapsed < 0.2 {
		return
	}
	delta := s.TransferredBytes - s.lastSampleBytes
	if delta < 0 {
		delta = 0
	}
	instMBps := (float64(delta) / (1024.0 * 1024.0)) / elapsed
	if s.speedMBps == 0 {
		s.speedMBps = instMBps
	} else {
		// Smooth with exponential moving average
		s.speedMBps = 0.7*s.speedMBps + 0.3*instMBps
	}
	s.lastSampleTime = now
	s.lastSampleBytes = s.TransferredBytes
}

func (s *SessionState) toProgressEventLocked() ProgressEvent {
	var eta int64
	if s.Status == StatusAccepted && s.speedMBps > 0.01 && s.TotalBytes > s.TransferredBytes {
		remainingMB := float64(s.TotalBytes-s.TransferredBytes) / (1024.0 * 1024.0)
		eta = int64(remainingMB / s.speedMBps)
	}
	fileName := s.CurrentFileName
	if fileName == "" && len(s.FileOrder) > 0 {
		if f, ok := s.Files[s.FileOrder[0]]; ok {
			fileName = filepath.Base(f.Meta.RelativePath)
		}
	}
	canRetry := s.Direction == DirectionSend && len(s.SourcePaths) > 0 &&
		(s.Status == StatusFailed || s.Status == StatusRejected || s.Status == StatusCancelled)
	return ProgressEvent{
		SessionID:        s.ID,
		Direction:        s.Direction,
		PeerID:           s.PeerID,
		PeerName:         s.PeerName,
		SenderName:       s.SenderName,
		SenderAddr:       s.SenderAddr,
		ReceiverName:     s.ReceiverName,
		ReceiverAddr:     s.ReceiverAddr,
		FileName:         fileName,
		FileNames:        s.sampleFileNamesLocked(3),
		FileCount:        len(s.FileOrder),
		TransferredBytes: s.TransferredBytes,
		TotalBytes:       s.TotalBytes,
		SpeedMBps:        s.speedMBps,
		ETASeconds:       eta,
		StartedAt:        s.CreatedAt.Unix(),
		Status:           s.Status,
		CanRetry:         canRetry,
		ErrorMsg:         s.ErrorMsg,
		SavePath:         s.LastSavePath,
	}
}

func (s *SessionState) sampleFileNamesLocked(limit int) []string {
	if len(s.FileOrder) == 0 {
		return nil
	}
	n := len(s.FileOrder)
	if n > limit {
		n = limit
	}
	names := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if f, ok := s.Files[s.FileOrder[i]]; ok {
			names = append(names, filepath.Base(f.Meta.RelativePath))
		}
	}
	return names
}

// GetReceivedChunksSnapshot returns sorted chunk indices for every file in the session.
func (s *SessionState) GetReceivedChunksSnapshot() map[string][]int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	res := make(map[string][]int, len(s.Files))
	for fid, fs := range s.Files {
		fs.mu.RLock()
		chunks := make([]int, 0, len(fs.ReceivedChunks))
		for idx, ok := range fs.ReceivedChunks {
			if ok {
				chunks = append(chunks, idx)
			}
		}
		fs.mu.RUnlock()
		sort.Ints(chunks)
		res[fid] = chunks
	}
	return res
}

// SetCancel attaches a cancel function to the session.
func (s *SessionState) SetCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
}

// AddTransferredBytes increments the session's transferred byte count safely.
func (s *SessionState) AddTransferredBytes(n int64, currentFile string) {
	s.mu.Lock()
	s.TransferredBytes += n
	if s.TransferredBytes > s.TotalBytes && s.TotalBytes > 0 {
		s.TransferredBytes = s.TotalBytes
	}
	if currentFile != "" {
		s.CurrentFileName = currentFile
	}
	s.UpdatedAt = time.Now()
	s.mu.Unlock()
}

// MarkStatus updates the session status and emits an immediate progress event.
func (m *Manager) MarkStatus(s *SessionState, status SessionStatus) {
	m.markTerminal(s, status, "")
}

// MarkFailed marks a session as failed with an explicit error reason, logs it,
// and notifies both progress and error sinks.
func (m *Manager) MarkFailed(s *SessionState, errMsg string) {
	m.markTerminal(s, StatusFailed, errMsg)
	if errMsg != "" {
		m.EmitError(s.ID, errMsg)
	}
}

func (m *Manager) markTerminal(s *SessionState, status SessionStatus, errMsg string) {
	s.mu.Lock()
	s.Status = status
	if errMsg != "" {
		s.ErrorMsg = errMsg
	}
	s.UpdatedAt = time.Now()
	if status == StatusCompleted {
		s.TransferredBytes = s.TotalBytes
		s.speedMBps = 0
	}
	ev := s.toProgressEventLocked()
	var logEntry TransferLogEntry
	var shouldLog bool
	if isTerminalStatus(status) {
		logEntry, shouldLog = m.buildTerminalLogLocked(s)
	}
	s.mu.Unlock()

	if shouldLog {
		m.persistLog(logEntry)
	}
	if m.sink != nil {
		m.sink.OnProgress(ev)
	}
}

func isTerminalStatus(status SessionStatus) bool {
	return status == StatusCompleted || status == StatusFailed || status == StatusRejected || status == StatusCancelled
}

func (m *Manager) buildTerminalLogLocked(s *SessionState) (TransferLogEntry, bool) {
	if s.logged {
		return TransferLogEntry{}, false
	}
	s.logged = true
	return TransferLogEntry{
		ID:           s.ID,
		Direction:    string(s.Direction),
		PeerID:       s.PeerID,
		SenderName:   s.SenderName,
		SenderAddr:   s.SenderAddr,
		ReceiverName: s.ReceiverName,
		ReceiverAddr: s.ReceiverAddr,
		FileNames:    s.sampleFileNamesLocked(5),
		SourcePaths:  append([]string(nil), s.SourcePaths...),
		FileCount:    len(s.FileOrder),
		TotalBytes:   s.TotalBytes,
		Status:       string(s.Status),
		ErrorMsg:     s.ErrorMsg,
		SavePath:     s.LastSavePath,
		StartedAt:    s.CreatedAt.Unix(),
		FinishedAt:   s.UpdatedAt.Unix(),
	}, true
}

func (m *Manager) persistLog(entry TransferLogEntry) {
	m.mu.RLock()
	h := m.history
	m.mu.RUnlock()
	if h == nil {
		return
	}
	_ = h.Add(entry)
	if m.sink != nil {
		m.sink.OnHistoryUpdated(h.List())
	}
}

func CalcTotalChunks(size int64) int {
	if size <= 0 {
		return 0
	}
	return int((size + ChunkSize - 1) / ChunkSize)
}

var ErrSessionNotAccepted = errors.New("session is not accepted")
