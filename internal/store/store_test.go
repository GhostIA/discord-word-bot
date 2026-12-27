package store

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

// openTemp opens a store at a new path and closes it when the test ends.
func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "counts.db")
	s, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, s.Close()) })
	return s, path
}

// add records n for one user without moving a cursor.
func add(s *Store, guildID, word, userID string, n int) error {
	return s.Record(guildID, word, "c1", 0, map[string]int{userID: n})
}

func requireCounts(t *testing.T, s *Store, guildID, word string, want map[string]int) {
	t.Helper()
	got, err := s.Counts(guildID, word)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestOpenCreatesPrivateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	path := filepath.Join(dir, "counts.db")

	s, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	for p, want := range map[string]os.FileMode{filepath.Dir(dir): 0o700, dir: 0o700, path: 0o600} {
		info, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), p)
	}
}

func TestOpenLocked(t *testing.T) {
	s, path := openTemp(t)

	_, err := Open(path)
	require.ErrorIs(t, err, bolterrors.ErrTimeout)
	require.ErrorContains(t, err, "in use")

	require.NoError(t, s.Close())
	again, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, again.Close())
}

func TestOpenInvalidFile(t *testing.T) {
	tests := map[string][]byte{
		"short text":  []byte("not a database\n"),
		"large zeros": make([]byte, 64<<10),
		"large text":  bytes.Repeat([]byte("not a database\n"), 8<<10),
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "counts.db")
			require.NoError(t, os.WriteFile(path, content, 0o600))

			s, err := Open(path)
			require.Error(t, err)
			require.Nil(t, s)

			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(content, got), "file was modified")
		})
	}
}

func TestOpenTruncatedFile(t *testing.T) {
	s, path := openTemp(t)
	for range 20 {
		require.NoError(t, add(s, "g1", "word", "u1", 1))
	}
	require.NoError(t, s.Close())
	content, err := os.ReadFile(path)
	require.NoError(t, err)

	pageSize := os.Getpagesize()
	for _, size := range []int{1, pageSize, 2 * pageSize, 3 * pageSize, 4 * pageSize} {
		require.Less(t, size, len(content))
		truncated := content[:size]
		path := filepath.Join(t.TempDir(), "counts.db")
		require.NoError(t, os.WriteFile(path, truncated, 0o600))

		_, err := Open(path)
		require.Error(t, err, "size %d", size)

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.True(t, bytes.Equal(truncated, got), "file was modified")
	}
}

func TestOpenEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "counts.db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	s, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, s.Close())
}

func TestOpenParentIsFile(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(parent, nil, 0o600))

	_, err := Open(filepath.Join(parent, "counts.db"))
	require.Error(t, err)
}

func TestPersistence(t *testing.T) {
	s, path := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u1", 2))
	require.NoError(t, s.Close())

	s, err := Open(path)
	require.NoError(t, err)
	defer s.Close()
	requireCounts(t, s, "g1", "word", map[string]int{"u1": 2})
	require.NoError(t, add(s, "g1", "word", "u1", 3))
	requireCounts(t, s, "g1", "word", map[string]int{"u1": 5})
}

func TestSeparation(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u1", 1))
	require.NoError(t, add(s, "g1", "word", "u2", 2))
	require.NoError(t, add(s, "g1", "other", "u1", 3))
	require.NoError(t, add(s, "g2", "word", "u1", 4))

	requireCounts(t, s, "g1", "word", map[string]int{"u1": 1, "u2": 2})
	requireCounts(t, s, "g1", "other", map[string]int{"u1": 3})
	requireCounts(t, s, "g2", "word", map[string]int{"u1": 4})
}

func TestCountsUnknown(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u1", 1))

	// requireCounts distinguishes an empty map from a nil one.
	requireCounts(t, s, "g2", "word", map[string]int{})
	requireCounts(t, s, "g1", "other", map[string]int{})
	requireCounts(t, s, "", "word", map[string]int{})
	requireCounts(t, s, "g1", "", map[string]int{})
}

func TestWordCaseIsIgnored(t *testing.T) {
	s, _ := openTemp(t)
	for _, word := range []string{"straße", "STRASSE", "Straße"} {
		require.NoError(t, add(s, "g1", word, "u1", 1))
	}
	requireCounts(t, s, "g1", "strasse", map[string]int{"u1": 3})
}

func TestWordKeyIgnoresCaseOfEveryRune(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if f := unicode.SimpleFold(r); f != r {
			assert.Equal(t, wordKey(string(r)), wordKey(string(f)), "%U and %U", r, f)
		}
	}
}

func TestWordKeyNormalizesAccents(t *testing.T) {
	assert.Equal(t, wordKey("caf\u00e9"), wordKey("CAFE\u0301"))
}

func TestRecordInvalidArguments(t *testing.T) {
	tests := map[string]struct {
		guildID, word, userID string
		n                     int
	}{
		"empty guild": {"", "word", "u1", 1},
		"empty word":  {"g1", "", "u1", 1},
		"empty user":  {"g1", "word", "", 1},
		"zero n":      {"g1", "word", "u1", 0},
		"negative n":  {"g1", "word", "u1", -1},
	}
	s, _ := openTemp(t)
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			require.Error(t, add(s, tt.guildID, tt.word, tt.userID, tt.n))
		})
	}
	requireCounts(t, s, "g1", "word", map[string]int{})
}

func TestRecordOverflow(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u1", math.MaxInt))
	require.ErrorContains(t, add(s, "g1", "word", "u1", 1), "overflow")
	requireCounts(t, s, "g1", "word", map[string]int{"u1": math.MaxInt})
}

func TestConcurrentRecords(t *testing.T) {
	const workers, adds = 8, 10
	s, _ := openTemp(t)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range adds {
				assert.NoError(t, add(s, "g1", "Word", "u1", 1))
				_, err := s.Counts("g1", "word")
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()

	requireCounts(t, s, "g1", "word", map[string]int{"u1": workers * adds})
}

func TestInvalidStoredCount(t *testing.T) {
	tests := map[string][]byte{
		"empty":        {},
		"too short":    {1, 2, 3},
		"too long":     make([]byte, countSize+1),
		"out of range": bytes.Repeat([]byte{0xff}, countSize),
	}
	for name, value := range tests {
		t.Run(name, func(t *testing.T) {
			s, _ := openTemp(t)
			require.NoError(t, add(s, "g1", "word", "u1", 1))
			require.NoError(t, s.db.Update(func(tx *bolt.Tx) error {
				return tx.Bucket([]byte("g1")).Bucket(wordKey("word")).Put([]byte("u1"), value)
			}))

			_, err := s.Counts("g1", "word")
			require.ErrorContains(t, err, "invalid stored count")
			require.ErrorContains(t, add(s, "g1", "word", "u1", 1), "invalid stored count")
		})
	}
}

func TestClose(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, s.Close())
	require.NoError(t, s.Close())

	require.ErrorIs(t, add(s, "g1", "word", "u1", 1), bolterrors.ErrDatabaseNotOpen)
	_, err := s.Counts("g1", "word")
	require.ErrorIs(t, err, bolterrors.ErrDatabaseNotOpen)

	var none *Store
	require.NoError(t, none.Close())
	require.NoError(t, new(Store).Close())
}

func TestOpenUnusablePath(t *testing.T) {
	dir := t.TempDir()
	tests := map[string]string{
		"directory":     dir,
		"name too long": filepath.Join(dir, strings.Repeat("x", 5000)),
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			s, err := Open(path)
			require.Error(t, err)
			require.Nil(t, s)
		})
	}
}

// TestRecordFailureKeepsCounts checks that a refused write changes nothing.
func TestRecordFailureKeepsCounts(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u1", 2))

	tooLong := strings.Repeat("u", bolt.MaxKeySize+1)
	require.ErrorIs(t, add(s, "g1", "word", tooLong, 1), bolterrors.ErrKeyTooLarge)
	requireCounts(t, s, "g1", "word", map[string]int{"u1": 2})
}

func requireCursor(t *testing.T, s *Store, guildID, word, channelID string, want uint64) {
	t.Helper()
	got, err := s.Cursor(guildID, word, channelID)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestCursor(t *testing.T) {
	s, path := openTemp(t)
	requireCursor(t, s, "g1", "word", "c1", 0)

	require.NoError(t, s.Record("g1", "word", "c1", 20, map[string]int{"u1": 1, "u2": 2}))
	requireCounts(t, s, "g1", "word", map[string]int{"u1": 1, "u2": 2})
	requireCursor(t, s, "g1", "Word", "c1", 20)

	// Other channels, words and guilds are separate.
	requireCursor(t, s, "g1", "word", "c2", 0)
	requireCursor(t, s, "g1", "other", "c1", 0)
	requireCursor(t, s, "g2", "word", "c1", 0)

	// Counts are optional, and the cursor never goes back.
	require.NoError(t, s.Record("g1", "word", "c1", 30, nil))
	require.NoError(t, s.Record("g1", "word", "c1", 25, map[string]int{"u1": 1}))
	requireCursor(t, s, "g1", "word", "c1", 30)
	requireCounts(t, s, "g1", "word", map[string]int{"u1": 2, "u2": 2})

	require.NoError(t, s.Close())
	s, err := Open(path)
	require.NoError(t, err)
	defer s.Close()
	requireCursor(t, s, "g1", "word", "c1", 30)
}

// TestRecordIsAtomic checks that a failure stores neither counts nor cursor.
func TestRecordIsAtomic(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, add(s, "g1", "word", "u2", math.MaxInt))

	require.ErrorContains(t, s.Record("g1", "word", "c1", 10, map[string]int{"u1": 1, "u2": 1}), "overflow")
	requireCounts(t, s, "g1", "word", map[string]int{"u2": math.MaxInt})
	requireCursor(t, s, "g1", "word", "c1", 0)

	require.Error(t, s.Record("g1", "word", "", 10, nil), "empty channel ID")
}

func TestInvalidStoredCursor(t *testing.T) {
	s, _ := openTemp(t)
	require.NoError(t, s.Record("g1", "word", "c1", 1, nil))
	require.NoError(t, s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(cursorsKey).Bucket([]byte("g1")).Bucket(wordKey("word")).Put([]byte("c1"), []byte{1})
	}))
	_, err := s.Cursor("g1", "word", "c1")
	require.ErrorContains(t, err, "invalid stored cursor")
	require.ErrorContains(t, s.Record("g1", "word", "c1", 2, nil), "invalid stored cursor")
}
