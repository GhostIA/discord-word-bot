package leaderboard

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTop(t *testing.T) {
	tests := []struct {
		name   string
		counts map[string]int
		limit  int
		want   []Entry
	}{
		{
			name:   "orders by count descending",
			counts: map[string]int{"a": 1, "b": 3, "c": 2},
			limit:  10,
			want:   []Entry{{"b", 3}, {"c", 2}, {"a", 1}},
		},
		{
			name:   "breaks ties by user ID ascending",
			counts: map[string]int{"c": 2, "a": 2, "d": 5, "b": 2},
			limit:  10,
			want:   []Entry{{"d", 5}, {"a", 2}, {"b", 2}, {"c", 2}},
		},
		{
			name:   "applies the limit after sorting",
			counts: map[string]int{"a": 1, "b": 3, "c": 2},
			limit:  2,
			want:   []Entry{{"b", 3}, {"c", 2}},
		},
		{
			name:   "skips counts below one",
			counts: map[string]int{"a": 0, "b": -4, "c": 1},
			limit:  10,
			want:   []Entry{{"c", 1}},
		},
		{name: "zero limit", counts: map[string]int{"a": 1}, limit: 0},
		{name: "negative limit", counts: map[string]int{"a": 1}, limit: -1},
		{name: "empty counts", counts: map[string]int{}, limit: 10},
		{name: "nil counts", limit: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Top(tt.counts, tt.limit)
			if len(tt.want) == 0 {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEmbedDescription(t *testing.T) {
	tests := []struct {
		name   string
		counts map[string]int
		want   string
	}{
		{name: "empty", want: "Nobody has said it yet. Be the first!"},
		{name: "singular", counts: map[string]int{"a": 1}, want: "🥇 <@a>: 1 time"},
		{
			name:   "medals then numbers",
			counts: map[string]int{"a": 9, "b": 7, "c": 7, "d": 2, "e": 1},
			want: "🥇 <@a>: 9 times\n🥈 <@b>: 7 times\n🥉 <@c>: 7 times\n" +
				"**4.** <@d>: 2 times\n**5.** <@e>: 1 time",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Embed("hello", Top(tt.counts, 25)).Description)
		})
	}
}

func TestEmbedTitle(t *testing.T) {
	// The prefix and suffix take 18 of the 256 characters.
	const budget = 238

	tests := []struct {
		name string
		word string
		want string // The word as it should appear in the title.
	}{
		{"plain", "hello", "hello"},
		{"non-ASCII", "żółć", "żółć"},
		{"bold and italic", "**a**_b_", `\*\*a\*\*\_b\_`},
		{"code, strike and spoiler", "`a`~~b~~||c||", "\\`a\\`\\~\\~b\\~\\~\\|\\|c\\|\\|"},
		{"backslash", `a\*`, `a\\\*`},
		{"link", "[a](https://example.com)", `\[a\]\(https\://example.com\)`},
		{"mention", "<@a>", `\<\@a\>`},
		{"exactly fits", strings.Repeat("a", budget), strings.Repeat("a", budget)},
		{"too long", strings.Repeat("a", budget+1), strings.Repeat("a", budget-1) + "…"},
		{"too long once escaped", strings.Repeat("*", 200), strings.Repeat(`\*`, 118) + "…"},
		{"long emoji stay whole", strings.Repeat("👍🏽", 100), strings.Repeat("👍🏽", 59) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Embed(tt.word, nil).Title
			assert.Equal(t, "Leaderboard for “"+tt.want+"”", got)
			assert.LessOrEqual(t, utf16Len(got), 256)
		})
	}
}

func TestEmbedStaysWithinDescriptionLimit(t *testing.T) {
	counts := make(map[string]int)
	for i := range 200 {
		// As long as the largest possible 64-bit ID.
		counts[fmt.Sprintf("%020d", i)] = math.MaxInt
	}

	t.Run("25 entries all fit", func(t *testing.T) {
		got := Embed("hello", Top(counts, 25)).Description
		assert.Len(t, strings.Split(got, "\n"), 25)
		assert.LessOrEqual(t, utf16Len(got), 4096)
	})

	t.Run("excess entries are left out whole", func(t *testing.T) {
		got := Embed("hello", Top(counts, 200)).Description
		assert.LessOrEqual(t, utf16Len(got), 4096)

		lines := strings.Split(got, "\n")
		assert.Greater(t, len(lines), 25)
		assert.Less(t, len(lines), 200)
		for _, line := range lines {
			assert.True(t, strings.HasSuffix(line, " times"), "line is cut off: %q", line)
		}
	})
}
