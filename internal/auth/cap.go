package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const contentKeyBytes = 32
const contentSigChars = 32

// SignContentCap produces "{exp}.{sig}" per platform-v2 §4.4 where sig is the
// first 32 characters of base64url(HMAC-SHA256(key, "content|"+artifactID+"|"+exp)).
func SignContentCap(key []byte, artifactID string, expiresAt time.Time) string {
	expStr := strconv.FormatInt(expiresAt.Unix(), 10)
	sig := computeContentSig(key, artifactID, expStr)
	return expStr + "." + sig
}

// VerifyContentCap validates capToken against artifactID and now using
// constant-time MAC comparison.
func VerifyContentCap(key []byte, capToken, artifactID string, now time.Time) bool {
	if len(key) == 0 || artifactID == "" || capToken == "" {
		return false
	}
	dot := strings.IndexByte(capToken, '.')
	if dot <= 0 || dot != strings.LastIndexByte(capToken, '.') {
		return false
	}
	expStr := capToken[:dot]
	sig := capToken[dot+1:]
	if len(sig) != contentSigChars {
		return false
	}
	// Require strictly base-10 digits (no sign or whitespace).
	for i := 0; i < len(expStr); i++ {
		if expStr[i] < '0' || expStr[i] > '9' {
			return false
		}
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 {
		return false
	}
	expected := computeContentSig(key, artifactID, expStr)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return false
	}
	return now.Unix() < exp
}

func computeContentSig(key []byte, artifactID, expStr string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("content|"))
	mac.Write([]byte(artifactID))
	mac.Write([]byte("|"))
	mac.Write([]byte(expStr))
	encoded := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(encoded) < contentSigChars {
		return encoded
	}
	return encoded[:contentSigChars]
}

// SignDownloadCap produces "{exp}.{sig}" for a signed export download URL
// (/dl/{cap}/{artifactId}/{fileName}) using HMAC-SHA256 with a distinct "dl|"
// domain separator.
func SignDownloadCap(key []byte, artifactID, fileName string, expiresAt time.Time) string {
	expStr := strconv.FormatInt(expiresAt.Unix(), 10)
	sig := computeDownloadSig(key, artifactID, fileName, expStr)
	return expStr + "." + sig
}

// VerifyDownloadCap validates a download capability token for (artifactID, fileName)
// against now using constant-time MAC comparison.
func VerifyDownloadCap(key []byte, capToken, artifactID, fileName string, now time.Time) bool {
	if len(key) == 0 || artifactID == "" || fileName == "" || capToken == "" {
		return false
	}
	dot := strings.IndexByte(capToken, '.')
	if dot <= 0 || dot != strings.LastIndexByte(capToken, '.') {
		return false
	}
	expStr := capToken[:dot]
	sig := capToken[dot+1:]
	if len(sig) != contentSigChars {
		return false
	}
	for i := 0; i < len(expStr); i++ {
		if expStr[i] < '0' || expStr[i] > '9' {
			return false
		}
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 {
		return false
	}
	expected := computeDownloadSig(key, artifactID, fileName, expStr)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return false
	}
	return now.Unix() < exp
}

func computeDownloadSig(key []byte, artifactID, fileName, expStr string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("dl|"))
	mac.Write([]byte(artifactID))
	mac.Write([]byte("|"))
	mac.Write([]byte(fileName))
	mac.Write([]byte("|"))
	mac.Write([]byte(expStr))
	encoded := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(encoded) < contentSigChars {
		return encoded
	}
	return encoded[:contentSigChars]
}

// EnsureContentKey loads <homeDir>/content.key if present (verifying length 32)
// or generates a fresh 32-byte key with 0600 permissions.
func EnsureContentKey(homeDir string) ([]byte, error) {
	keyPath := filepath.Join(homeDir, "content.key")
	data, err := os.ReadFile(keyPath)
	if err == nil {
		if len(data) != contentKeyBytes {
			return nil, fmt.Errorf("auth: %s has invalid length %d (want %d)", keyPath, len(data), contentKeyBytes)
		}
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("auth: read content key: %w", err)
	}
	key := make([]byte, contentKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("auth: generate content key: %w", err)
	}
	if err := WriteSecretFileAtomic(keyPath, key); err != nil {
		return nil, fmt.Errorf("auth: write content key: %w", err)
	}
	return key, nil
}

// WriteSecretFileAtomic writes secret bytes atomically with strict 0600 mode.
func WriteSecretFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".studio-secret-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	committed = true
	return nil
}
