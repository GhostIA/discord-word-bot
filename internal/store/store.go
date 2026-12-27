// Package store persists word counts.
package store

import (
	"errors"

	bolt "go.etcd.io/bbolt"
)

// Store keeps counts per guild, word and user. It is safe for concurrent use.
type Store struct {
	db *bolt.DB
}

// Open opens the database at path, creating it if necessary.
func Open(path string) (*Store, error) {
	return nil, errors.New("store: not implemented")
}

// Add increases the user's count for word in the guild by n.
func (s *Store) Add(guildID, word, userID string, n int) error {
	return errors.New("store: not implemented")
}

// Counts returns the count of each user for word in the guild, keyed by user ID.
func (s *Store) Counts(guildID, word string) (map[string]int, error) {
	return nil, errors.New("store: not implemented")
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}
