package transfer

import (
	"os"
	"sync"
	"time"
)

const (
	ChunkSize     int64 = 4 * 1024 * 1024 // 4MB fixed chunk size
	StreamBufSize       = 64 * 1024       // 64KB streaming I/O buffer
)

type SessionStatus string

const (
	StatusPendingApproval SessionStatus = "pending_approval"
	StatusAccepted        SessionStatus = "accepted"
	StatusRejected        SessionStatus = "rejected"
	StatusCompleted       SessionStatus = "completed"
	StatusCancelled       SessionStatus = "cancelled"
	StatusFailed          SessionStatus = "failed"
)

type Direction string

const (
	DirectionSend    Direction = "send"
	DirectionReceive Direction = "receive"
)

// FileMeta describes a single file in a transfer session.
type FileMeta struct {
	FileID       string `json:"file_id"`
	RelativePath string `json:"relative_path"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

// PrepareRequest is sent by the sender to initiate a P2P transfer session.
type PrepareRequest struct {
	SenderID          string     `json:"sender_id"`
	SenderName        string     `json:"sender_name"`
	SenderFingerprint string     `json:"sender_fingerprint,omitempty"`
	GroupHash         string     `json:"group_hash,omitempty"`
	Files             []FileMeta `json:"files"`
}

// PrepareResponse is returned by the receiver for POST /api/v1/p2p/prepare.
type PrepareResponse struct {
	SessionID string        `json:"session_id"`
	Status    SessionStatus `json:"status"`
	ChunkSize int64         `json:"chunk_size"`
}

// StatusResponse is returned by GET /api/v1/p2p/session/{session_id}/status.
type StatusResponse struct {
	Status         SessionStatus    `json:"status"`
	ReceivedChunks map[string][]int `json:"received_chunks"`
}

type GroupJoinRequest struct {
	Code string `json:"code"`
}

type GroupJoinResponse struct {
	GroupID string `json:"group_id"`
}

// PingResponse is returned by GET /api/v1/p2p/ping for active liveness and metadata refresh.
type PingResponse struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	OS          string `json:"os"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint,omitempty"`
	GroupHash   string `json:"group_hash,omitempty"`
	JoinHash    string `json:"join_hash,omitempty"`
}

// ClipboardSendRequest is sent by a peer to share text or URLs.
type ClipboardSendRequest struct {
	SenderID   string `json:"sender_id"`
	SenderName string `json:"sender_name"`
	GroupHash  string `json:"group_hash,omitempty"`
	Text       string `json:"text"`
	AutoSync   bool   `json:"auto_sync,omitempty"`
}

// ClipboardEntry represents a sent or received clipboard/text item.
type ClipboardEntry struct {
	ID           string `json:"id"`
	Direction    string `json:"direction"`
	SenderID     string `json:"sender_id,omitempty"`
	SenderName   string `json:"sender_name"`
	SenderAddr   string `json:"sender_addr"`
	ReceiverName string `json:"receiver_name"`
	ReceiverAddr string `json:"receiver_addr"`
	Text         string `json:"text"`
	IsSameGroup  bool   `json:"is_same_group"`
	AutoSync     bool   `json:"auto_sync,omitempty"`
	AutoCopied   bool   `json:"auto_copied,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// CompleteRequest is sent by the sender when all chunks of a file are uploaded.
type CompleteRequest struct {
	SessionID string `json:"session_id"`
	FileID    string `json:"file_id"`
}

// IncomingFileSummary is a lightweight summary shown in the approval modal.
type IncomingFileSummary struct {
	RelativePath string `json:"relative_path"`
	Size         int64  `json:"size"`
}

// IncomingTransferEvent is emitted to the frontend as "transfer:incoming".
type IncomingTransferEvent struct {
	SessionID    string                `json:"session_id"`
	SenderID     string                `json:"sender_id"`
	SenderName   string                `json:"sender_name"`
	SenderAddr   string                `json:"sender_addr"`
	IsSameGroup  bool                  `json:"is_same_group"`
	AutoAccepted bool                  `json:"auto_accepted"`
	StartedAt    int64                 `json:"started_at"`
	FileCount    int                   `json:"file_count"`
	TotalSize    int64                 `json:"total_size"`
	Files        []IncomingFileSummary `json:"files"`
	Fingerprint  string                `json:"fingerprint"`
}

// ProgressEvent is emitted to the frontend as "transfer:progress".
type ProgressEvent struct {
	SessionID        string        `json:"session_id"`
	Direction        Direction     `json:"direction"`
	PeerID           string        `json:"peer_id,omitempty"`
	PeerName         string        `json:"peer_name"`
	SenderName       string        `json:"sender_name"`
	SenderAddr       string        `json:"sender_addr"`
	ReceiverName     string        `json:"receiver_name"`
	ReceiverAddr     string        `json:"receiver_addr"`
	FileName         string        `json:"file_name"`
	FileNames        []string      `json:"file_names,omitempty"`
	FileCount        int           `json:"file_count"`
	TransferredBytes int64         `json:"transferred_bytes"`
	TotalBytes       int64         `json:"total_bytes"`
	SpeedMBps        float64       `json:"speed_mbps"`
	ETASeconds       int64         `json:"eta_seconds"`
	StartedAt        int64         `json:"started_at"`
	Status           SessionStatus `json:"status"`
	CanRetry         bool          `json:"can_retry,omitempty"`
	ErrorMsg         string        `json:"error_msg,omitempty"`
	SavePath         string        `json:"save_path,omitempty"`
}

// ErrorEvent is emitted to the frontend as "transfer:error".
type ErrorEvent struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

// FileState tracks per-file transfer progress, chunk bitmap, and open .part handle.
type FileState struct {
	Meta           FileMeta
	LocalPath      string
	PartPath       string
	TotalChunks    int
	mu             sync.RWMutex
	ReceivedChunks map[int]bool
	Completed      bool
	PartFile       *os.File
}

// SessionState tracks a complete send or receive transfer session.
type SessionState struct {
	ID           string
	Direction    Direction
	PeerID       string
	PeerName     string
	PeerAddr     string
	SenderName   string
	SenderAddr   string
	ReceiverName string
	ReceiverAddr string
	Fingerprint  string
	SaveDir      string
	SourcePaths  []string

	mu               sync.RWMutex
	Status           SessionStatus
	ErrorMsg         string
	logged           bool
	Files            map[string]*FileState
	FileOrder        []string
	TotalBytes       int64
	TransferredBytes int64
	CurrentFileName  string
	LastSavePath     string
	CreatedAt        time.Time
	UpdatedAt        time.Time

	// Speed calculation state
	lastSampleTime  time.Time
	lastSampleBytes int64
	speedMBps       float64

	cancel func()
}
