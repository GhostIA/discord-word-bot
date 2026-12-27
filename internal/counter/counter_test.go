package counter

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCount(t *testing.T) {
	tests := []struct {
		name string
		text string
		word string
		want int
	}{
		{"every occurrence", "Foo foo food", "foo", 2},
		{"upper-case word", "Foo foo food", "FOO", 2},
		{"no occurrence", "nothing here", "foo", 0},
		{"empty text", "", "foo", 0},
		{"empty word", "foo", "", 0},
		{"whitespace word", "foo \t\n bar", " \t\n", 0},
		{"word surrounded by whitespace", "a foo b", " foo ", 1},

		{"punctuation", `foo, (foo) "foo" 'foo' foo! foo? foo... foo`, "foo", 8},
		{"slash and hyphen separate words", "foo/foo foo-bar", "foo", 3},
		{"period and colon without space", "foo.foo foo.Bar foo:foo bar:foo", "foo", 6},
		{"word with inner period", "node.js Node.js. node", "node.js", 2},
		{"newlines", "foo\nfoo\r\nfoo", "foo", 3},

		{"substrings", "food seafood barfoo foo1 1foo", "foo", 0},
		{"substring before a match", "foofoo foo", "foo", 1},
		{"self-overlapping word", "ana anana ana", "ana", 2},

		{"apostrophe in word", "Don't, don't! dont don", "don't", 2},
		{"typographic apostrophe in text", "I don’t", "don't", 1},
		{"typographic apostrophe in word", "I don't", "don’t", 1},
		{"part before apostrophe", "don't", "don", 0},
		{"possessive is another word", "foo's foo’s", "foo", 0},

		{"asterisks", "*foo* **foo** ***foo***", "foo", 3},
		{"strikethrough and spoiler", "~~foo~~ ||foo||", "foo", 2},
		{"code, quote and heading", "`foo`\n> foo\n# foo\n```\nfoo\n```", "foo", 4},
		{"underscores", "_foo_ __foo__ ___foo___", "foo", 3},
		{"underscores around a phrase", "_foo bar foo_", "foo", 2},
		{"mixed markdown", "__**foo**__ **_foo_** ||__foo__||", "foo", 3},
		{"underscores around substring", "_food_ __seafood__", "foo", 0},
		{"underscore inside word", "foo_bar bar_foo _foo_bar_ foo__foo", "foo", 0},
		{"word with inner underscore", "foo_bar _foo_bar_ foo", "foo_bar", 2},
		{"word with outer underscores", "__init__ init", "__init__", 1},

		{"emoji next to word", "🔥foo🔥 foo👍🏽", "foo", 2},
		{"emoji as word", "🔥🔥 hot 🔥", "🔥", 3},
		{"emoji sequence is not split", "👨‍👩‍👧", "👨", 0},

		{"emoji variation selector in text", "\u2764\ufe0f \u2764\ufe0f", "\u2764", 2},
		{"emoji variation selector in word", "\u2764", "\u2764\ufe0f", 1},

		{"narrow no-break space", "foo\u202f! foo\u202fbar", "foo", 2},
		{"invisible characters in text", "foo\ufeff \u200ffoo\u200e fo\u00ado", "foo", 3},
		{"invisible characters in word", "foo", "\ufeff foo\u2060", 1},
		{"invisible word", "foo", "\ufeff", 0},

		{"accented letters", "CAFÉ café cafe", "café", 2},
		{"decomposed text", "cafe\u0301", "caf\u00e9", 1},
		{"decomposed word", "caf\u00e9", "cafe\u0301", 1},
		{"accent is significant", "café cafe\u0301", "cafe", 0},
		{"full case folding", "STRASSE straße", "straße", 2},
		{"Greek final sigma", "ΟΔΟΣ οδος οδοσ", "οδός", 0},
		{"Greek sigma forms", "ΟΔΟΣ οδος οδοσ", "οδος", 3},
		{"Cyrillic", "Привет, привет! приветик", "ПРИВЕТ", 2},
		{"Hangul", "안녕 안녕! 안녕하세요", "안녕", 2},
		{"Hebrew in quotes", "'שלום' ’שלום’ \"שלום\"", "שלום", 3},
		{"Han word of several segments", "我爱日本。日本!", "日本", 2},

		{"hyphenated word", "foo-bar _Foo-Bar_ foo-bars", "foo-bar", 2},
		{"word ending in symbols", "I like C++, not c", "c++", 1},
		{"invalid UTF-8", "\xff foo \xff", "foo", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Count(tt.text, tt.word))
		})
	}
}

func TestCountConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				assert.Equal(t, 3, Count("CAFÉ _café_ cafe\u0301 cafe", "Café"))
			}
		}()
	}
	wg.Wait()
}
