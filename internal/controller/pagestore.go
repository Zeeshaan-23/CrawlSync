package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

// PageStore abstracts durable persistence and validated retrieval of downloaded HTML pages.
// It is a consumer-defined interface inside package controller so alternative backends
// (e.g. object storage in future phases) can be injected without changing WorkerPool or Controller.
type PageStore interface {
	Save(pageURL string, body []byte) (savedPath string, err error)
	Read(savedPath string) ([]byte, error)
	Validate(savedPath string) (string, error)
}

// LocalPageStore persists HTML pages on the local filesystem using a 1-level,
// 2-hex-char sharded layout (<storageDir>/<ab>/<slug>_<hash>.html) with atomic replacement.
type LocalPageStore struct {
	storageDir string
}

var _ PageStore = (*LocalPageStore)(nil)

// NewLocalPageStore returns a LocalPageStore rooted at storageDir,
// defaulting to data/pages when storageDir is empty.
func NewLocalPageStore(storageDir string) *LocalPageStore {
	if storageDir == "" {
		storageDir = filepath.Join("data", "pages")
	}
	return &LocalPageStore{storageDir: storageDir}
}

func (s *LocalPageStore) dir() string {
	if s.storageDir == "" {
		return filepath.Join("data", "pages")
	}
	return s.storageDir
}

// Save writes body atomically to <storageDir>/<ab>/<slug>_<hash>.html where <ab> is the
// first two lowercase hex characters of the URL's SHA-256 digest.
// It validates fullPath before writing to reject pre-existing symlinked shard directories or files,
// and passes shardDir (not root storageDir) to state.WriteAtomic so temp files and backups remain
// on the target directory/volume for atomic rename.
func (s *LocalPageStore) Save(pageURL string, body []byte) (string, error) {
	storageDir := s.dir()

	parsed, err := url.Parse(pageURL)
	var slug string
	if err == nil {
		slug = parsed.Host + "_" + strings.Trim(parsed.Path, "/")
	} else {
		slug = "page"
	}

	slug = invalidFileChars.ReplaceAllString(slug, "_")
	if len(slug) > 40 {
		slug = slug[:40]
	}

	// Compute hash of URL for collision resistance and 2-hex-char sharding.
	hash := sha256.Sum256([]byte(pageURL))
	hashHex := hex.EncodeToString(hash[:])[:12]
	shard := hashHex[:2]

	shardDir := filepath.Join(storageDir, shard)
	filename := fmt.Sprintf("%s_%s.html", slug, hashHex)
	fullPath := filepath.Join(shardDir, filename)
	tmpPattern := fmt.Sprintf("%s_%s-*.tmp", slug, hashHex)

	// Defense-in-depth: refuse to write through a pre-existing symlinked shard dir or target file.
	if _, err := s.Validate(fullPath); err != nil {
		return "", err
	}

	if err := state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body); err != nil {
		return "", fmt.Errorf("atomic page write failed for %s: %w", fullPath, err)
	}

	return fullPath, nil
}

// Read validates savedPath against storageDir before reading file bytes from disk.
func (s *LocalPageStore) Read(savedPath string) ([]byte, error) {
	absPath, err := s.Validate(savedPath)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(absPath)
}

// Validate verifies that savedPath resolves strictly inside storageDir as either a legacy
// flat file or a valid 1-level [0-9a-f]{2} sharded file without traversal or symlink escape.
func (s *LocalPageStore) Validate(savedPath string) (string, error) {
	return urlmanager.ValidateSavedPath(s.dir(), savedPath)
}
