// Package bot connects the word counter to Discord.
package bot

import (
	"errors"

	"github.com/bwmarrin/discordgo"
	"github.com/hashicorp/go-hclog"

	"discord-counter/internal/config"
)

// Store records and reports word counts.
type Store interface {
	Add(guildID, word, userID string, n int) error
	Counts(guildID, word string) (map[string]int, error)
}

// Bot counts a word in guild messages and serves the leaderboard command.
type Bot struct {
	cfg     config.Config
	store   Store
	log     hclog.Logger
	session *discordgo.Session
}

// New creates a Bot. It does not connect to Discord; call Start for that.
func New(cfg config.Config, st Store, log hclog.Logger) (*Bot, error) {
	session, err := discordgo.New("Bot " + cfg.Token)
	if err != nil {
		return nil, err
	}
	return &Bot{cfg: cfg, store: st, log: log, session: session}, nil
}

// Start connects to Discord and begins handling events.
func (b *Bot) Start() error {
	return errors.New("bot: not implemented")
}

// Stop disconnects from Discord.
func (b *Bot) Stop() error {
	return b.session.Close()
}
