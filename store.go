package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/sreenivas-sadhu-prabhakara/detention-demurrage-claim-capturer/internal/detention"
)

// Store keeps the book in memory and on disk in one plain JSON file, and the
// gate photos as files in a folder beside it named after their SHA-256.
//
// Writes go to a temporary file in the same directory and are then renamed
// over the old one, so a crash or a full disk leaves the previous good file
// intact rather than half of a new one.
type Store struct {
	mu   sync.RWMutex
	path string
	book *detention.Book
}

// photoTypes are the image formats a phone camera produces and a browser can
// show back; anything else is refused.
var photoTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// OpenStore loads the data file, or starts an empty book if there is not one
// yet. Nothing is created until something is saved.
func OpenStore(path string) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("data file %s: %w", path, err)
	}
	s := &Store{path: absolute, book: detention.New()}
	raw, err := os.ReadFile(absolute)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(raw) == 0 {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the data file %s: %w", absolute, err)
	}
	loaded := detention.New()
	if err := json.Unmarshal(raw, loaded); err != nil {
		return nil, fmt.Errorf("the data file %s is not valid JSON: %w", absolute, err)
	}
	loaded.Normalise()
	s.book = loaded
	return s, nil
}

// Path is where the data file lives.
func (s *Store) Path() string { return s.path }

// PhotoDir is where gate photos are kept.
func (s *Store) PhotoDir() string { return s.path + ".photos" }

// Read runs fn against the book under a read lock.
func (s *Store) Read(fn func(b *detention.Book)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.book)
}

// Write runs fn against a copy of the book and, if fn succeeds, keeps the copy
// and saves it. A rejected edit leaves both memory and disk as they were.
func (s *Store) Write(fn func(b *detention.Book) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(s.book)
	if err != nil {
		return err
	}
	draft := detention.New()
	if err := json.Unmarshal(raw, draft); err != nil {
		return err
	}
	if err := fn(draft); err != nil {
		return err
	}
	out, err := json.MarshalIndent(draft, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode the book: %w", err)
	}
	if err := writeAtomic(s.path, append(out, '\n')); err != nil {
		return err
	}
	s.book = draft
	return nil
}

// SavePhoto stores an image under its SHA-256 and returns the hash. The same
// photo sent twice is stored once. The hash goes on the gate record, so a
// photo swapped on disk afterwards no longer matches the claim.
func (s *Store) SavePhoto(raw []byte) (string, error) {
	ext, ok := photoTypes[http.DetectContentType(raw)]
	if !ok {
		return "", errors.New("the photo must be a JPEG, PNG or WebP image")
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	target := filepath.Join(s.PhotoDir(), hash+ext)
	if _, err := os.Stat(target); err == nil {
		return hash, nil
	}
	if err := writeAtomic(target, raw); err != nil {
		return "", err
	}
	return hash, nil
}

// PhotoPath finds the stored file for a hash.
func (s *Store) PhotoPath(hash string) (string, bool) {
	if !detention.IsPhotoHash(hash) {
		return "", false
	}
	for _, ext := range photoTypes {
		p := filepath.Join(s.PhotoDir(), hash+ext)
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// writeAtomic writes a file owner-only via a temporary file and a rename.
func writeAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("could not write beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // harmless once the rename has happened

	// Customer names, vehicle numbers and positions: readable by the owner only.
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("could not set permissions on %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("could not flush %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("could not close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("could not replace %s: %w", path, err)
	}
	return nil
}
