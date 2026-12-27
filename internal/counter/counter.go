// Package counter counts occurrences of a word in text.
package counter

import (
	"strings"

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
)

// Count returns how many times word occurs in text as a whole word,
// ignoring case.
//
// Words are delimited by the Unicode word boundary rules (UAX #29), so "foo's"
// and "food" do not contain the word "foo". Underscores around a word are
// treated as Discord markdown rather than as part of the word. Occurrences do
// not overlap, and a word that is empty or only whitespace is never found.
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
	text = normalize(text)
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
	s = lookalikes.Replace(s)
	return norm.NFD.String(fold.String(norm.NFD.String(s)))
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
