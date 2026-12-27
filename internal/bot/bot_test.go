package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/go-hclog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"discord-counter/internal/config"
	"discord-counter/internal/leaderboard"
)

const (
	testToken            = "test-token"
	testInteractionToken = "test-interaction-token"
	testWord             = "banana"
	callbackPath         = "/interactions/interaction-1/" + testInteractionToken + "/callback"
	commandsPath         = "/applications/app-1/commands"
)

// fakeStore is an in-memory Store.
type fakeStore struct {
	mu     sync.Mutex
	counts map[string]int // Keyed by "guild/word/user".
	// cursors is keyed by "guild/word/channel".
	cursors map[string]uint64
	err     error
}

func (f *fakeStore) Record(guildID, word, channelID string, cursor uint64, counts map[string]int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.counts == nil {
		f.counts = map[string]int{}
	}
	if f.cursors == nil {
		f.cursors = map[string]uint64{}
	}
	for userID, n := range counts {
		f.counts[guildID+"/"+word+"/"+userID] += n
	}
	key := guildID + "/" + word + "/" + channelID
	f.cursors[key] = max(f.cursors[key], cursor)
	return nil
}

func (f *fakeStore) Cursor(guildID, word, channelID string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursors[guildID+"/"+word+"/"+channelID], f.err
}

func (f *fakeStore) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeStore) Counts(guildID, word string) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]int{}
	for key, n := range f.counts {
		if user, ok := strings.CutPrefix(key, guildID+"/"+word+"/"); ok {
			out[user] = n
		}
	}
	return out, nil
}

func (f *fakeStore) snapshot() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.counts {
		out[k] = v
	}
	return out
}

// request is a REST call received by fakeDiscord.
type request struct {
	Method string
	Path   string // Without the "/api/vN" prefix.
	Body   []byte
}

// fakeDiscord stands in for Discord's REST API and gateway.
type fakeDiscord struct {
	server   *httptest.Server
	requests chan request
	// status is the reply to REST calls other than the gateway lookup.
	status int
	// beforeReply, if set, runs before those replies.
	beforeReply func()
	// gateway serves a gateway connection. The connection closes on return.
	gateway func(conn *websocket.Conn)
	// history serves message history and archived threads. By default there is
	// none.
	history http.HandlerFunc
}

func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{requests: make(chan request, 10), status: http.StatusOK}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeDiscord) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion)
	switch path {
	case "/ws/":
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		f.gateway(conn)
	case "/gateway":
		fmt.Fprintf(w, `{"url":"ws%s/ws"}`, strings.TrimPrefix(f.server.URL, "http"))
	default:
		if r.Method == http.MethodGet {
			if f.history != nil {
				f.history(w, r)
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.requests <- request{Method: r.Method, Path: path, Body: body}
		if f.beforeReply != nil {
			f.beforeReply()
		}
		w.WriteHeader(f.status)
		if r.Method == http.MethodPut {
			_, _ = w.Write([]byte(`[]`))
		}
	}
}

// RoundTrip redirects every request to the fake server.
func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	target, err := url.Parse(f.server.URL)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fakeDiscord) next(t *testing.T) request {
	t.Helper()
	select {
	case r := <-f.requests:
		return r
	case <-time.After(5 * time.Second):
		require.FailNow(t, "no request received")
		return request{}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newTestBot returns a Bot that talks to a fake Discord, with simple stand-ins
// for the counter and leaderboard packages, and the buffer it logs to.
func newTestBot(t *testing.T, st Store) (*Bot, *fakeDiscord, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	log := hclog.New(&hclog.LoggerOptions{Level: hclog.Trace, Output: logs, Mutex: &sync.Mutex{}})
	cfg := config.Config{Token: testToken, Word: testWord, LeaderboardSize: 3}

	b, err := New(cfg, st, log)
	require.NoError(t, err)

	discord := newFakeDiscord(t)
	b.session.Client = &http.Client{Transport: discord}
	b.session.ShouldReconnectOnError = false

	b.count = strings.Count
	b.top = func(counts map[string]int, limit int) []leaderboard.Entry {
		assert.Equal(t, 3, limit)
		var entries []leaderboard.Entry
		for user, n := range counts {
			entries = append(entries, leaderboard.Entry{UserID: user, Count: n})
		}
		return entries
	}
	b.embed = func(word string, entries []leaderboard.Entry) *discordgo.MessageEmbed {
		return &discordgo.MessageEmbed{Title: word, Description: fmt.Sprint(entries)}
	}
	return b, discord, logs
}

func command(guildID, name string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "interaction-1", Token: testInteractionToken, GuildID: guildID,
		Type: discordgo.InteractionApplicationCommand,
		Data: discordgo.ApplicationCommandInteractionData{Name: name},
	}}
}

func click(guildID, customID string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "interaction-1", Token: testInteractionToken, GuildID: guildID,
		Type: discordgo.InteractionMessageComponent,
		Data: discordgo.MessageComponentInteractionData{
			CustomID: customID, ComponentType: discordgo.ButtonComponent,
		},
	}}
}

// leaderboardJSON is the expected reply. The type is 4 for a new message and
// 7 for an update of the existing one.
func leaderboardJSON(responseType int, description string) string {
	return fmt.Sprintf(`{
		"type": %d,
		"data": {
			"tts": false,
			"content": "",
			"embeds": [{"title": "banana", "description": %q}],
			"components": [{"type": 1, "components": [{
				"type": 2, "style": 2, "label": "Refresh", "disabled": false,
				"emoji": {"name": "🔄"}, "custom_id": "leaderboard:refresh"
			}]}],
			"allowed_mentions": {"parse": [], "replied_user": false}
		}
	}`, responseType, description)
}

func TestNew(t *testing.T) {
	b, err := New(config.Config{Token: testToken}, &fakeStore{}, hclog.NewNullLogger())
	require.NoError(t, err)

	assert.Equal(t, discordgo.IntentGuilds|discordgo.IntentGuildMessages|discordgo.IntentMessageContent,
		b.session.Identify.Intents)
	assert.Equal(t, discordgo.LogError, b.session.LogLevel)
	assert.NotNil(t, b.count)
	assert.NotNil(t, b.top)
	assert.NotNil(t, b.embed)
}

func TestOnMessageCreate(t *testing.T) {
	user := &discordgo.User{ID: "user-1"}
	tests := []struct {
		name string
		msg  *discordgo.Message
		want map[string]int
	}{
		{"counts matches", &discordgo.Message{GuildID: "guild-1", Author: user, Content: "banana banana"},
			map[string]int{"guild-1/banana/user-1": 2}},
		{"reply", &discordgo.Message{GuildID: "guild-1", Author: user, Type: discordgo.MessageTypeReply, Content: "banana"},
			map[string]int{"guild-1/banana/user-1": 1}},
		{"system message", &discordgo.Message{GuildID: "guild-1", Author: user, Type: discordgo.MessageTypeThreadCreated, Content: "banana"}, map[string]int{}},
		{"no match", &discordgo.Message{GuildID: "guild-1", Author: user, Content: "apple"}, map[string]int{}},
		{"bot", &discordgo.Message{GuildID: "guild-1", Author: &discordgo.User{ID: "bot-1", Bot: true}, Content: "banana"}, map[string]int{}},
		{"webhook", &discordgo.Message{GuildID: "guild-1", Author: user, WebhookID: "hook-1", Content: "banana"}, map[string]int{}},
		{"nil author", &discordgo.Message{GuildID: "guild-1", Content: "banana"}, map[string]int{}},
		{"direct message", &discordgo.Message{Author: user, Content: "banana"}, map[string]int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &fakeStore{}
			b, _, _ := newTestBot(t, st)
			b.channels["10"] = &channel{guildID: "guild-1", live: true}
			tt.msg.ID, tt.msg.ChannelID = "1", "10"
			b.onMessageCreate(b.session, &discordgo.MessageCreate{Message: tt.msg})
			assert.Equal(t, tt.want, st.snapshot())
		})
	}
}

func TestOnMessageCreateStoreError(t *testing.T) {
	b, _, logs := newTestBot(t, &fakeStore{err: errors.New("disk full")})
	b.channels["10"] = &channel{guildID: "guild-1", live: true}
	b.onMessageCreate(b.session, &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "1", ChannelID: "10", GuildID: "guild-1", Author: &discordgo.User{ID: "user-1"}, Content: "secret banana",
	}})
	assert.Contains(t, logs.String(), "disk full")
	assert.NotContains(t, logs.String(), "secret")
}

func TestStopWaitsForCounts(t *testing.T) {
	st := &fakeStore{}
	b, _, _ := newTestBot(t, st)
	b.channels["10"] = &channel{guildID: "guild-1", live: true}
	msg := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "1", ChannelID: "10", GuildID: "guild-1", Author: &discordgo.User{ID: "user-1"}, Content: "banana",
	}}
	started, release := make(chan struct{}), make(chan struct{})
	b.count = func(string, string) int {
		close(started)
		<-release
		return 1
	}
	go b.onMessageCreate(b.session, msg)
	<-started

	stopped := make(chan error, 1)
	go func() { stopped <- b.Stop() }()
	select {
	case <-stopped:
		assert.Fail(t, "Stop returned while a message was being counted")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-stopped)
	want := map[string]int{"guild-1/banana/user-1": 1}
	assert.Equal(t, want, st.snapshot())

	b.onMessageCreate(b.session, msg)
	assert.Equal(t, want, st.snapshot(), "messages after Stop must be ignored")
}

func TestLeaderboardCommandAndRefresh(t *testing.T) {
	st := &fakeStore{counts: map[string]int{"guild-1/banana/user-1": 2, "guild-2/banana/user-2": 9}}
	b, discord, _ := newTestBot(t, st)

	b.onInteractionCreate(b.session, command("guild-1", "leaderboard"))
	got := discord.next(t)
	assert.Equal(t, http.MethodPost, got.Method)
	assert.Equal(t, callbackPath, got.Path)
	assert.JSONEq(t, leaderboardJSON(4, "[{user-1 2}]"), string(got.Body))

	require.NoError(t, st.Record("guild-1", testWord, "10", 1, map[string]int{"user-1": 3}))
	b.onInteractionCreate(b.session, click("guild-1", refreshButtonID))
	got = discord.next(t)
	assert.Equal(t, callbackPath, got.Path)
	assert.JSONEq(t, leaderboardJSON(7, "[{user-1 5}]"), string(got.Body))
}

func TestInteractionStoreError(t *testing.T) {
	tests := map[string]*discordgo.InteractionCreate{
		"command": command("guild-1", leaderboardCommand),
		"refresh": click("guild-1", refreshButtonID),
	}
	for name, interaction := range tests {
		t.Run(name, func(t *testing.T) {
			b, discord, logs := newTestBot(t, &fakeStore{err: errors.New("disk full")})
			b.onInteractionCreate(b.session, interaction)

			// Type 4 is a new message; 64 marks it as ephemeral.
			assert.JSONEq(t, `{
				"type": 4,
				"data": {
					"tts": false,
					"content": "Sorry, the leaderboard is not available right now. Please try again later.",
					"embeds": null,
					"components": null,
					"allowed_mentions": {"parse": [], "replied_user": false},
					"flags": 64
				}
			}`, string(discord.next(t).Body))
			assert.Contains(t, logs.String(), "disk full")
		})
	}
}

func TestIgnoredInteractions(t *testing.T) {
	tests := map[string]*discordgo.InteractionCreate{
		"other command":             command("guild-1", "other"),
		"command in direct message": command("", leaderboardCommand),
		"other button":              click("guild-1", "other:refresh"),
		"button in direct message":  click("", refreshButtonID),
		"ping": {Interaction: &discordgo.Interaction{
			GuildID: "guild-1", Type: discordgo.InteractionPing}},
	}
	for name, interaction := range tests {
		t.Run(name, func(t *testing.T) {
			b, discord, _ := newTestBot(t, &fakeStore{})
			b.onInteractionCreate(b.session, interaction)
			assert.Empty(t, discord.requests)
		})
	}
}

func TestInteractionResponseErrorHidesToken(t *testing.T) {
	b, _, logs := newTestBot(t, &fakeStore{})
	b.session.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	b.onInteractionCreate(b.session, command("guild-1", leaderboardCommand))
	assert.Contains(t, logs.String(), "connection refused")
	assert.NotContains(t, logs.String(), testInteractionToken)
}

func TestLibraryLogger(t *testing.T) {
	tests := map[int]string{
		discordgo.LogError:         "[ERROR]",
		discordgo.LogWarning:       "[WARN]",
		discordgo.LogInformational: "[INFO]",
		discordgo.LogDebug:         "[DEBUG]",
	}
	for level, want := range tests {
		t.Run(want, func(t *testing.T) {
			var buf bytes.Buffer
			log := hclog.New(&hclog.LoggerOptions{Level: hclog.Trace, Output: &buf})
			newLibraryLogger(log)(level, 0, "problem %d", 7)
			assert.Contains(t, buf.String(), want)
			assert.Contains(t, buf.String(), "problem 7")
		})
	}
}

// handshake performs the gateway handshake up to the identify packet, which it
// returns.
func handshake(conn *websocket.Conn) (identify []byte, err error) {
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`)); err != nil {
		return nil, err
	}
	_, identify, err = conn.ReadMessage()
	return identify, err
}

const readyEvent = `{"op":0,"s":1,"t":"READY","d":{"v":9,"session_id":"session-1",` +
	`"user":{"id":"bot-1","bot":true},"application":{"id":"app-1"},"guilds":[]}}`

// readUntilClosed discards messages, such as heartbeats, until the connection
// ends, and returns the reason.
func readUntilClosed(conn *websocket.Conn) error {
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return err
		}
	}
}

func TestStartHandleEventsStop(t *testing.T) {
	st := &fakeStore{}
	b, discord, logs := newTestBot(t, st)

	identified := make(chan []byte, 1)
	events := make(chan string)
	defer close(events)
	closed := make(chan error, 1)
	discord.gateway = func(conn *websocket.Conn) {
		identify, err := handshake(conn)
		if err != nil {
			return
		}
		identified <- identify
		_ = conn.WriteMessage(websocket.TextMessage, []byte(readyEvent))
		go func() {
			for event := range events {
				_ = conn.WriteMessage(websocket.TextMessage, []byte(event))
			}
		}()
		closed <- readUntilClosed(conn)
	}

	require.NoError(t, b.Start())

	var identify struct {
		Data struct {
			Token   string           `json:"token"`
			Intents discordgo.Intent `json:"intents"`
		} `json:"d"`
	}
	require.NoError(t, json.Unmarshal(<-identified, &identify))
	assert.Equal(t, "Bot "+testToken, identify.Data.Token)
	assert.Equal(t, intents, identify.Data.Intents)

	got := discord.next(t)
	assert.Equal(t, http.MethodPut, got.Method)
	assert.Equal(t, commandsPath, got.Path)
	assert.JSONEq(t, `[{
		"name": "leaderboard", "type": 1, "contexts": [0], "options": null,
		"description": "Show who says the counted word most often"
	}]`, string(got.Body))

	events <- `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"1","guild_id":"guild-1",` +
		`"channel_id":"10","content":"banana banana","author":{"id":"user-1"}}}`
	require.Eventually(t, func() bool {
		return st.snapshot()["guild-1/banana/user-1"] == 2
	}, 5*time.Second, 5*time.Millisecond)

	events <- `{"op":0,"s":3,"t":"INTERACTION_CREATE","d":{"id":"interaction-1","type":2,` +
		`"token":"` + testInteractionToken + `","guild_id":"guild-1","data":{"id":"command-1","name":"leaderboard","type":1}}}`
	assert.JSONEq(t, leaderboardJSON(4, "[{user-1 2}]"), string(discord.next(t).Body))

	events <- `{"op":0,"s":4,"t":"INTERACTION_CREATE","d":{"id":"interaction-1","type":3,` +
		`"token":"` + testInteractionToken + `","guild_id":"guild-1","data":{"custom_id":"leaderboard:refresh","component_type":2}}}`
	assert.JSONEq(t, leaderboardJSON(7, "[{user-1 2}]"), string(discord.next(t).Body))

	require.NoError(t, b.Stop())
	assert.True(t, websocket.IsCloseError(<-closed, websocket.CloseNormalClosure))
	assert.Empty(t, discord.requests, "Stop must not delete the command")
	assert.NotContains(t, logs.String(), testToken)
}

func TestStartConnectionRejected(t *testing.T) {
	tests := []struct {
		name       string
		code       int
		wantIntent bool
	}{
		{"disallowed intents", closeDisallowedIntents, true},
		{"authentication failed", 4004, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, discord, _ := newTestBot(t, &fakeStore{})
			discord.gateway = func(conn *websocket.Conn) {
				if _, err := handshake(conn); err != nil {
					return
				}
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(tt.code, "rejected"))
			}

			err := b.Start()
			var closeErr *websocket.CloseError
			require.ErrorAs(t, err, &closeErr)
			assert.Equal(t, tt.code, closeErr.Code)
			assert.Equal(t, tt.wantIntent, strings.Contains(err.Error(), "Message Content intent"))
			assert.NotContains(t, err.Error(), testToken)
			assert.Empty(t, discord.requests)
		})
	}
}

func TestStartRegistrationFailure(t *testing.T) {
	b, discord, _ := newTestBot(t, &fakeStore{})
	discord.status = http.StatusForbidden
	heartbeat := make(chan struct{})
	discord.beforeReply = func() { <-heartbeat }
	closed := make(chan error, 1)
	discord.gateway = func(conn *websocket.Conn) {
		// discordgo's heartbeat goroutine outlives the session if the session
		// closes before the first heartbeat, so fail registration after it.
		defer close(heartbeat)
		if _, err := handshake(conn); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(readyEvent))
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		heartbeat <- struct{}{}
		closed <- readUntilClosed(conn)
	}

	err := b.Start()
	require.ErrorContains(t, err, "register commands")
	var restErr *discordgo.RESTError
	require.ErrorAs(t, err, &restErr)
	assert.Equal(t, http.StatusForbidden, restErr.Response.StatusCode)
	assert.True(t, websocket.IsCloseError(<-closed, websocket.CloseNormalClosure), "session must be closed")
}

func TestRegisterCommandsWithoutApplicationID(t *testing.T) {
	b, discord, _ := newTestBot(t, &fakeStore{})
	require.ErrorContains(t, b.registerCommands(), "application ID")
	assert.Empty(t, discord.requests)
}

func TestWithoutURL(t *testing.T) {
	cause := errors.New("connection refused")
	withURL := &url.Error{Op: "Post", URL: "https://discord.example/" + testInteractionToken, Err: cause}

	tests := map[string]error{
		"plain error":       cause,
		"URL error":         withURL,
		"wrapped URL error": fmt.Errorf("respond: %w", withURL),
	}
	for name, err := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, cause, withoutURL(err))
		})
	}
}
