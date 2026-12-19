package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"crawlsync/internal/urlmanager"
)

// SchemaVersion defines the current checkpoint schema version.
// Phase 4 establishes version 1.
const SchemaVersion = 1

const (
	CheckpointFileName = "checkpoint.json"
	BackupFileName     = "checkpoint.prev.json"
)

// CheckpointConfig stores crawler parameters needed for documentation and recovery.
type CheckpointConfig struct {
	StartURL       string `json:"startURL"`
	WorkerCount    int    `json:"workerCount"`
	MaxPages       int    `json:"maxPages"`
	MaxDepth       int    `json:"maxDepth"`
	RequestTimeout string `json:"requestTimeout"`
	SameDomainOnly bool   `json:"sameDomainOnly"`
	RespectRobots  *bool  `json:"respectRobots,omitempty"`
	DomainDelayMs  *int64 `json:"domainDelayMs,omitempty"`
	MaxRetries     *int   `json:"maxRetries,omitempty"`
	StorageDir     string `json:"storageDir,omitempty"`
}

// Checkpoint represents the complete serialized state of a crawl session.
type Checkpoint struct {
	Version           int                  `json:"version"`
	SessionID         string               `json:"sessionId"`
	CreatedAt         time.Time            `json:"createdAt"`
	Sequence          int64                `json:"sequence"`
	CumulativeElapsed time.Duration        `json:"cumulativeElapsed,omitempty"`
	Config            CheckpointConfig     `json:"config"`
	Stats             urlmanager.Stats     `json:"stats"`
	URLs              []urlmanager.URLItem `json:"urls"`
}

// CheckpointManager handles serialization, atomic file writing, backup rotation,
// and validation of checkpoint files.
//
// OS CONCEPT - ATOMIC FILE OPERATIONS & CRASH CONSISTENCY:
// Overwriting a live state file directly risks corruption if the process crashes mid-write.
// CheckpointManager writes to a temporary file, invokes fsync (f.Sync()) to flush OS write
// buffers to physical storage, and performs an atomic rename to replace the checkpoint.
type CheckpointManager struct {
	dir string
	mu  sync.Mutex // Ensures checkpoint writes are strictly serialized

	saveCount int64 // Monotonically increasing checkpoint save sequence
}

// NewCheckpointManager creates a new manager operating in the specified directory.
func NewCheckpointManager(dir string) *CheckpointManager {
	if dir == "" {
		dir = filepath.Join("data", "checkpoints")
	}
	return &CheckpointManager{
		dir: dir,
	}
}

// GenerateSessionID creates a unique session identifier combining a timestamp and cryptographically secure random bytes.
// Returns an error if the operating system's entropy source fails.
func GenerateSessionID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("crypto/rand entropy failure: %w", err)
	}
	return fmt.Sprintf("session_%d_%s", time.Now().Unix(), hex.EncodeToString(b)), nil
}

// Save serializes a URLManager snapshot and atomically writes it to disk.
// The previous valid checkpoint is preserved as checkpoint.prev.json.
func (cm *CheckpointManager) Save(sessionID string, cfg CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*Checkpoint, error) {
	// SERIALIZE WRITES: Only one checkpoint operation executes at any time
	cm.mu.Lock()
	defer cm.mu.Unlock()

	cm.saveCount++

	var cumElapsed time.Duration
	if len(elapsed) > 0 {
		cumElapsed = elapsed[0]
	}

	cp := &Checkpoint{
		Version:           SchemaVersion,
		SessionID:         sessionID,
		CreatedAt:         time.Now().UTC(),
		Sequence:          cm.saveCount,
		CumulativeElapsed: cumElapsed,
		Config:            cfg,
		Stats:             snap.Stats,
		URLs:              snap.URLs,
	}

	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("json serialization failed: %w", err)
	}

	targetPath := filepath.Join(cm.dir, CheckpointFileName)
	backupPath := filepath.Join(cm.dir, BackupFileName)
	tmpPattern := fmt.Sprintf("checkpoint-%d-*.tmp", time.Now().UnixNano())

	if err := WriteAtomic(cm.dir, targetPath, backupPath, tmpPattern, data); err != nil {
		return nil, fmt.Errorf("atomic checkpoint write failed: %w", err)
	}

	return cp, nil
}

// WriteAtomic writes data to a temporary file inside dir, flushes it with Sync(),
// and atomically moves it to targetPath while preserving an existing target via backupPath
// (or a temporary rollback backup when backupPath is empty).
func WriteAtomic(dir, targetPath, backupPath, tmpPattern string, data []byte) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("failed to create temporary file: %w", err)
	}
	tmpPath := tmpFile.Name()

	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed writing data: %w", err)
	}

	// OS CONCEPT - FILESYSTEM FLUSH / DURABILITY:
	// Flush OS disk cache to storage media before closing to prevent zero-length files on power loss.
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to sync file: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close temporary file: %w", err)
	}

	if err := CommitFileWithBackup(tmpPath, targetPath, backupPath); err != nil {
		return fmt.Errorf("atomic file replacement failed: %w", err)
	}

	committed = true
	return nil
}

// CommitFileWithBackup atomically replaces targetPath with tmpPath while preserving any existing target.
// When backupPath is empty, a temporary rollback backup is used and removed upon success.
func CommitFileWithBackup(tmpPath, targetPath, backupPath string) error {
	return commitFileWithRename(tmpPath, targetPath, backupPath, os.Rename)
}

func commitFileWithRename(tmpPath, targetPath, backupPath string, rename func(string, string) error) error {
	targetExists := false
	if _, err := os.Stat(targetPath); err == nil {
		targetExists = true
	}

	ephemeralBackup := (backupPath == "")
	var staleBackupPath string
	if targetExists {
		if ephemeralBackup {
			tmpBak, errBak := os.CreateTemp(filepath.Dir(targetPath), "replace-bak-*.tmp")
			if errBak != nil {
				return fmt.Errorf("failed creating backup file: %w", errBak)
			}
			backupPath = tmpBak.Name()
			_ = tmpBak.Close()
			_ = os.Remove(backupPath)
		} else if _, err := os.Stat(backupPath); err == nil {
			// Preserve any existing persistent backup until targetPath -> backupPath succeeds
			staleFile, errTmp := os.CreateTemp(filepath.Dir(backupPath), "checkpoint-prev-*.tmp")
			if errTmp != nil {
				return fmt.Errorf("failed staging previous backup: %w", errTmp)
			}
			staleBackupPath = staleFile.Name()
			_ = staleFile.Close()
			_ = os.Remove(staleBackupPath)
			if errRen := rename(backupPath, staleBackupPath); errRen != nil {
				return fmt.Errorf("failed staging previous backup: %w", errRen)
			}
		}

		if err := rename(targetPath, backupPath); err != nil {
			if staleBackupPath != "" {
				_ = rename(staleBackupPath, backupPath)
			}
			return fmt.Errorf("failed to rotate existing file to backup: %w", err)
		}
	}

	if err := rename(tmpPath, targetPath); err != nil {
		if targetExists {
			_ = rename(backupPath, targetPath)
			if staleBackupPath != "" {
				_ = rename(staleBackupPath, backupPath)
			}
		}
		return fmt.Errorf("failed to rename tmp file to target: %w", err)
	}

	if ephemeralBackup && targetExists {
		_ = os.Remove(backupPath)
	} else if staleBackupPath != "" {
		_ = os.Remove(staleBackupPath)
	}
	return nil
}

// Load reads and parses a checkpoint file from the given path.
func Load(path string) (*Checkpoint, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read checkpoint file: %w", err)
	}

	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil, fmt.Errorf("checkpoint JSON unmarshal error: %w", err)
	}

	if err := Validate(&cp); err != nil {
		return nil, fmt.Errorf("checkpoint validation error: %w", err)
	}

	return &cp, nil
}

// Validate ensures a checkpoint matches the expected schema version and minimum structure.
func Validate(cp *Checkpoint) error {
	if cp == nil {
		return errors.New("checkpoint is nil")
	}
	if cp.Version != SchemaVersion {
		return fmt.Errorf("unsupported checkpoint schema version: %d (expected %d)", cp.Version, SchemaVersion)
	}
	if cp.SessionID == "" {
		return errors.New("missing session ID in checkpoint")
	}
	if cp.CreatedAt.IsZero() {
		return errors.New("missing creation timestamp in checkpoint")
	}
	if cp.Config.StartURL == "" {
		return errors.New("missing startURL in checkpoint configuration")
	}
	return nil
}

// SaveCount returns the total number of checkpoints saved by this manager.
func (cm *CheckpointManager) SaveCount() int64 {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.saveCount
}

// SetSaveCount sets the checkpoint save counter across session recovery.
func (cm *CheckpointManager) SetSaveCount(seq int64) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.saveCount = seq
}

