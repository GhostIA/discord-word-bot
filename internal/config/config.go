// Package config loads and validates the bot's configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const (
	envPrefix = "DISCORD_COUNTER"

	keyToken           = "token"
	keyWord            = "word"
	keyDataFile        = "data_file"
	keyLogLevel        = "log_level"
	keyLeaderboardSize = "leaderboard_size"

	defaultDataFile        = "data/counts.db"
	defaultLogLevel        = "info"
	defaultLeaderboardSize = 10

	minLeaderboardSize = 1
	maxLeaderboardSize = 25

	// placeholderToken is the token in config.example.yaml.
	placeholderToken = "YOUR_BOT_TOKEN_HERE"
)

// keys lists every setting that the config file may contain.
var keys = []string{keyToken, keyWord, keyDataFile, keyLogLevel, keyLeaderboardSize}

// flagKeys maps each command-line flag to the key it overrides. The token has
// no flag because arguments are visible in process listings.
var flagKeys = map[string]string{
	"word":             keyWord,
	"data-file":        keyDataFile,
	"log-level":        keyLogLevel,
	"leaderboard-size": keyLeaderboardSize,
}

// Config holds the bot's settings.
type Config struct {
	// Token is the Discord bot token. It must never be logged.
	Token string
	// Word is the single word to count.
	Word string
	// DataFile is the path of the database file.
	DataFile string
	// LogLevel is an hclog level name, such as "info" or "debug".
	LogLevel string
	// LeaderboardSize is the maximum number of users shown.
	LeaderboardSize int
}

// Load reads configuration from, in order of precedence, the flags that were
// set, DISCORD_COUNTER_* environment variables, the YAML file at path, and
// built-in defaults. It recognises the flags word, data-file, log-level and
// leaderboard-size. The flags argument may be nil.
//
// A missing file is an error only if the config flag was set. Otherwise path is
// just the default, and the environment may supply every setting. All invalid settings are reported together.
func Load(path string, flags *pflag.FlagSet) (Config, error) {
	v := viper.New()
	v.SetDefault(keyDataFile, defaultDataFile)
	v.SetDefault(keyLogLevel, defaultLogLevel)
	v.SetDefault(keyLeaderboardSize, defaultLeaderboardSize)

	v.SetEnvPrefix(envPrefix)
	v.AutomaticEnv()

	if err := bindFlags(v, flags); err != nil {
		return Config{}, err
	}
	explicit := flags != nil && flags.Changed("config")
	if err := readFile(v, path, explicit); err != nil {
		return Config{}, err
	}
	return parse(v)
}

// bindFlags binds the recognised flags that exist in flags to their keys.
func bindFlags(v *viper.Viper, flags *pflag.FlagSet) error {
	if flags == nil {
		return nil
	}
	for name, key := range flagKeys {
		flag := flags.Lookup(name)
		if flag == nil {
			continue
		}
		if err := v.BindPFlag(key, flag); err != nil {
			return fmt.Errorf("bind flag --%s: %w", name, err)
		}
	}
	return nil
}

// yamlLine finds the position in a YAML parser error.
var yamlLine = regexp.MustCompile(`line \d+`)

// readFile reads the YAML file at path into v. If the file does not exist, it
// returns an error if required is true and otherwise does nothing.
func readFile(v *viper.Viper, path string, required bool) error {
	if path == "" {
		if required {
			return errors.New("--config must not be empty: give the path of a config file, or remove the flag")
		}
		return nil
	}
	v.SetConfigFile(path)
	v.SetConfigType("yaml")

	err := v.ReadInConfig()
	if errors.Is(err, fs.ErrNotExist) {
		if required {
			return fmt.Errorf("config file %q does not exist: check the --config path, or remove the flag: %w", path, err)
		}
		return nil
	}
	if err == nil {
		return checkKeys(v, path)
	}

	var parseErr viper.ConfigParseError
	if errors.As(err, &parseErr) {
		// The parser's message can quote the file, and so part of the token.
		// Report only the position, and do not wrap the error.
		where := yamlLine.FindString(err.Error())
		if where == "" {
			where = "unknown position"
		}
		return fmt.Errorf("config file %q is not valid YAML (%s): write each setting as \"key: value\", as in config.example.yaml", path, where)
	}
	return fmt.Errorf("read config file %q: %w", path, err)
}

// checkKeys reports settings in v that the bot does not have, which would
// otherwise be ignored. It does not name them, because a mistyped token line
// can make the token part of a key.
func checkKeys(v *viper.Viper, path string) error {
	for _, key := range v.AllKeys() {
		if !slices.Contains(keys, key) {
			return fmt.Errorf("config file %q contains an unknown setting: use only %s, spelled with underscores", path, strings.Join(keys, ", "))
		}
	}
	return nil
}

// parse extracts the settings from v and validates them.
func parse(v *viper.Viper) (Config, error) {
	get := func(key string) string { return strings.TrimSpace(v.GetString(key)) }

	cfg := Config{
		Token:    get(keyToken),
		Word:     get(keyWord),
		DataFile: get(keyDataFile),
		LogLevel: get(keyLogLevel),
	}

	var errs []error
	if cfg.Token == "" || cfg.Token == placeholderToken {
		errs = append(errs, errors.New("token is required: set the DISCORD_COUNTER_TOKEN environment variable, or token in the config file"))
	}
	// YAML reads an unquoted 007 as the number 7, losing the original text.
	if _, isString := v.Get(keyWord).(string); !isString && v.IsSet(keyWord) {
		errs = append(errs, errors.New(`word in the config file is not text: put it in quotes, for example word: "007"`))
	} else if err := validateWord(cfg.Word); err != nil {
		errs = append(errs, err)
	}
	if cfg.DataFile == "" {
		errs = append(errs, fmt.Errorf("data_file must not be empty: set it to a file path, or remove it to use %s", defaultDataFile))
	}
	if hclog.LevelFromString(cfg.LogLevel) == hclog.NoLevel {
		errs = append(errs, fmt.Errorf("log_level %q is not recognised: use trace, debug, info, warn, error or off", cfg.LogLevel))
	}

	// GetInt would silently turn text into 0 and truncate fractions.
	rawSize := get(keyLeaderboardSize)
	size, err := strconv.Atoi(rawSize)
	if err != nil || size < minLeaderboardSize || size > maxLeaderboardSize {
		errs = append(errs, fmt.Errorf("leaderboard_size %q is invalid: use a whole number from %d to %d", rawSize, minLeaderboardSize, maxLeaderboardSize))
	}
	cfg.LeaderboardSize = size

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// validateWord checks that word, already trimmed, has no whitespace and
// contains a letter or digit. It may have inner punctuation, as in
// "well-known", which the counter package also matches.
func validateWord(word string) error {
	if word == "" {
		return errors.New("word is required: set --word, the DISCORD_COUNTER_WORD environment variable, or word in the config file")
	}
	if strings.ContainsFunc(word, unicode.IsSpace) {
		return fmt.Errorf("word %q is not a single word: remove the spaces", word)
	}
	if !strings.ContainsFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return fmt.Errorf("word %q must contain a letter or digit", word)
	}
	return nil
}
