// Command discord-counter runs a Discord bot that counts how often each user
// says a configured word.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"discord-counter/internal/bot"
	"discord-counter/internal/config"
	"discord-counter/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		stop()
		os.Exit(1)
	}
}

// newRootCmd returns the command that runs the bot. There is deliberately no
// flag for the token: arguments are visible in process listings.
func newRootCmd() *cobra.Command {
	var configPath string

	cmd := &cobra.Command{
		Use:          "discord-counter",
		Short:        "Count how often each Discord user says a word",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), configPath, cmd.Flags(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&configPath, "config", "c", "config.yaml", "path to the configuration file")
	flags.StringP("word", "w", "", "word to count (overrides the configuration file)")
	flags.String("data-file", "", "path to the database file (overrides the configuration file)")
	flags.String("log-level", "", "log level: trace, debug, info, warn or error (overrides the configuration file)")
	flags.Int("leaderboard-size", 0, "maximum number of users shown (overrides the configuration file)")

	return cmd
}

// run starts the bot and blocks until ctx is cancelled.
func run(ctx context.Context, configPath string, flags *pflag.FlagSet, logOutput io.Writer) (err error) {
	cfg, err := config.Load(configPath, flags)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := newLogger(cfg.LogLevel, logOutput)

	st, err := store.Open(cfg.DataFile)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close store: %w", cerr)
		}
	}()

	b, err := bot.New(cfg, st, log.Named("bot"))
	if err != nil {
		return fmt.Errorf("create bot: %w", err)
	}
	if err := b.Start(); err != nil {
		return fmt.Errorf("start bot: %w", err)
	}
	log.Info("bot is running", "word", cfg.Word)

	<-ctx.Done()
	log.Info("shutting down")

	if err := b.Stop(); err != nil {
		return fmt.Errorf("stop bot: %w", err)
	}
	return nil
}

// newLogger returns a logger at the named level, or at info if the name is
// not recognised.
func newLogger(level string, output io.Writer) hclog.Logger {
	lvl := hclog.LevelFromString(level)
	if lvl == hclog.NoLevel {
		lvl = hclog.Info
	}
	return hclog.New(&hclog.LoggerOptions{
		Name:   "discord-counter",
		Level:  lvl,
		Output: output,
	})
}
