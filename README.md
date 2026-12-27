# discord-word-bot

A Discord bot that counts how often each member of a server says a word you
choose, and ranks them with the `/leaderboard` slash command. The leaderboard
has a **Refresh** button that updates it with the latest counts.

## Set up the bot in Discord

1. In the [Discord Developer Portal](https://discord.com/developers/applications),
   create an application.
2. On its **Bot** page, reset the token and copy it. Discord shows it only
   once.
3. On the same page, under **Privileged Gateway Intents**, enable
   **Message Content Intent**. Without it the bot cannot read messages.
4. On the **OAuth2** page, use the URL generator to make an invite link with
   the scopes `bot` and `applications.commands` and the bot permission
   **View Channels**.
5. Open the link and add the bot to your server. You need the
   **Manage Server** permission there.

The bot counts only in channels it can view, so give it access to any private
channels you want included.

**The token gives full control of the bot. Never commit or share it.** If it
leaks, reset it in the Developer Portal straight away.

## Build and run

You need Go 1.27 or later. Go 1.21 and later can download it automatically when you build.

```sh
git clone https://github.com/GhostIA/discord-word-bot.git
cd discord-word-bot
make build
```

Copy the example configuration, then edit `config.yaml` to set your word and
delete the `token` line:

```sh
cp config.example.yaml config.yaml
```

Supply the token through the environment and start the bot. This prompt keeps
the token out of your shell history:

```sh
printf 'Bot token: '; read -rs DISCORD_COUNTER_TOKEN; echo
export DISCORD_COUNTER_TOKEN
make run
```

To pass flags, use `make run ARGS="--word hello"`. Run `make` on its own to list
every command.

Press Ctrl+C to stop it.

## Run with Docker

Set the token and word, then start the bot in the background with Docker
Compose:

```sh
printf 'Bot token: '; read -rs DISCORD_COUNTER_TOKEN; echo
export DISCORD_COUNTER_TOKEN
export DISCORD_COUNTER_WORD=hello
make docker-up
```

You can put both variables in a `.env` file instead, which Git and the image
build ignore. The other settings under [Configuration](#configuration) work the
same way, except that the database is always `/data/counts.db`.

- `make docker-logs` shows the logs.
- `make docker-down` stops the bot and keeps the counts, which are in the
  `counts` volume. `docker compose down --volumes` deletes them too.

The image supports amd64, arm64, ppc64le, riscv64 and loong64.
`make docker-build` builds it for your machine and `make docker-build-all` for
all of them, which needs Docker's containerd image store. To publish it, run
`make docker-push IMAGE=ghcr.io/you/discord-counter`.

Anyone who can use Docker on the machine can read the token with
`docker inspect`.

## Configuration

| Key in file        | Environment variable               | Flag                 | Default          |
| ------------------ | ---------------------------------- | -------------------- | ---------------- |
| `token`            | `DISCORD_COUNTER_TOKEN`            | none                 | required         |
| `word`             | `DISCORD_COUNTER_WORD`             | `--word`, `-w`       | required         |
| `data_file`        | `DISCORD_COUNTER_DATA_FILE`        | `--data-file`        | `data/counts.db` |
| `log_level`        | `DISCORD_COUNTER_LOG_LEVEL`        | `--log-level`        | `info`           |
| `leaderboard_size` | `DISCORD_COUNTER_LEADERBOARD_SIZE` | `--leaderboard-size` | `10`             |

Flags override environment variables, which override the file, which overrides
the defaults. An empty environment variable counts as unset.

- **File:** the bot reads `config.yaml` in the current directory, or the file
  given with `--config` (`-c`). Without that flag the file is optional, as
  long as the environment and flags supply the required settings.
- **`token`:** use the environment variable rather than the file. There is no
  flag, because other users of the machine can see command-line arguments.
- **`word`:** must not contain spaces, and needs at least one letter or digit.
  `don't`, `well-known` and `日本` all work. Punctuation is part of the word:
  `hello!` counts only `hello` followed by an exclamation mark.
- **`log_level`:** `trace`, `debug`, `info`, `warn`, `error` or `off`.
- **`leaderboard_size`:** the maximum number of users shown, from 1 to 25.

Git ignores `config.yaml` and `data/`, so your settings and counts stay out of
the repository.

## What is counted

- Only whole words count, ignoring case: `hello` matches `Hello!` but not
  `helloworld`.
- In scripts written without spaces, such as Chinese or Thai, the word is also
  found inside longer words.
- The word is not counted inside links or custom emoji.
- Every occurrence counts, so `hello hello` adds two.
- Each server has its own counts and leaderboard.
- Messages from bots are ignored.
- Only messages sent while the bot is running count. It does not read message
  history, and later edits or deletions do not change the counts.
- Each word has its own counts. If you change the word, the leaderboard starts
  from zero; if you change it back, the earlier counts return.

The counts are stored in a local [bbolt](https://github.com/etcd-io/bbolt)
file, at `data_file`. Back up that file to keep them.

## Development

```sh
make check  # formatting, go vet and go.mod
make test
make cover
make fmt
```
