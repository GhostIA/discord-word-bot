//go:build live

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"discord-counter/internal/store"
)

// TestLive runs the command against the real Discord. It needs the token of a
// test bot that is in at least one server. It sends no messages. It may start to
// read the message history, but only into a temporary database. Run it with make test-live.
//
// Counting is not covered, because the bot ignores other bots and only people
// can use slash commands.
func TestLive(t *testing.T) {
	const timeout = 30 * time.Second

	token := os.Getenv("DISCORD_COUNTER_TOKEN")
	require.NotEmpty(t, token, "set DISCORD_COUNTER_TOKEN to the token of a test bot")
	setEnv(t, token)

	// This session only makes REST calls, to check the bot from outside.
	api, err := discordgo.New("Bot " + token)
	require.NoError(t, err)
	guilds, err := api.UserGuilds(1, "", "", false)
	require.NoError(t, err)
	require.NotEmpty(t, guilds, "invite the test bot to a server")
	app, err := api.Application("@me")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logs := &syncBuffer{}
	dataFile := filepath.Join(t.TempDir(), "counts.db")
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--word", "banana", "--data-file", dataFile, "--log-level", "debug"})
	cmd.SetErr(logs)
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()

	// Only a successful login, with the Message Content intent, gets this far.
	for deadline := time.Now().Add(timeout); !strings.Contains(logs.String(), "bot is running"); {
		select {
		case err := <-done:
			require.FailNow(t, "command ended early", "error: %v", err)
		case <-time.After(50 * time.Millisecond):
			require.True(t, time.Now().Before(deadline), "bot did not start")
		}
	}

	commands, err := api.ApplicationCommands(app.ID, "")
	require.NoError(t, err)
	require.Len(t, commands, 1)
	assert.Equal(t, "leaderboard", commands[0].Name)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(timeout):
		require.FailNow(t, "command did not stop")
	}
	// Report only whether the token leaked: a failed Contains would print it.
	assert.False(t, strings.Contains(logs.String(), token), "the token is in the logs")
	assert.NotContains(t, logs.String(), "[ERROR]")

	st, err := store.Open(dataFile)
	require.NoError(t, err, "the database must be released")
	require.NoError(t, st.Close())
}
