// Package leaderboard ranks users by count and renders the result.
package leaderboard

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/bwmarrin/discordgo"
	"github.com/rivo/uniseg"
)

// Discord's limits on the lengths of embed fields. Lengths are measured in
// UTF-16 code units, which is never less than the number of characters.
const (
	maxTitleLength       = 256
	maxDescriptionLength = 4096
)

const (
	titlePrefix = "Leaderboard for “"
	titleSuffix = "”"
	ellipsis    = "…"
)

// medals are shown instead of a number for the first places.
var medals = [...]string{"🥇", "🥈", "🥉"}

// markdownEscaper escapes the characters that Discord treats as inline
// markdown, as part of a mention, custom emoji or link.
var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", `*`, `\*`, `_`, `\_`, `~`, `\~`, `|`, `\|`,
	`<`, `\<`, `>`, `\>`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`,
	`:`, `\:`, `@`, `\@`, `#`, `\#`,
)

// Entry is one row of the leaderboard.
type Entry struct {
	UserID string
	Count  int
}

// Top returns at most limit entries, ordered from highest to lowest count.
// Users with equal counts are ordered by user ID. Counts below 1 are skipped,
// and a limit of 0 or less returns no entries.
func Top(counts map[string]int, limit int) []Entry {
	if limit <= 0 {
		return nil
	}

	entries := make([]Entry, 0, len(counts))
	for id, count := range counts {
		if count > 0 {
			entries = append(entries, Entry{UserID: id, Count: count})
		}
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.UserID, b.UserID))
	})
	return entries[:min(limit, len(entries))]
}

// Embed renders entries, which must already be in ranking order, as a Discord
// embed for word. The word is displayed literally, and shortened if it does
// not fit in the title. Trailing entries that would exceed Discord's limit on
// the description are left out; there is always room for at least 25.
func Embed(word string, entries []Entry) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       title(word),
		Description: description(entries),
	}
}

// title returns the embed title for word.
func title(word string) string {
	budget := maxTitleLength - utf16Len(titlePrefix+titleSuffix)

	escaped := markdownEscaper.Replace(word)
	if utf16Len(escaped) > budget {
		escaped = truncate(word, budget)
	}
	return titlePrefix + escaped + titleSuffix
}

// truncate escapes as much of word as fits in budget together with an
// ellipsis. It never splits an escape sequence or a user-perceived character.
func truncate(word string, budget int) string {
	budget -= utf16Len(ellipsis)

	var sb strings.Builder
	for graphemes := uniseg.NewGraphemes(word); graphemes.Next(); {
		escaped := markdownEscaper.Replace(graphemes.Str())
		budget -= utf16Len(escaped)
		if budget < 0 {
			break
		}
		sb.WriteString(escaped)
	}
	return sb.String() + ellipsis
}

// description returns one line per entry, as far as they fit, or a friendly
// message if there are none.
func description(entries []Entry) string {
	if len(entries) == 0 {
		return "Nobody has said it yet. Be the first!"
	}

	var sb strings.Builder
	budget := maxDescriptionLength
	for i, entry := range entries {
		rank := fmt.Sprintf("**%d.**", i+1)
		if i < len(medals) {
			rank = medals[i]
		}
		unit := "times"
		if entry.Count == 1 {
			unit = "time"
		}
		user := discordgo.User{ID: entry.UserID}
		line := fmt.Sprintf("%s %s: %d %s", rank, user.Mention(), entry.Count, unit)
		if i > 0 {
			line = "\n" + line
		}
		budget -= utf16Len(line)
		if budget < 0 {
			break
		}
		sb.WriteString(line)
	}
	return sb.String()
}

// utf16Len returns the length of s in UTF-16 code units.
func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}
