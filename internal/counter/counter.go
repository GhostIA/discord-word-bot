// Package counter counts occurrences of a word in text.
package counter

import (
	_ "github.com/rivo/uniseg"  // Used by the Count implementation.
	_ "golang.org/x/text/cases" // Used by the Count implementation.
)

// Count returns how many times word occurs in text as a whole word,
// ignoring case.
func Count(text, word string) int {
	return 0
}
