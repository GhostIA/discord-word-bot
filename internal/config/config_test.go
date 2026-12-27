package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeToken = "fake-token"

// setEnv sets the DISCORD_COUNTER_* variables in env and clears the others, so
// that the surrounding environment cannot affect a test. Viper treats an empty
// variable as unset.
func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range []string{"TOKEN", "WORD", "DATA_FILE", "LOG_LEVEL", "LEADERBOARD_SIZE"} {
		t.Setenv("DISCORD_COUNTER_"+name, env[name])
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// newFlags returns the flags that the command defines, parsed from args.
func newFlags(t *testing.T, args ...string) *pflag.FlagSet {
	t.Helper()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("config", "config.yaml", "")
	flags.String("word", "", "")
	flags.String("data-file", "", "")
	flags.String("log-level", "", "")
	flags.Int("leaderboard-size", 0, "")
	require.NoError(t, flags.Parse(args))
	return flags
}

func TestLoadPrecedence(t *testing.T) {
	const file = `
token: file-token
word: fileword
data_file: file.db
log_level: warn
leaderboard_size: 5
`
	fileConfig := Config{Token: "file-token", Word: "fileword", DataFile: "file.db", LogLevel: "warn", LeaderboardSize: 5}
	env := map[string]string{
		"TOKEN": "env-token", "WORD": "envword", "DATA_FILE": "env.db", "LOG_LEVEL": "debug", "LEADERBOARD_SIZE": "6",
	}
	envConfig := Config{Token: "env-token", Word: "envword", DataFile: "env.db", LogLevel: "debug", LeaderboardSize: 6}

	tests := []struct {
		name string
		file string
		env  map[string]string
		args []string
		want Config
	}{
		{
			name: "defaults",
			file: "token: file-token\nword: fileword\n",
			want: Config{Token: "file-token", Word: "fileword", DataFile: "data/counts.db", LogLevel: "info", LeaderboardSize: 10},
		},
		{name: "file over defaults", file: file, want: fileConfig},
		{name: "environment over file", file: file, env: env, want: envConfig},
		{
			name: "flags over environment",
			file: file,
			env:  env,
			args: []string{"--word=flagword", "--data-file=flag.db", "--log-level=error", "--leaderboard-size=7"},
			want: Config{Token: "env-token", Word: "flagword", DataFile: "flag.db", LogLevel: "error", LeaderboardSize: 7},
		},
		{
			name: "sources mix per setting",
			file: file,
			env:  map[string]string{"LOG_LEVEL": "debug"},
			args: []string{"--word=flagword"},
			want: Config{Token: "file-token", Word: "flagword", DataFile: "file.db", LogLevel: "debug", LeaderboardSize: 5},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, tt.env)
			got, err := Load(writeFile(t, tt.file), newFlags(t, tt.args...))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLoadWithoutFile(t *testing.T) {
	want := Config{Token: fakeToken, Word: "hello", DataFile: "data/counts.db", LogLevel: "info", LeaderboardSize: 10}

	for name, path := range map[string]string{
		"missing file": filepath.Join(t.TempDir(), "missing.yaml"),
		"empty path":   "",
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, map[string]string{"TOKEN": fakeToken, "WORD": "hello"})
			got, err := Load(path, nil)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	tests := []struct {
		name    string
		path    string
		flags   *pflag.FlagSet
		wantErr string
	}{
		{name: "nil flags", path: missing},
		{name: "no config flag", path: missing, flags: pflag.NewFlagSet("test", pflag.ContinueOnError)},
		{name: "config flag not set", path: missing, flags: newFlags(t)},
		{name: "config flag set", path: missing, flags: newFlags(t, "--config="+missing), wantErr: "does not exist"},
		{name: "config flag set to default", path: missing, flags: newFlags(t, "--config=config.yaml"), wantErr: "does not exist"},
		{name: "config flag set to nothing", path: "", flags: newFlags(t, "--config="), wantErr: "must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, map[string]string{"TOKEN": fakeToken, "WORD": "hello"})
			_, err := Load(tt.path, tt.flags)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestLoadAbsentFlags(t *testing.T) {
	setEnv(t, map[string]string{"TOKEN": fakeToken})
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("word", "", "")
	require.NoError(t, flags.Parse([]string{"--word=hello"}))

	got, err := Load("", flags)
	require.NoError(t, err)
	assert.Equal(t, "hello", got.Word)
	assert.Equal(t, 10, got.LeaderboardSize)
}

func TestLoadMalformedFile(t *testing.T) {
	tests := []struct {
		name, content, line string
	}{
		{"unclosed quote", "word: hello\ntoken: \"" + fakeToken, "line"},
		{"bad indentation", "token: " + fakeToken + "\n  word: hello\n", "line 2"},
		{"not a mapping", fakeToken, "line 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, map[string]string{"TOKEN": fakeToken, "WORD": "hello"})
			_, err := Load(writeFile(t, tt.content), nil)
			require.ErrorContains(t, err, "not valid YAML")
			assert.ErrorContains(t, err, tt.line)
			// The YAML library quotes the start of an unexpected value.
			assert.NotContains(t, err.Error(), fakeToken[:7])
		})
	}
}

func TestLoadUnreadableFile(t *testing.T) {
	setEnv(t, map[string]string{"TOKEN": fakeToken, "WORD": "hello"})

	// Reading a directory fails on every platform and for every user.
	_, err := Load(t.TempDir(), nil)
	require.ErrorContains(t, err, "read config file")
	var pathErr *fs.PathError
	assert.ErrorAs(t, err, &pathErr)
}

func TestLoadWord(t *testing.T) {
	tests := []struct {
		word, want, wantErr string
	}{
		{word: "hello", want: "hello"},
		{word: "  hello\t", want: "hello"},
		{word: "Don't", want: "Don't"},
		{word: "café", want: "café"},
		{word: "cafe\u0301", want: "cafe\u0301"},
		{word: "привет", want: "привет"},
		{word: "42", want: "42"},
		{word: "foo_bar", want: "foo_bar"},
		{word: "well-known", want: "well-known"},
		{word: "日本", want: "日本"},
		{word: "c++", want: "c++"},
		{word: "   ", wantErr: "word is required"},
		{word: "two words", wantErr: "not a single word"},
		{word: "two\nlines", wantErr: "not a single word"},
		{word: "no\u00a0break", wantErr: "not a single word"},
		{word: "!", wantErr: "letter or digit"},
		{word: "-_-", wantErr: "letter or digit"},
		{word: "🎉", wantErr: "letter or digit"},
	}
	for _, tt := range tests {
		t.Run(tt.word, func(t *testing.T) {
			setEnv(t, map[string]string{"TOKEN": fakeToken, "WORD": tt.word})
			got, err := Load("", nil)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.NotContains(t, err.Error(), fakeToken)
				assert.Zero(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.Word)
		})
	}
}

func TestLoadValidation(t *testing.T) {
	const required = "token: " + fakeToken + "\nword: hello\n"
	tests := []struct {
		name, content string
		wantErr       []string // Empty if the configuration is valid.
	}{
		{"empty file", "", []string{"DISCORD_COUNTER_TOKEN", "DISCORD_COUNTER_WORD"}},
		{"blank token", "token: \"  \"\nword: hello\n", []string{"token is required"}},
		{"placeholder token", "token: " + placeholderToken + "\nword: hello\n", []string{"token is required"}},
		{"numeric word", "token: " + fakeToken + "\nword: 007\n", []string{"put it in quotes"}},
		{"quoted numeric word", "token: " + fakeToken + "\nword: \"007\"\n", nil},
		{"null word", "token: " + fakeToken + "\nword:\n", []string{"word is required"}},
		{"hyphenated key", required + "log-level: debug", []string{"unknown setting", "log_level"}},
		{"token in key", fakeToken + ": hello", []string{"unknown setting"}},
		{"nested token", "token:\n  " + fakeToken + ": x\nword: hello\n", []string{"unknown setting"}},
		{"empty data file", required + `data_file: ""`, []string{"data_file"}},
		{"level off", required + "log_level: off", nil},
		{"unknown level", required + "log_level: loud", []string{`"loud"`, "trace, debug, info"}},
		{"smallest size", required + "leaderboard_size: 1", nil},
		{"largest size", required + "leaderboard_size: 25", nil},
		{"size too small", required + "leaderboard_size: 0", []string{"from 1 to 25"}},
		{"size too large", required + "leaderboard_size: 26", []string{"from 1 to 25"}},
		{"size is text", required + "leaderboard_size: many", []string{`"many"`, "from 1 to 25"}},
		{"size is a fraction", required + "leaderboard_size: 2.5", []string{`"2.5"`}},
		{"several problems", required + "log_level: loud\nleaderboard_size: 0", []string{"log_level", "leaderboard_size"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, nil)
			_, err := Load(writeFile(t, tt.content), nil)
			if len(tt.wantErr) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, want := range tt.wantErr {
				assert.ErrorContains(t, err, want)
			}
			assert.NotContains(t, err.Error(), fakeToken)
		})
	}
}

// TestExampleFile checks that the documented example is valid once a token is
// supplied, and shows the real defaults.
func TestExampleFile(t *testing.T) {
	path := filepath.Join("..", "..", "config.example.yaml")

	setEnv(t, nil)
	_, err := Load(path, nil)
	require.ErrorContains(t, err, "token is required")

	setEnv(t, map[string]string{"TOKEN": fakeToken})
	got, err := Load(path, nil)
	require.NoError(t, err)
	assert.Equal(t, Config{
		Token:           fakeToken,
		Word:            "hello",
		DataFile:        defaultDataFile,
		LogLevel:        defaultLogLevel,
		LeaderboardSize: defaultLeaderboardSize,
	}, got)
}

// TestLoadMalformedFileWithoutPosition covers parser errors that have no line
// number, such as those for a file saved in the wrong format.
func TestLoadMalformedFileWithoutPosition(t *testing.T) {
	setEnv(t, nil)
	path := writeFile(t, "token: "+fakeToken+"\x00\nword: hello\n")

	_, err := Load(path, nil)
	require.ErrorContains(t, err, "is not valid YAML (unknown position)")
	require.NotContains(t, err.Error(), fakeToken)
}
