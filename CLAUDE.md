# Guide for coding agents

A Discord bot in Go that counts how often each user says one configured word, per
server, and ranks them with `/leaderboard`. The README covers setup, settings and
exactly what is counted; keep it in step with behaviour.

## Commands

- `make check`: formatting, `go vet` and `go mod tidy -diff`. Changes nothing.
- `make test`: all tests with the race detector.
- `go test -race -run TestName ./internal/bot`: one test.
- `make test-live`: logs in to the real Discord with the token in `.env`. Run it
  only when the user asks.
- `make fmt`: format the code.
- `make docker-build`, `make incus-build` and `make proxmox-build`: container
  images. All need Docker.

Run `make check` and `make test` before every commit.

## How it fits together

`cmd/discord-counter` loads the config, opens the store and runs the bot until it
gets SIGINT or SIGTERM. For each message, `internal/bot` calls `counter.Count` and
adds the result to `internal/store`. For `/leaderboard` and its Refresh button it
reads the counts and passes them to `leaderboard.Top` and `leaderboard.Embed`.

`internal/bot/history.go` counts the messages sent before the bot started. Each
channel is scanned from its stored cursor, the ID of the last message counted,
and then goes live. The store saves counts and cursor in one transaction, which
is what keeps a message from being counted twice.

The other `internal` packages do not depend on each other; only `bot` and `cmd`
join them.

## Rules

- **This repository is public.** Never commit tokens, `config.yaml`, `.env`,
  databases, personal email addresses or local paths.
- **Never expose the token.** Do not log it, put it in an error or add a flag for
  it. Interaction URLs also contain a token, hence `withoutURL` in `internal/bot`.
- **Do not raise discordgo's log level.** It logs message content as warnings and
  the bot token at debug level.
- **Do not log message content.**
- **Tests must never contact Discord,** except `TestLive`, which has the `live`
  build tag. Use the fakes in `internal/bot/bot_test.go` and
  `cmd/discord-counter/run_test.go`. Never print the contents of `.env`.
- **Prefer an existing library** to writing your own: cobra for the command line,
  viper for config, hclog for logs, bbolt for storage, uniseg for word boundaries
  and testify for tests.
- **No AI attribution** in commits or pull requests: no `Co-Authored-By` or
  "Generated with" lines. Use the Git identity that is already configured.
- Work on a branch and open a pull request. Do not push to `main` or merge.

## Easy to get wrong

- `counter` and `store` each normalise case and accents, with a workaround for
  Cherokee letters, which `cases.Fold` gets wrong. If you change one, check the
  other, or matched words may be stored under different keys.
- Never store a count without its cursor, or move a cursor past a message that was
  not counted. Events must stay in order, so keep `SyncEvents` on, and never call
  Discord from an event handler without a goroutine.
- `config` accepts any word without spaces, and `counter` must be able to match
  every word that `config` accepts.
- `leaderboard:refresh` is stored in messages already sent. Changing it breaks
  their buttons.
- Do not wrap YAML parse errors: they can quote part of the token.
- New settings need a key in `internal/config`, a flag in `cmd`, and entries in
  `config.example.yaml`, `compose.yaml`, `incus/up.sh`, `proxmox/up.sh` and the
  README.
- The images must keep building for amd64, arm64, ppc64le, riscv64 and loong64.
  Many base images have no loong64 version, and it cannot be emulated in Docker
  Desktop, so the Dockerfile never runs a program built for the target.
- The Incus and Proxmox images share the files in `incus/rootfs`. Proxmox does not
  configure the network or anything else inside the container.
- To update Alpine in both images, replace every line of `incus/alpine.sha256`
  with the new release's checksums. The file also selects the version.
