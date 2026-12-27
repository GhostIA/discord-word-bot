// Package bot connects the word counter to Discord.
package bot

import (
	"errors"
	"fmt"
	"sync"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/go-hclog"

	"discord-counter/internal/config"
	"discord-counter/internal/counter"
	"discord-counter/internal/leaderboard"
)

const (
	// intents are the gateway events the bot subscribes to. Message Content
	// is privileged and must be enabled in the Discord developer portal.
	intents = discordgo.IntentGuilds | discordgo.IntentGuildMessages | discordgo.IntentMessageContent

	// closeDisallowedIntents is the gateway close code sent when the bot asks
	// for a privileged intent that is not enabled for its application.
	closeDisallowedIntents = 4014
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

	// counting is read-locked while a message is being counted, so that Stop
	// can wait for counts in progress. It guards stopped.
	counting sync.RWMutex
	stopped  bool

	// These default to the real implementations and are replaced in tests.
	count func(text, word string) int
	top   func(counts map[string]int, limit int) []leaderboard.Entry
	embed func(word string, entries []leaderboard.Entry) *discordgo.MessageEmbed
}

// New creates a Bot. It does not connect to Discord; call Start for that.
//
// It also routes discordgo's logging, which is global, to log.
func New(cfg config.Config, st Store, log hclog.Logger) (*Bot, error) {
	session, err := discordgo.New("Bot " + cfg.Token)
	if err != nil {
		return nil, fmt.Errorf("create discord session: %w", err)
	}
	session.Identify.Intents = intents
	// Do not raise this: discordgo logs raw events, including message content,
	// as warnings, and the token at debug level.
	session.LogLevel = discordgo.LogError
	discordgo.Logger = newLibraryLogger(log.Named("discordgo"))

	b := &Bot{
		cfg:     cfg,
		store:   st,
		log:     log,
		session: session,
		count:   counter.Count,
		top:     leaderboard.Top,
		embed:   leaderboard.Embed,
	}
	session.AddHandler(b.onMessageCreate)
	session.AddHandler(b.onInteractionCreate)
	return b, nil
}

// Start connects to Discord and begins handling events.
func (b *Bot) Start() error {
	if err := b.session.Open(); err != nil {
		var closeErr *websocket.CloseError
		if errors.As(err, &closeErr) && closeErr.Code == closeDisallowedIntents {
			return fmt.Errorf("the Message Content intent is not enabled for this bot in the Discord developer portal: %w", err)
		}
		return fmt.Errorf("connect to discord: %w", err)
	}

	if err := b.registerCommands(); err != nil {
		if cerr := b.session.Close(); cerr != nil {
			b.log.Warn("failed to close session", "error", cerr)
		}
		return fmt.Errorf("register commands: %w", err)
	}
	return nil
}

// Stop disconnects from Discord and waits for counts in progress to be stored.
// A stopped Bot cannot be started again. The registered command is kept, so
// that it does not disappear from servers whenever the bot restarts.
func (b *Bot) Stop() error {
	err := b.session.Close()

	b.counting.Lock()
	defer b.counting.Unlock()
	b.stopped = true
	return err
}

// registerCommands replaces the application's global commands with the bot's.
func (b *Bot) registerCommands() error {
	appID, err := b.applicationID()
	if err != nil {
		return err
	}
	_, err = b.session.ApplicationCommandBulkOverwrite(appID, "", []*discordgo.ApplicationCommand{
		{
			Name:        leaderboardCommand,
			Type:        discordgo.ChatApplicationCommand,
			Description: "Show who says the counted word most often",
			Contexts:    &[]discordgo.InteractionContextType{discordgo.InteractionContextGuild},
		},
	})
	return err
}

// applicationID returns the application ID that Discord sent on connecting.
func (b *Bot) applicationID() (string, error) {
	state := b.session.State
	state.RLock()
	defer state.RUnlock()

	if state.Application == nil || state.Application.ID == "" {
		return "", errors.New("discord did not send an application ID")
	}
	return state.Application.ID, nil
}

// newLibraryLogger returns a discordgo.Logger function that writes to log.
func newLibraryLogger(log hclog.Logger) func(msgL, caller int, format string, a ...interface{}) {
	return func(msgL, _ int, format string, a ...interface{}) {
		level := hclog.Debug
		switch msgL {
		case discordgo.LogError:
			level = hclog.Error
		case discordgo.LogWarning:
			level = hclog.Warn
		case discordgo.LogInformational:
			level = hclog.Info
		}
		log.Log(level, fmt.Sprintf(format, a...))
	}
}
