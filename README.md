# discord-word-bot

A Discord bot that counts how often each member of a server says a word you
choose, and ranks them with the `/leaderboard` slash command. The leaderboard
has a **Refresh** button that updates it with the latest counts.

**Contents:** [Set up the bot in Discord](#set-up-the-bot-in-discord) ·
Run it [with Go](#run-with-go), [with Docker](#run-with-docker),
[with Incus](#run-with-incus) or [on Proxmox VE](#run-on-proxmox-ve) ·
[Configuration](#configuration) ·
[What is counted](#what-is-counted) · [Development](#development)

## Set up the bot in Discord

1. In the [Discord Developer Portal](https://discord.com/developers/applications),
   create an application.
2. On its **Bot** page, reset the token and copy it. Discord shows it only
   once.
3. On the same page, under **Privileged Gateway Intents**, enable
   **Message Content Intent**. Without it the bot cannot read messages.
4. On the **OAuth2** page, use the URL generator to make an invite link with
   the scopes `bot` and `applications.commands` and the bot permissions
   **View Channels** and **Read Message History**.
5. Open the link and add the bot to your server. You need the
   **Manage Server** permission there.

The bot counts only in channels it can view, so give it access to any private
channels you want included. When it starts, it replaces any global slash commands
that the application already has, so do not share an application with another
bot.

**The token gives full control of the bot. Never commit or share it.** If it
leaks, reset it in the Developer Portal straight away.

## Run with Go

You need Make and Go 1.27 or later. Go 1.21 and later can download the right
version automatically when you build.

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

To update the bot, pull the new code and run `make docker-up` again.

- `make docker-logs` shows the logs.
- `make docker-down` stops the bot and keeps the counts, which are in the
  `counts` volume. `docker compose down --volumes` deletes them too.

The image supports amd64, arm64, ppc64le, riscv64 and loong64.
`make docker-build` builds it for your machine and `make docker-build-all` for
all of them, which needs Docker's containerd image store. To publish it, run
`make docker-push IMAGE=ghcr.io/you/discord-counter`.

Anyone who can use Docker on the machine can read the token with
`docker inspect`.

## Run with Incus

This runs the bot in a small Alpine Linux system container. You need Docker to
build the image, and the `incus` client connected to your
[Incus](https://linuxcontainers.org/incus/) server, which can be another
machine:

```sh
printf 'Bot token: '; read -rs DISCORD_COUNTER_TOKEN; echo
export DISCORD_COUNTER_TOKEN
export DISCORD_COUNTER_WORD=hello
make incus-build
make incus-up
```

`make incus-build` writes one image file per platform to `bin/incus`, for the
same platforms as Docker. `make incus-up` picks the right one for the server.

- `make incus-logs` shows the logs.
- `make incus-down` deletes the container and keeps the counts, which are in the
  `discord-counter-data` storage volume.
- To change the settings, run `make incus-up` again. It replaces the container
  and keeps the counts. To update the bot, pull the new code and run
  `make incus-build` first.
- To use another container name, add `INCUS_NAME=name` to each command. The
  container uses your default profile, and the `default` storage pool for the
  counts unless you set `INCUS_POOL`.
- Log level and leaderboard size work the same way as in Docker.

Anyone who can manage the container can read the token with
`incus config show`.

## Run on Proxmox VE

This runs the bot in the same small Alpine Linux system, as an unprivileged LXC
container. On a computer with Docker, build the templates and copy them to the
Proxmox host:

```sh
make proxmox-build
scp -r bin/proxmox/. root@your-proxmox-host:discord-counter
```

Then, in a root shell on the Proxmox host, choose a free container ID, here 120,
and create the container:

```sh
printf 'Bot token: '; read -rs DISCORD_COUNTER_TOKEN; echo
export DISCORD_COUNTER_TOKEN
export DISCORD_COUNTER_WORD=hello
./discord-counter/up.sh 120
```

The container starts with the host. It gets its address by DHCP, so the network
needs a DHCP server; addresses set in Proxmox have no effect. If the Proxmox host
has a static address, exclude it from the DHCP server's range. The container
declines an address that is in use, but some servers keep offering the same one.

- `pct exec 120 -- tail -n 50 -F /var/log/discord-counter.log` shows the logs.
- To change the settings, run `up.sh` again with the same ID and all the
  settings. It restarts the container and keeps the counts. To update the bot,
  pull the new code, then build and copy the templates again first.
- The container's disk goes on the `local-lvm` storage and its network on the
  `vmbr0` bridge. To use others, set `PROXMOX_STORAGE` and `PROXMOX_BRIDGE`
  before you create the container.
- The counts are inside the container, in `/data`. Proxmox backups include them,
  and `pct destroy` deletes them.
- Log level and leaderboard size work the same way as in Docker.

Anyone who can view the container's configuration or read its backups can get
the token.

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
- Messages sent before the bot joined, or while it was off, count too. See
  [Message history](#message-history).
- Once a message is counted, editing or deleting it does not change the counts.
- Each word has its own counts. If you change the word, the bot reads the message
  history again for the new one. If you change it back, the earlier counts
  return.

The counts are stored in a local [bbolt](https://github.com/etcd-io/bbolt)
file, at `data_file`. Back up that file to keep them.

### Message history

When the bot starts, it reads the messages it has not counted yet in every
channel it can view, including active threads, forum posts and public archived
threads. The first time, that is the whole history. Discord returns 100 messages
per request and limits how fast the bot may ask, so a large server can take
hours. Until it is done, the leaderboard says that older messages are still being
counted. You can stop the bot at any time; it continues where it left off.

- The bot needs the **Read Message History** permission. In channels without it,
  only new messages count. Grant it before the bot first runs: once new messages
  have been counted in a channel, older ones there are not added later.
- Archived private threads are not read.
- The bot stores only server, channel and user IDs, the word, the counts, and the
  ID of the last message counted in each channel. It never stores message text.

## Development

```sh
make check  # formatting, go vet and go.mod
make test
make cover
make fmt
```

These tests use a fake Discord, so they need no token.

`make test-live` checks that the bot can log in to the real Discord, register
its command and shut down. It sends no messages. Put the token of a separate test bot in
`DISCORD_COUNTER_TOKEN` or `.env`, and invite that bot to a server first.

| Path                    | Contents                                         |
| ----------------------- | ------------------------------------------------ |
| `cmd/discord-counter`   | The command: flags, start-up and shutdown        |
| `internal/config`       | Loads and validates the settings                 |
| `internal/bot`          | Handles Discord messages, commands and buttons   |
| `internal/counter`      | Finds the word in a message                      |
| `internal/store`        | Saves the counts                                 |
| `internal/leaderboard`  | Ranks users and formats the leaderboard          |
| `Dockerfile`            | Builds the images for Docker, Incus and Proxmox  |
| `incus`, `proxmox`      | Image files and set-up scripts                   |
