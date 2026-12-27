// Package counter counts occurrences of a word in text.
package counter

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// fold is shared between goroutines, which is safe because the Caser returned
// by cases.Fold is documented to be stateless.
var fold = cases.Fold()

// lookalikes removes differences that a reader cannot see but that would
// prevent a match. Like fold, it is safe for concurrent use.
var lookalikes = strings.NewReplacer(
	"\u2019", "'", // Typographic apostrophe, which phones often type.
	"\u202f", " ", // Narrow no-break space, which Unicode joins to words.
	"\ufe0e", "", // Text variation selector.
	"\ufe0f", "", // Emoji variation selector.
	"\u00ad", "", // Soft hyphen.
	"\u200e", "", // Left-to-right mark.
	"\u200f", "", // Right-to-left mark.
	"\u2060", "", // Word joiner.
	"\ufeff", "", // Byte order mark.
	"\u200b", "", // Zero-width space.
	"\u2066", "", // Left-to-right isolate.
	"\u2067", "", // Right-to-left isolate.
	"\u2068", "", // First strong isolate.
	"\u2069", "", // Pop directional isolate.
	`\_`, "_", // Underscore escaped in Discord markdown.
)

// unspoken matches the parts of a raw Discord message that nobody typed as
// words: markup tokens and links. A link ends before an unmatched ")", so that
// only the URL of a masked link like [text](https://example.com) is matched,
// and before "|" and "`", so that it does not run past a spoiler or code.
var unspoken = regexp.MustCompile(strings.Join([]string{
	`<a?:\w+:\d+>`,            // Custom emoji.
	`</[^<>:]+:\d+>`,          // Slash command mention.
	`<(?:@[!&]?|#)\d+>`,       // User, role or channel mention.
	`<t:-?\d+(?::[a-zA-Z])?>`, // Timestamp.
	`<id:[\w-]+(?::\d+)?>`,    // Server navigation, such as <id:guide>.
	`(?i:https?)://(?:\([^\s<>()|]*\)|[^\s<>)|\x60])+`, // Link.
}, "|"))

// Count returns how many times word occurs in text as a whole word,
// ignoring case.
//
// Words are delimited by the Unicode word boundary rules (UAX #29), so "foo's"
// and "food" do not contain the word "foo". Underscores around a word are
// treated as Discord markdown rather than as part of the word. Occurrences do
// not overlap, and a word that is empty or only whitespace is never found.
// Discord markup tokens, such as custom emoji and mentions, and links are
// skipped, but the visible text of a masked link is not.
//
// Finding words in scripts written without spaces, such as Chinese or Thai,
// would need a dictionary. In those, word is also found inside longer words.
//
// Count is safe for concurrent use.
func Count(text, word string) int {
	word = strings.TrimSpace(normalize(word))
	if word == "" {
		return 0
	}
	// A newline keeps the text on either side of a skipped part separate.
	text = normalize(unspoken.ReplaceAllString(text, "\n"))
	boundaries := wordBoundaries(text)

	// Searching between boundaries, instead of comparing single segments, also
	// finds words that Unicode splits up, such as "foo-bar" or "日本".
	count := 0
	for pos := 0; pos < len(text); {
		i := strings.Index(text[pos:], word)
		if i < 0 {
			break
		}
		start := pos + i
		end := start + len(word)
		if boundaries[start] && boundaries[end] {
			count++
			pos = end
		} else {
			pos = start + 1
		}
	}
	return count
}

// normalize maps strings that differ only in case, in how accents are composed
// or in lookalikes to the same string.
func normalize(s string) string {
	s = strings.Map(upperCherokee, lookalikes.Replace(s))
	// Folding can undo the normal form, so normalize again afterwards.
	return norm.NFD.String(fold.String(norm.NFD.String(s)))
}

// upperCherokee returns the upper case of Cherokee letters and any other rune
// unchanged. It is needed because cases.Fold swaps the case of Cherokee letters
// instead of folding them, so they must have the same case beforehand.
func upperCherokee(r rune) rune {
	if unicode.Is(unicode.Cherokee, r) {
		return unicode.ToUpper(r)
	}
	return r
}

// wordBoundaries reports the byte offsets in text at which a word may start or
// end.
//
// Unicode treats an underscore as part of a word, but Discord uses it for
// _italics_ and __underline__. The inner edges of underscores that lead or
// trail a segment are therefore boundaries too, while those inside a segment,
// as in foo_bar, are not.
//
// Two more adjustments suit chat messages: "." and ":" always separate words,
// even without a space after them as in "foo.Bar", and a closing single quote
// is not part of a word, although Unicode joins it to Hebrew letters.
func wordBoundaries(text string) []bool {
	boundaries := make([]bool, len(text)+1)
	boundaries[0] = true

	offset, state := 0, -1
	for rest := text; rest != ""; {
		var segment string
		segment, rest, state = uniseg.FirstWordInString(rest, state)
		end := offset + len(segment)

		boundaries[end] = true
		boundaries[end-len(strings.TrimLeft(segment, "_"))] = true
		boundaries[offset+len(strings.TrimRight(segment, "_'"))] = true
		for i := range len(segment) {
			if segment[i] == '.' || segment[i] == ':' {
				boundaries[offset+i] = true
				boundaries[offset+i+1] = true
			}
		}
		offset = end
	}
	return boundaries
}
