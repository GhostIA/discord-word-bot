// Package config loads and validates the bot's configuration.
package config

import (
	"errors"

	"github.com/spf13/pflag"
	_ "github.com/spf13/viper" // Used by the Load implementation.
)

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
func Load(path string, flags *pflag.FlagSet) (Config, error) {
	return Config{}, errors.New("config: not implemented")
}
