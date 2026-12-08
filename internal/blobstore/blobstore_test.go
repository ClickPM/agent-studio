package blobstore_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
)

func TestPutHasOpenPathAndPermissions(t *testing.T) {
	home := t.TempDir()
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("hello content-addressed world\x00\xff\xfe")
	wantDigest := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantDigest[:])

	if bs.Has(wantHex) {
		t.Fatal("Has returned true before Put")
	}

	gotHex, gotSize, err := bs.Put(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if gotHex != wantHex {
		t.Fatalf("sha256 = %q, want %q", gotHex, wantHex)
	}
	if gotSize != int64(len(payload)) {
		t.Fatalf("size = %d, want %d", gotSize, len(payload))
	}
	if !bs.Has(gotHex) {
		t.Fatal("Has returned false after Put")
	}

	p, err := bs.Path(gotHex)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(home, "blobs", "sha256", wantHex[:2], wantHex)
	if p != wantPath {
		t.Fatalf("Path = %q, want %q", p, wantPath)
	}

	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o444 {
		t.Fatalf("blob permissions = %#o, want 0444", perm)
	}

	f, err := bs.Open(gotHex)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	readBack, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readBack, payload) {
		t.Fatalf("Open read %q, want %q", readBack, payload)
	}

	tmpEntries, err := os.ReadDir(filepath.Join(home, "blobs", "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("tmp dir not clean after Put: %v", tmpEntries)
	}
}

func TestPutDedupesWithoutRewrite(t *testing.T) {
	home := t.TempDir()
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("immutable dedupe payload")
	sum1, size1, err := bs.Put(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	p, err := bs.Path(sum1)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	infoBefore, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}

	sum2, size2, err := bs.Put(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if sum2 != sum1 || size2 != size1 {
		t.Fatalf("second Put = (%q, %d), want (%q, %d)", sum2, size2, sum1, size1)
	}
	infoAfter, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(infoBefore, infoAfter) {
		t.Fatal("deduped Put replaced the existing file inode")
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("deduped Put changed mtime: before=%v after=%v", infoBefore.ModTime(), infoAfter.ModTime())
	}

	sum3, size3, err := bs.PutBytes(data)
	if err != nil || sum3 != sum1 || size3 != size1 {
		t.Fatalf("PutBytes = (%q, %d, %v)", sum3, size3, err)
	}
}

func TestPutEnforcesMaxSizeAndCleansTemp(t *testing.T) {
	home := t.TempDir()
	bs, err := blobstore.NewWithMaxSize(home, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Exact limit succeeds.
	exact := bytes.Repeat([]byte("a"), 16)
	if _, size, err := bs.Put(bytes.NewReader(exact)); err != nil || size != 16 {
		t.Fatalf("exact limit Put = (%d, %v), want (16, nil)", size, err)
	}

	// One byte over fails with ErrTooLarge and leaves no temp file.
	over := bytes.Repeat([]byte("b"), 17)
	if _, _, err := bs.Put(bytes.NewReader(over)); !errors.Is(err, blobstore.ErrTooLarge) {
		t.Fatalf("oversize Put err = %v, want ErrTooLarge", err)
	}
	if _, _, err := bs.PutBytes(over); !errors.Is(err, blobstore.ErrTooLarge) {
		t.Fatalf("oversize PutBytes err = %v, want ErrTooLarge", err)
	}

	tmpEntries, err := os.ReadDir(filepath.Join(home, "blobs", "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("tmp dir leaked after rejected Put: %v", tmpEntries)
	}
}

func TestInvalidHashRejected(t *testing.T) {
	bs, err := blobstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "abc", "../etc/passwd", string(bytes.Repeat([]byte("A"), 64)), string(bytes.Repeat([]byte("g"), 64))} {
		if bs.Has(bad) {
			t.Errorf("Has(%q) = true, want false", bad)
		}
		if _, err := bs.Path(bad); !errors.Is(err, blobstore.ErrInvalidHash) {
			t.Errorf("Path(%q) err = %v, want ErrInvalidHash", bad, err)
		}
		if _, err := bs.Open(bad); !errors.Is(err, blobstore.ErrInvalidHash) {
			t.Errorf("Open(%q) err = %v, want ErrInvalidHash", bad, err)
		}
	}
}

func TestPutEmptyAndConcurrentSameContent(t *testing.T) {
	home := t.TempDir()
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}

	emptyHex, emptySize, err := bs.Put(bytes.NewReader(nil))
	if err != nil || emptySize != 0 || emptyHex != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("empty Put = (%q, %d, %v)", emptyHex, emptySize, err)
	}

	payload := []byte("concurrent identical payload")
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	hashes := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sum, size, err := bs.Put(bytes.NewReader(payload))
			if err != nil {
				errs <- err
				return
			}
			if size != int64(len(payload)) {
				errs <- errors.New("unexpected size")
				return
			}
			hashes <- sum
		}()
	}
	wg.Wait()
	close(errs)
	close(hashes)
	for err := range errs {
		t.Fatal(err)
	}
	var first string
	for h := range hashes {
		if first == "" {
			first = h
		} else if h != first {
			t.Fatalf("mismatched hash %q vs %q", h, first)
		}
	}
	got, err := bs.ReadBytes(first)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("ReadBytes = (%q, %v)", got, err)
	}
}
