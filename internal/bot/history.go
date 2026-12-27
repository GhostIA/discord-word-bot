package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	// pageSize is the most messages or threads Discord returns at once.
	pageSize = 100

	// defaultRetryDelay is the wait before scanning a channel again after a
	// failure.
	defaultRetryDelay = time.Minute
)

// channel tracks which messages of a channel or thread have been counted.
//
// A channel starts by being scanned, from the last message recorded in the
// store to the newest one. Matching messages that arrive meanwhile wait in
// pending. When the scan has caught up, the channel goes live and messages are
// counted as they arrive.
type channel struct {
	guildID string
	live    bool
	// again asks a running scan to start over, because messages may have been
	// missed.
	again   bool
	pending []match
	// scanned is the ID of the last message that the scan covered.
	scanned uint64
	// newest is the ID of the newest message handled, and saved the newest one
	// recorded in the store.
	newest, saved uint64
}

// match is a message that contains the word n times.
type match struct {
	id     uint64
	userID string
	n      int
}

// enqueue schedules a scan of a channel that is not tracked yet. The caller
// must hold b.mu.
func (b *Bot) enqueue(guildID, channelID string) *channel {
	ch := &channel{guildID: guildID}
	b.channels[channelID] = ch
	b.requeue(channelID)
	return ch
}

// requeue schedules a scan of a tracked channel. The caller must hold b.mu.
func (b *Bot) requeue(channelID string) {
	b.queue = append(b.queue, channelID)
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// onReady handles the start of a new gateway session. Messages sent since the
// previous one are not delivered, so every channel needs another scan.
func (b *Bot) onReady(*discordgo.Session, *discordgo.Ready) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, ch := range b.channels {
		if ch.live {
			// onGuildCreate, or the next message, starts the scan.
			delete(b.channels, id)
		} else {
			ch.again = true
		}
	}
}

// onGuildCreate schedules scans of a guild's channels. Discord sends the event
// for each guild on connecting, and when the bot joins one.
func (b *Bot) onGuildCreate(_ *discordgo.Session, g *discordgo.GuildCreate) {
	if g.Guild == nil || g.Unavailable {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	for _, c := range g.Channels {
		if (hasMessages(c.Type) || hasThreads(c.Type)) && b.channels[c.ID] == nil &&
			b.can(c.ID, discordgo.PermissionViewChannel) {
			b.enqueue(g.ID, c.ID)
		}
	}
	for _, t := range g.Threads {
		b.enqueueThread(g.ID, t)
	}
}

// enqueueThread schedules a scan of a thread unless it has nothing new. The
// caller must hold b.mu.
func (b *Bot) enqueueThread(guildID string, t *discordgo.Channel) {
	if b.channels[t.ID] != nil {
		return
	}
	if last, err := strconv.ParseUint(t.LastMessageID, 10, 64); err == nil {
		if cursor, err := b.store.Cursor(guildID, b.cfg.Word, t.ID); err == nil && last <= cursor {
			return
		}
	}
	b.enqueue(guildID, t.ID)
}

// scanHistory runs the scheduled scans, one at a time, until ctx is cancelled.
func (b *Bot) scanHistory(ctx context.Context) {
	for {
		b.mu.Lock()
		var id string
		if len(b.queue) > 0 {
			id, b.queue = b.queue[0], b.queue[1:]
		}
		b.mu.Unlock()

		if id == "" {
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
			}
			continue
		}

		err := b.scan(ctx, id)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			b.log.Warn("failed to read message history, will retry", "channel", id, "error", err)
			time.AfterFunc(b.retryDelay, func() {
				b.mu.Lock()
				defer b.mu.Unlock()
				b.requeue(id)
			})
		}
	}
}

// scan counts the messages of a channel that the store does not cover yet, and
// then makes the channel live.
func (b *Bot) scan(ctx context.Context, channelID string) error {
	b.mu.Lock()
	ch := b.channels[channelID]
	b.mu.Unlock()

	for {
		cursor, err := b.store.Cursor(ch.guildID, b.cfg.Word, channelID)
		if err != nil {
			return err
		}
		// Without this permission Discord returns no messages, not an error.
		if b.can(channelID, discordgo.PermissionReadMessageHistory) {
			cursor, err = b.readHistory(ctx, ch.guildID, channelID, cursor)
		} else {
			err = errNoAccess
		}
		if errors.Is(err, errNoAccess) {
			b.log.Warn("cannot read message history, counting only new messages", "channel", channelID, "guild", ch.guildID)
		} else if err != nil {
			return err
		}

		done, err := b.goLive(ch, channelID, cursor)
		if done || err != nil {
			return err
		}
	}
}

// errNoAccess means that the bot may not read a channel's history, or that the
// channel no longer exists.
var errNoAccess = errors.New("no access to message history")

// readHistory counts the messages after cursor and returns the ID of the last
// one. It also schedules scans of the channel's archived threads.
func (b *Bot) readHistory(ctx context.Context, guildID, channelID string, cursor uint64) (uint64, error) {
	c, err := b.session.State.Channel(channelID)
	known := err == nil

	for !known || hasMessages(c.Type) {
		// With "after", Discord returns the oldest messages that follow it.
		msgs, err := b.session.ChannelMessages(channelID, pageSize, "", strconv.FormatUint(cursor, 10), "", discordgo.WithContext(ctx))
		if err != nil {
			return cursor, accessError(err)
		}
		last := cursor
		counts := make(map[string]int)
		for _, m := range msgs {
			id, err := strconv.ParseUint(m.ID, 10, 64)
			if err != nil {
				return cursor, fmt.Errorf("message ID: %w", err)
			}
			last = max(last, id)
			if n := b.matches(m); n > 0 {
				counts[m.Author.ID] += n
			}
		}
		if last == cursor {
			break
		}
		if err := b.recordPage(guildID, channelID, last, counts); err != nil {
			return cursor, err
		}
		cursor = last
	}

	if known && hasThreads(c.Type) {
		if err := b.findArchivedThreads(ctx, guildID, channelID); err != nil {
			return cursor, accessError(err)
		}
	}
	return cursor, nil
}

func (b *Bot) recordPage(guildID, channelID string, cursor uint64, counts map[string]int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return errStopped
	}
	return b.store.Record(guildID, b.cfg.Word, channelID, cursor, counts)
}

// findArchivedThreads schedules scans of the public archived threads in a
// channel. Discord lists only active threads when the bot connects.
func (b *Bot) findArchivedThreads(ctx context.Context, guildID, channelID string) error {
	var before *time.Time
	for {
		list, err := b.session.ThreadsArchived(channelID, before, pageSize, discordgo.WithContext(ctx))
		if err != nil {
			return err
		}
		b.mu.Lock()
		if b.stopped {
			b.mu.Unlock()
			return errStopped
		}
		for _, t := range list.Threads {
			b.enqueueThread(guildID, t)
		}
		b.mu.Unlock()

		if !list.HasMore || len(list.Threads) == 0 {
			return nil
		}
		meta := list.Threads[len(list.Threads)-1].ThreadMetadata
		if meta == nil || before != nil && !meta.ArchiveTimestamp.Before(*before) {
			return nil
		}
		before = &meta.ArchiveTimestamp
	}
}

// goLive counts the messages that arrived during a scan up to scanned, and
// switches the channel to counting messages as they arrive. It returns false if
// the channel must be scanned again first.
func (b *Bot) goLive(ch *channel, channelID string, scanned uint64) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return false, errStopped
	}
	if ch.again {
		ch.again = false
		return false, nil
	}

	newest := scanned
	counts := make(map[string]int)
	for _, m := range ch.pending {
		if m.id > scanned {
			counts[m.userID] += m.n
			newest = max(newest, m.id)
		}
	}
	if newest > scanned {
		if err := b.store.Record(ch.guildID, b.cfg.Word, channelID, newest, counts); err != nil {
			return false, err
		}
	}
	ch.live, ch.pending = true, nil
	ch.scanned, ch.newest, ch.saved = scanned, newest, newest

	if !b.scanning("") {
		b.log.Info("message history is up to date", "channels", len(b.channels))
	}
	return true, nil
}

// scanning reports whether scans of the guild's channels are unfinished. An
// empty ID means any guild. The caller must hold b.mu.
func (b *Bot) scanning(guildID string) bool {
	for _, ch := range b.channels {
		if !ch.live && (guildID == "" || ch.guildID == guildID) {
			return true
		}
	}
	return false
}

// saveProgress records how far each live channel has been handled, so that the
// next start does not read the same messages again. The caller must hold b.mu.
func (b *Bot) saveProgress() {
	for id, ch := range b.channels {
		if !ch.live || ch.newest <= ch.saved {
			continue
		}
		// Without it, the next start only has more to read.
		if err := b.store.Record(ch.guildID, b.cfg.Word, id, ch.newest, nil); err != nil {
			b.log.Warn("failed to save progress", "channel", id, "error", err)
			return
		}
		ch.saved = ch.newest
	}
}

// can reports whether the bot has a permission in a channel. A thread has the
// permissions of its parent. If they are unknown it returns true, so that
// Discord decides.
func (b *Bot) can(channelID string, permission int64) bool {
	state := b.session.State
	state.RLock()
	user := state.User
	state.RUnlock()
	c, err := state.Channel(channelID)
	if err != nil || user == nil {
		return true
	}
	if c.IsThread() {
		channelID = c.ParentID
	}
	have, err := state.UserChannelPermissions(user.ID, channelID)
	return err != nil || have&permission != 0
}

// accessError turns a refusal by Discord into errNoAccess.
func accessError(err error) error {
	var restErr *discordgo.RESTError
	if errors.As(err, &restErr) && restErr.Response != nil {
		switch restErr.Response.StatusCode {
		case http.StatusForbidden, http.StatusNotFound:
			return errNoAccess
		}
	}
	return err
}

// hasMessages reports whether channels of type t contain messages themselves.
func hasMessages(t discordgo.ChannelType) bool {
	switch t {
	case discordgo.ChannelTypeGuildText, discordgo.ChannelTypeGuildNews,
		discordgo.ChannelTypeGuildVoice, discordgo.ChannelTypeGuildStageVoice,
		discordgo.ChannelTypeGuildNewsThread, discordgo.ChannelTypeGuildPublicThread,
		discordgo.ChannelTypeGuildPrivateThread:
		return true
	}
	return false
}

// hasThreads reports whether channels of type t can contain threads.
func hasThreads(t discordgo.ChannelType) bool {
	switch t {
	case discordgo.ChannelTypeGuildText, discordgo.ChannelTypeGuildNews,
		discordgo.ChannelTypeGuildForum, discordgo.ChannelTypeGuildMedia:
		return true
	}
	return false
}
