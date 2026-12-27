// Package store persists word counts.
//
// Counts live in a bbolt database as nested buckets: guild ID, then case-folded
// word, then user ID to a big-endian uint64. The cursors, which say how far each
// channel has been counted, are nested the same way under their own bucket.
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

	// cursorSize is the length in bytes of an encoded cursor.
	cursorSize = 8
)

// Store keeps counts per guild, word and user. It is safe for concurrent use.
type Store struct {
	db *bolt.DB
}

// cursorsKey names the top-level bucket with the cursors. The other top-level
// buckets are named after guild IDs, which are numbers.
var cursorsKey = []byte("cursors")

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

// Record adds counts, keyed by user ID, to the guild's counts for word. Each
// must be at least 1. In the same transaction it notes that the channel's
// messages up to the one with ID cursor are covered; a lower cursor than the
// recorded one changes nothing. The case of word is ignored.
func (s *Store) Record(guildID, word, channelID string, cursor uint64, counts map[string]int) error {
	switch {
	case guildID == "":
		return errors.New("record counts: empty guild ID")
	case word == "":
		return errors.New("record counts: empty word")
	case channelID == "":
		return errors.New("record counts: empty channel ID")
	}
	for userID, n := range counts {
		if userID == "" {
			return errors.New("record counts: empty user ID")
		}
		if n < 1 {
			return fmt.Errorf("record counts: count must be at least 1, got %d", n)
		}
	}

	err := s.db.Update(func(tx *bolt.Tx) error {
		if err := addCounts(tx, guildID, word, counts); err != nil {
			return err
		}
		return raiseCursor(tx, guildID, word, channelID, cursor)
	})
	if err != nil {
		return fmt.Errorf("record counts: %w", err)
	}
	return nil
}

func addCounts(tx *bolt.Tx, guildID, word string, counts map[string]int) error {
	if len(counts) == 0 {
		return nil
	}
	users, err := createBuckets(tx, []byte(guildID), wordKey(word))
	if err != nil {
		return err
	}
	for userID, n := range counts {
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
		if err := users.Put(key, encodeCount(count+n)); err != nil {
			return fmt.Errorf("user %s: %w", userID, err)
		}
	}
	return nil
}

func raiseCursor(tx *bolt.Tx, guildID, word, channelID string, cursor uint64) error {
	channels, err := createBuckets(tx, cursorsKey, []byte(guildID), wordKey(word))
	if err != nil {
		return err
	}
	key := []byte(channelID)
	old, err := decodeCursor(channels.Get(key))
	if err != nil {
		return fmt.Errorf("channel %s: %w", channelID, err)
	}
	if cursor <= old {
		return nil
	}
	return channels.Put(key, binary.BigEndian.AppendUint64(nil, cursor))
}

// Cursor returns the highest cursor recorded for the channel and word, or 0 if
// there is none.
func (s *Store) Cursor(guildID, word, channelID string) (uint64, error) {
	var cursor uint64
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(cursorsKey)
		for _, key := range [][]byte{[]byte(guildID), wordKey(word)} {
			if b == nil {
				return nil
			}
			b = b.Bucket(key)
		}
		if b == nil {
			return nil
		}
		var err error
		cursor, err = decodeCursor(b.Get([]byte(channelID)))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("read cursor of channel %s: %w", channelID, err)
	}
	return cursor, nil
}

// createBuckets returns the nested bucket at path, creating it if necessary.
func createBuckets(tx *bolt.Tx, path ...[]byte) (*bolt.Bucket, error) {
	b, err := tx.CreateBucketIfNotExists(path[0])
	for _, key := range path[1:] {
		if err != nil {
			break
		}
		b, err = b.CreateBucketIfNotExists(key)
	}
	if err != nil {
		return nil, fmt.Errorf("create bucket: %w", err)
	}
	return b, nil
}

// decodeCursor decodes a stored cursor. A missing one is 0.
func decodeCursor(v []byte) (uint64, error) {
	if v == nil {
		return 0, nil
	}
	if len(v) != cursorSize {
		return 0, fmt.Errorf("invalid stored cursor: got %d bytes, want %d", len(v), cursorSize)
	}
	return binary.BigEndian.Uint64(v), nil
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
