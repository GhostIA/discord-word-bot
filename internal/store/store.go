// Package store persists word counts.
//
// Counts live in a bbolt database as nested buckets: guild ID, then case-folded
// word, then user ID to a big-endian uint64.
package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	dirMode  = 0o700
	fileMode = 0o600

	// lockTimeout bounds the wait for the file lock, so that a second running
	// instance fails instead of hanging.
	lockTimeout = time.Second

	// countSize is the length in bytes of an encoded count.
	countSize = 8
)

// Store keeps counts per guild, word and user. It is safe for concurrent use.
type Store struct {
	db *bolt.DB
}

// Open opens the database at path, creating it and any missing parent
// directories if necessary. It fails if another process has the database open
// or if the file is not a valid database.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	if err := checkComplete(path); err != nil {
		return nil, err
	}
	db, err := openBolt(path, false)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// openBolt opens the database at path with a bounded wait for its lock.
func openBolt(path string, readOnly bool) (*bolt.DB, error) {
	db, err := bolt.Open(path, fileMode, &bolt.Options{Timeout: lockTimeout, ReadOnly: readOnly})
	if errors.Is(err, bolterrors.ErrTimeout) {
		return nil, fmt.Errorf("database %q is in use, is another instance running?: %w", path, err)
	}
	if err != nil {
		return nil, fmt.Errorf("open database %q: %w", path, err)
	}
	return db, nil
}

// checkComplete returns an error if the file at path is a truncated database.
// Opening one for writing makes bbolt read past the end of its memory map,
// which crashes the process. A read-only open only reads the meta pages, so it
// can safely compare the recorded size with the actual one. A missing or empty
// file is fine, because bbolt initialises it.
func checkComplete(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Size() == 0 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check database: %w", err)
	}

	db, err := openBolt(path, true)
	if err != nil {
		return err
	}
	defer db.Close()

	return db.View(func(tx *bolt.Tx) error {
		// Stat again now that the lock is held.
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("check database: %w", err)
		}
		if info.Size() < tx.Size() {
			return fmt.Errorf("database %q is truncated: got %d bytes, want at least %d", path, info.Size(), tx.Size())
		}
		return nil
	})
}

// Add increases the user's count for word in the guild by n, which must be at
// least 1. The case of word is ignored.
func (s *Store) Add(guildID, word, userID string, n int) error {
	switch {
	case guildID == "":
		return errors.New("add count: empty guild ID")
	case word == "":
		return errors.New("add count: empty word")
	case userID == "":
		return errors.New("add count: empty user ID")
	case n < 1:
		return fmt.Errorf("add count: n must be at least 1, got %d", n)
	}

	err := s.db.Update(func(tx *bolt.Tx) error {
		guild, err := tx.CreateBucketIfNotExists([]byte(guildID))
		if err != nil {
			return fmt.Errorf("create guild bucket: %w", err)
		}
		users, err := guild.CreateBucketIfNotExists(wordKey(word))
		if err != nil {
			return fmt.Errorf("create word bucket: %w", err)
		}

		key := []byte(userID)
		count := 0
		if v := users.Get(key); v != nil {
			if count, err = decodeCount(v); err != nil {
				return fmt.Errorf("user %s: %w", userID, err)
			}
		}
		if count > math.MaxInt-n {
			return fmt.Errorf("user %s: count overflow", userID)
		}
		return users.Put(key, encodeCount(count+n))
	})
	if err != nil {
		return fmt.Errorf("add count: %w", err)
	}
	return nil
}

// Counts returns the count of each user for word in the guild, keyed by user
// ID. The case of word is ignored. The map is empty, not nil, if nothing has
// been counted.
func (s *Store) Counts(guildID, word string) (map[string]int, error) {
	counts := make(map[string]int)

	err := s.db.View(func(tx *bolt.Tx) error {
		guild := tx.Bucket([]byte(guildID))
		if guild == nil {
			return nil
		}
		users := guild.Bucket(wordKey(word))
		if users == nil {
			return nil
		}
		// k and v are only valid during the transaction; both are copied.
		return users.ForEach(func(k, v []byte) error {
			count, err := decodeCount(v)
			if err != nil {
				return fmt.Errorf("user %s: %w", k, err)
			}
			counts[string(k)] = count
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("read counts: %w", err)
	}
	return counts, nil
}

// Close closes the database, waiting for running transactions to finish. It
// may be called more than once, and on a nil Store.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}
	return nil
}

// wordKey returns the bucket name for word, which is the same for every casing
// and for composed and decomposed accents.
func wordKey(word string) []byte {
	// cases.Fold swaps the case of Cherokee letters instead of folding them,
	// so they need to have the same case beforehand.
	word = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cherokee, r) {
			return unicode.ToUpper(r)
		}
		return r
	}, word)
	return norm.NFC.Bytes([]byte(cases.Fold().String(word)))
}

// encodeCount encodes a non-negative count.
func encodeCount(count int) []byte {
	return binary.BigEndian.AppendUint64(make([]byte, 0, countSize), uint64(count))
}

// decodeCount is the inverse of encodeCount.
func decodeCount(b []byte) (int, error) {
	if len(b) != countSize {
		return 0, fmt.Errorf("invalid stored count: got %d bytes, want %d", len(b), countSize)
	}
	count := binary.BigEndian.Uint64(b)
	if count > math.MaxInt {
		return 0, fmt.Errorf("invalid stored count: %d is out of range", count)
	}
	return int(count), nil
}
