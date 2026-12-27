package bot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const canRead = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory

// fakeHistory serves the messages and archived threads of a guild, like
// Discord does.
type fakeHistory struct {
	mu       sync.Mutex
	messages map[string][]*discordgo.Message // By channel ID, oldest first.
	archived map[string][]*discordgo.Channel // By parent ID, newest first.
	fetches  map[string]int                  // Message requests by channel ID.
	status   int                             // If set, the reply to message requests.
	// afterFetch, if set, runs after a page is chosen but before it is sent.
	afterFetch func(channelID string, page []*discordgo.Message)
}

func newFakeHistory() *fakeHistory {
	return &fakeHistory{
		messages: map[string][]*discordgo.Message{},
		archived: map[string][]*discordgo.Channel{},
		fetches:  map[string]int{},
	}
}

func (h *fakeHistory) add(channelID string, id int, userID, content string) *discordgo.Message {
	m := &discordgo.Message{
		ID: strconv.Itoa(id), ChannelID: channelID, Content: content, Author: &discordgo.User{ID: userID},
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.messages[channelID] = append(h.messages[channelID], m)
	return m
}

func (h *fakeHistory) setStatus(status int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = status
}

func (h *fakeHistory) fetchCount(channelID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fetches[channelID]
}

func (h *fakeHistory) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion+"/channels/"), "/")
	id, query := path[0], r.URL.Query()

	if path[1] == "threads" {
		h.mu.Lock()
		defer h.mu.Unlock()
		list := discordgo.ThreadsList{}
		for _, t := range h.archived[id] {
			before, err := time.Parse(time.RFC3339, query.Get("before"))
			if err != nil || t.ThreadMetadata.ArchiveTimestamp.Before(before) {
				list.Threads = append(list.Threads, t)
			}
		}
		// A small page, to test paging.
		if len(list.Threads) > 2 {
			list.Threads, list.HasMore = list.Threads[:2], true
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}

	h.mu.Lock()
	h.fetches[id]++
	status, hook := h.status, h.afterFetch
	after, _ := strconv.Atoi(query.Get("after"))
	limit, _ := strconv.Atoi(query.Get("limit"))
	page := []*discordgo.Message{}
	for _, m := range h.messages[id] {
		if n, _ := strconv.Atoi(m.ID); n > after && len(page) < limit {
			page = append(page, m)
		}
	}
	h.mu.Unlock()
	slices.Reverse(page) // Discord sends the newest first.

	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if hook != nil {
		hook(id, page)
	}
	_ = json.NewEncoder(w).Encode(page)
}

func testGuild(permissions int64, channels ...*discordgo.Channel) *discordgo.GuildCreate {
	for _, c := range channels {
		c.GuildID = "guild-1"
	}
	return &discordgo.GuildCreate{Guild: &discordgo.Guild{
		ID: "guild-1", Channels: channels,
		Roles:   []*discordgo.Role{{ID: "guild-1", Permissions: permissions}},
		Members: []*discordgo.Member{{GuildID: "guild-1", User: &discordgo.User{ID: "bot-1"}}},
	}}
}

func textChannel(id string) *discordgo.Channel {
	return &discordgo.Channel{ID: id, Type: discordgo.ChannelTypeGuildText}
}

func thread(id, parentID string, archived time.Time) *discordgo.Channel {
	return &discordgo.Channel{
		ID: id, ParentID: parentID, GuildID: "guild-1", Type: discordgo.ChannelTypeGuildPublicThread,
		ThreadMetadata: &discordgo.ThreadMetadata{Archived: true, ArchiveTimestamp: archived},
	}
}

// scanGuild starts a bot that scans the guild, and stops it with the test.
func scanGuild(t *testing.T, st Store, h *fakeHistory, g *discordgo.GuildCreate) (*Bot, *fakeDiscord, func() string) {
	t.Helper()
	b, discord, logs := newTestBot(t, st)
	discord.history = h.serve
	b.retryDelay = 10 * time.Millisecond
	connect(t, b, g)

	ctx, cancel := context.WithCancel(context.Background())
	b.stopScan = cancel
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.scanHistory(ctx)
	}()
	stop := sync.OnceFunc(func() {
		_ = b.Stop()
		<-done
	})
	t.Cleanup(stop)
	return b, discord, func() string {
		stop()
		return logs.String()
	}
}

// connect delivers the events that start a gateway session.
func connect(t *testing.T, b *Bot, g *discordgo.GuildCreate) {
	t.Helper()
	b.session.State.User = &discordgo.User{ID: "bot-1"}
	require.NoError(t, b.session.State.GuildAdd(g.Guild))
	b.onReady(b.session, &discordgo.Ready{})
	b.onGuildCreate(b.session, g)
}

func waitScanned(t *testing.T, b *Bot) {
	t.Helper()
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.scanning("")
	}, 5*time.Second, time.Millisecond)
}

func deliver(b *Bot, m *discordgo.Message) {
	c := *m
	c.GuildID = "guild-1"
	b.onMessageCreate(b.session, &discordgo.MessageCreate{Message: &c})
}

func TestHistoryIsCountedOnce(t *testing.T) {
	h := newFakeHistory()
	for i := 1; i <= 250; i++ {
		h.add("10", i, "user-1", "banana")
	}
	h.add("10", 251, "user-2", "banana banana")
	h.add("10", 252, "user-2", "apple")
	h.add("10", 253, "bot-2", "banana").Author.Bot = true
	h.add("10", 254, "user-2", "banana").WebhookID = "hook-1"
	h.add("10", 255, "user-2", "banana").Type = discordgo.MessageTypeThreadCreated
	h.add("11", 300, "user-2", "banana")

	st := &fakeStore{}
	voice := &discordgo.Channel{ID: "11", Type: discordgo.ChannelTypeGuildVoice}
	category := &discordgo.Channel{ID: "12", Type: discordgo.ChannelTypeGuildCategory}
	b, _, stop := scanGuild(t, st, h, testGuild(canRead, textChannel("10"), voice, category))
	waitScanned(t, b)
	want := map[string]int{"guild-1/banana/user-1": 250, "guild-1/banana/user-2": 3}
	assert.Equal(t, want, st.snapshot())
	assert.Zero(t, h.fetchCount("12"), "categories have no messages")

	// Live messages count on top, even slightly out of order, but messages that
	// the scan covered do not count again.
	deliver(b, h.add("10", 401, "user-2", "banana"))
	deliver(b, h.add("10", 400, "user-2", "banana"))
	deliver(b, h.messages["10"][0])
	want["guild-1/banana/user-2"] = 5
	assert.Equal(t, want, st.snapshot())
	deliver(b, h.add("10", 402, "user-1", "apple"))
	stop()

	// After a restart only messages sent meanwhile are counted.
	h.add("10", 500, "user-1", "banana")
	before := h.fetchCount("10")
	b, _, _ = scanGuild(t, st, h, testGuild(canRead, textChannel("10"), voice))
	waitScanned(t, b)
	want["guild-1/banana/user-1"] = 251
	assert.Equal(t, want, st.snapshot())
	assert.Equal(t, 2, h.fetchCount("10")-before, "old messages must not be read again")
	assert.EqualValues(t, 500, st.cursors["guild-1/banana/10"])
}

func TestStopSavesProgress(t *testing.T) {
	st := &fakeStore{}
	b, _, stop := scanGuild(t, st, newFakeHistory(), testGuild(canRead, textChannel("10")))
	waitScanned(t, b)
	deliver(b, &discordgo.Message{ID: "7", ChannelID: "10", Author: &discordgo.User{ID: "user-1"}, Content: "apple"})
	assert.Zero(t, st.cursors["guild-1/banana/10"], "a message without the word is not worth a write")
	stop()
	assert.EqualValues(t, 7, st.cursors["guild-1/banana/10"])
}

func TestHistoryOfThreads(t *testing.T) {
	h := newFakeHistory()
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	h.archived["10"] = []*discordgo.Channel{thread("23", "10", day(5)), thread("22", "10", day(4)), thread("21", "10", day(3))}
	h.archived["15"] = []*discordgo.Channel{thread("24", "15", day(1))}
	for i, id := range []string{"20", "21", "22", "23", "24"} {
		h.add(id, 100+i, "user-1", "banana")
	}
	h.archived["10"][0].LastMessageID = "103"

	forum := &discordgo.Channel{ID: "15", Type: discordgo.ChannelTypeGuildForum}
	guild := func() *discordgo.GuildCreate {
		g := testGuild(canRead, textChannel("10"), forum)
		active := thread("20", "10", time.Time{})
		active.LastMessageID = "100"
		g.Threads = []*discordgo.Channel{active}
		return g
	}
	st := &fakeStore{}
	b, _, stop := scanGuild(t, st, h, guild())
	waitScanned(t, b)
	want := map[string]int{"guild-1/banana/user-1": 5}
	assert.Equal(t, want, st.snapshot())
	assert.Zero(t, h.fetchCount("15"), "forums contain only threads")
	stop()

	active, archived := h.fetchCount("20"), h.fetchCount("23")
	b, _, _ = scanGuild(t, st, h, guild())
	waitScanned(t, b)
	assert.Equal(t, want, st.snapshot())
	assert.Equal(t, active, h.fetchCount("20"), "threads with nothing new must be skipped")
	assert.Equal(t, archived, h.fetchCount("23"), "threads with nothing new must be skipped")

	// A thread created while the bot runs is found by its first message.
	deliver(b, h.add("30", 200, "user-1", "banana"))
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 6}, st.snapshot())
}

// TestMessagesDuringScan covers messages that arrive while history is read,
// whether or not the page being read already contains them.
func TestMessagesDuringScan(t *testing.T) {
	h := newFakeHistory()
	h.add("10", 1, "user-1", "banana")
	st := &fakeStore{}
	bots := make(chan *Bot, 1)
	var once sync.Once
	h.afterFetch = func(_ string, page []*discordgo.Message) {
		if len(page) > 0 {
			return
		}
		once.Do(func() {
			b := <-bots
			deliver(b, page0(h, "10"))
			deliver(b, h.add("10", 2, "user-1", "banana"))
		})
	}
	b, _, _ := scanGuild(t, st, h, testGuild(canRead, textChannel("10")))
	bots <- b
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 2}, st.snapshot())
	assert.EqualValues(t, 2, st.cursors["guild-1/banana/10"])
}

func page0(h *fakeHistory, channelID string) *discordgo.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.messages[channelID][0]
}

func TestReconnectCountsMissedMessages(t *testing.T) {
	h := newFakeHistory()
	h.add("10", 1, "user-1", "banana")
	st := &fakeStore{}
	b, _, _ := scanGuild(t, st, h, testGuild(canRead, textChannel("10")))
	waitScanned(t, b)

	h.add("10", 2, "user-1", "banana") // Not delivered.
	connect(t, b, testGuild(canRead, textChannel("10")))
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 2}, st.snapshot())
}

// TestReconnectDuringScan checks that a scan which already read the last page
// looks again after a reconnection.
func TestReconnectDuringScan(t *testing.T) {
	h := newFakeHistory()
	st := &fakeStore{}
	bots := make(chan *Bot, 1)
	var once sync.Once
	h.afterFetch = func(string, []*discordgo.Message) {
		once.Do(func() {
			b := <-bots
			h.add("10", 1, "user-1", "banana") // Not delivered.
			b.onReady(b.session, &discordgo.Ready{})
		})
	}
	b, _, _ := scanGuild(t, st, h, testGuild(canRead, textChannel("10")))
	bots <- b
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 1}, st.snapshot())
}

func TestHistoryWithoutAccess(t *testing.T) {
	tests := []struct {
		name        string
		permissions int64
		status      int
		wantFetches bool
	}{
		{name: "no Read Message History", permissions: discordgo.PermissionViewChannel},
		{name: "refused by Discord", permissions: canRead, status: http.StatusForbidden, wantFetches: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newFakeHistory()
			h.setStatus(tt.status)
			h.add("10", 1, "user-1", "banana")
			st := &fakeStore{}
			b, _, stop := scanGuild(t, st, h, testGuild(tt.permissions, textChannel("10")))
			waitScanned(t, b)
			assert.Empty(t, st.snapshot())
			assert.Equal(t, tt.wantFetches, h.fetchCount("10") > 0)

			deliver(b, h.add("10", 2, "user-1", "banana"))
			assert.Equal(t, map[string]int{"guild-1/banana/user-1": 1}, st.snapshot())
			assert.Contains(t, stop(), "counting only new messages")
		})
	}

	t.Run("hidden channel", func(t *testing.T) {
		b, _, _ := scanGuild(t, &fakeStore{}, newFakeHistory(), testGuild(0, textChannel("10")))
		b.mu.Lock()
		defer b.mu.Unlock()
		assert.Empty(t, b.channels)
	})
}

func TestScanRetries(t *testing.T) {
	h := newFakeHistory()
	h.setStatus(http.StatusInternalServerError)
	h.add("10", 1, "user-1", "banana")
	st := &fakeStore{}
	b, _, stop := scanGuild(t, st, h, testGuild(canRead, textChannel("10")))
	require.Eventually(t, func() bool { return h.fetchCount("10") >= 2 }, 5*time.Second, time.Millisecond)
	deliver(b, h.add("10", 2, "user-1", "banana"))

	h.setStatus(0)
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 2}, st.snapshot())
	assert.Contains(t, stop(), "will retry")
}

func TestStoreErrorIsRetried(t *testing.T) {
	h := newFakeHistory()
	st := &fakeStore{}
	b, _, _ := scanGuild(t, st, h, testGuild(canRead, textChannel("10")))
	waitScanned(t, b)

	st.setErr(errors.New("disk full"))
	deliver(b, h.add("10", 1, "user-1", "banana"))
	st.setErr(nil)
	deliver(b, h.add("10", 2, "user-1", "banana"))
	waitScanned(t, b)
	assert.Equal(t, map[string]int{"guild-1/banana/user-1": 2}, st.snapshot())
}

func TestLeaderboardDuringScan(t *testing.T) {
	b, discord, _ := newTestBot(t, &fakeStore{})
	b.channels["10"] = &channel{guildID: "guild-1"}

	b.onInteractionCreate(b.session, command("guild-1", leaderboardCommand))
	assert.Contains(t, string(discord.next(t).Body), scanningNote)
	b.onInteractionCreate(b.session, command("guild-2", leaderboardCommand))
	assert.NotContains(t, string(discord.next(t).Body), scanningNote, "other guilds are complete")
}
