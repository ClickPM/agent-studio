// Package blobstore implements content-addressed, read-only blob storage under
// <home>/blobs/sha256/<first-2-hex>/<64-hex>.
package blobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// DefaultMaxSize is the default maximum size of a single blob (100 MiB).
const DefaultMaxSize int64 = 100 << 20

var (
	// ErrTooLarge is returned when a blob exceeds the configured maximum size.
	ErrTooLarge = errors.New("blobstore: blob exceeds maximum size")
	// ErrInvalidHash is returned when a hash is not 64 lowercase hexadecimal chars.
	ErrInvalidHash = errors.New("blobstore: invalid sha256 hex")
	// ErrHashMismatch is returned when streamed bytes do not match expected SHA-256.
	ErrHashMismatch = errors.New("blobstore: content sha256 mismatch")
)

// Store persists immutable content-addressed blobs on the local filesystem.
type Store struct {
	homeDir   string
	sha256Dir string
	tmpDir    string
	maxSize   int64
	shardMu   [256]sync.Mutex
}

// New opens or initializes a blob store under <homeDir>/blobs with DefaultMaxSize.
func New(homeDir string) (*Store, error) {
	return NewWithMaxSize(homeDir, DefaultMaxSize)
}

// NewWithMaxSize opens or initializes a blob store with an explicit per-blob
// byte limit. Non-positive limits default to DefaultMaxSize.
func NewWithMaxSize(homeDir string, maxSize int64) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, errors.New("blobstore: home directory is empty")
	}
	if maxSize <= 0 {
		maxSize = DefaultMaxSize
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("blobstore: resolve home directory: %w", err)
	}
	shaDir := filepath.Join(absHome, "blobs", "sha256")
	tmpDir := filepath.Join(absHome, "blobs", "tmp")
	if err := os.MkdirAll(shaDir, 0o755); err != nil {
		return nil, fmt.Errorf("blobstore: create sha256 directory: %w", err)
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, fmt.Errorf("blobstore: create tmp directory: %w", err)
	}
	return &Store{
		homeDir:   absHome,
		sha256Dir: shaDir,
		tmpDir:    tmpDir,
		maxSize:   maxSize,
	}, nil
}

// MaxSize returns the maximum allowed blob size in bytes.
func (s *Store) MaxSize() int64 { return s.maxSize }

// IsValidSHA256 reports whether sum is a canonical 64-character lowercase hex
// SHA-256 digest.
func IsValidSHA256(sum string) bool {
	if len(sum) != 64 {
		return false
	}
	for i := 0; i < len(sum); i++ {
		c := sum[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// Path returns the filesystem path for a canonical SHA-256 hex digest.
func (s *Store) Path(sha256Hex string) (string, error) {
	if !IsValidSHA256(sha256Hex) {
		return "", fmt.Errorf("%w: %q", ErrInvalidHash, sha256Hex)
	}
	return filepath.Join(s.sha256Dir, sha256Hex[:2], sha256Hex), nil
}

// Has reports whether a regular blob file exists for sha256Hex.
func (s *Store) Has(sha256Hex string) bool {
	p, err := s.Path(sha256Hex)
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// Stat returns the byte size of an existing blob or os.ErrNotExist if absent.
func (s *Store) Stat(sha256Hex string) (int64, error) {
	p, err := s.Path(sha256Hex)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("blobstore: %s is not a regular file", sha256Hex)
	}
	return info.Size(), nil
}

// Open opens an existing blob for reading.
func (s *Store) Open(sha256Hex string) (*os.File, error) {
	p, err := s.Path(sha256Hex)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// ReadBytes reads the full contents of an existing blob.
func (s *Store) ReadBytes(sha256Hex string) ([]byte, error) {
	p, err := s.Path(sha256Hex)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// PutBytes stores an in-memory byte slice, avoiding temp-file creation when the
// blob already exists on disk.
func (s *Store) PutBytes(data []byte) (string, int64, error) {
	if int64(len(data)) > s.maxSize {
		return "", 0, fmt.Errorf("%w: size %d exceeds limit %d", ErrTooLarge, len(data), s.maxSize)
	}
	digest := sha256.Sum256(data)
	sum := hex.EncodeToString(digest[:])
	if s.Has(sum) {
		return sum, int64(len(data)), nil
	}
	return s.Put(bytes.NewReader(data))
}

// Put streams r to a temporary file under <home>/blobs/tmp/, computes its
// SHA-256 digest and byte size while enforcing MaxSize, fsyncs, marks it
// read-only (0444), and atomically renames it into place. Existing blobs are
// never rewritten.
func (s *Store) Put(r io.Reader) (string, int64, error) {
	return s.PutVerified(r, "")
}

// PutVerified behaves like Put and, when expectedSHA256 is non-empty, verifies
// the streamed digest before persisting anything outside <home>/blobs/tmp/.
func (s *Store) PutVerified(r io.Reader, expectedSHA256 string) (string, int64, error) {
	if r == nil {
		return "", 0, errors.New("blobstore: reader is nil")
	}
	if expectedSHA256 != "" && !IsValidSHA256(expectedSHA256) {
		return "", 0, fmt.Errorf("%w: %q", ErrInvalidHash, expectedSHA256)
	}
	if err := os.MkdirAll(s.tmpDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("blobstore: ensure tmp directory: %w", err)
	}
	tmp, err := os.CreateTemp(s.tmpDir, "blob-*")
	if err != nil {
		return "", 0, fmt.Errorf("blobstore: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Chmod(tmpPath, 0o600)
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(r, s.maxSize+1))
	if err != nil {
		return "", 0, fmt.Errorf("blobstore: write temp file: %w", err)
	}
	if written > s.maxSize {
		return "", 0, fmt.Errorf("%w: exceeds limit %d bytes", ErrTooLarge, s.maxSize)
	}

	sum := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA256 != "" && sum != expectedSHA256 {
		return "", 0, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedSHA256, sum)
	}
	dest, err := s.Path(sum)
	if err != nil {
		return "", 0, err
	}

	// Fast-path dedupe before fsyncing if the immutable blob already exists.
	if info, statErr := os.Stat(dest); statErr == nil && info.Mode().IsRegular() {
		if err := tmp.Close(); err != nil {
			return "", 0, fmt.Errorf("blobstore: close temp file: %w", err)
		}
		closed = true
		return sum, written, nil
	}

	if err := tmp.Sync(); err != nil {
		return "", 0, fmt.Errorf("blobstore: sync temp file: %w", err)
	}
	if err := tmp.Chmod(0o444); err != nil {
		return "", 0, fmt.Errorf("blobstore: chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("blobstore: close temp file: %w", err)
	}
	closed = true

	shard := shardIndex(sum)
	s.shardMu[shard].Lock()
	defer s.shardMu[shard].Unlock()

	if info, statErr := os.Stat(dest); statErr == nil && info.Mode().IsRegular() {
		// Another goroutine wrote the identical immutable blob while we streamed.
		return sum, written, nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", 0, fmt.Errorf("blobstore: create shard directory: %w", err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return "", 0, fmt.Errorf("blobstore: commit blob: %w", err)
	}
	committed = true
	return sum, written, nil
}

func shardIndex(sum string) uint8 {
	return (hexNibble(sum[0]) << 4) | hexNibble(sum[1])
}

func hexNibble(c byte) uint8 {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	return c - 'a' + 10
}
