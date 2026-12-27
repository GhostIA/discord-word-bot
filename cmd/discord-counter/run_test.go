package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"discord-counter/internal/store"
)

const (
	testToken = "test-token"
	waitTime  = 5 * time.Second

	// runMainEnv makes the test binary behave like the real command.
	runMainEnv = "DISCORD_COUNTER_TEST_RUN_MAIN"
)

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// setEnv sets the token and clears the other DISCORD_COUNTER_* variables, so
// that the surrounding environment cannot affect a test.
func setEnv(t *testing.T, token string) {
	t.Helper()
	t.Setenv("DISCORD_COUNTER_TOKEN", token)
	for _, name := range []string{"WORD", "DATA_FILE", "LOG_LEVEL", "LEADERBOARD_SIZE"} {
		t.Setenv("DISCORD_COUNTER_"+name, "")
	}
}

// syncBuffer is a bytes.Buffer that is safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakeDiscord stands in for Discord's REST API and gateway.
type fakeDiscord struct {
	server *httptest.Server
	// commandStatus is the reply to registering commands.
	commandStatus int
	// ready receives each gateway connection once its handshake is done.
	ready chan *websocket.Conn
	// replies receives the bodies of interaction responses.
	replies chan []byte
	// history is the reply to requests for messages after ID 0.
	history string
	// lastID is the ID of the last message sent.
	lastID int
}

// newFakeDiscord starts a fake Discord and sends all HTTP requests that use the
// default transport to it for the rest of the test, so that nothing can reach
// the real one.
func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{
		commandStatus: http.StatusOK,
		ready:         make(chan *websocket.Conn, 1),
		replies:       make(chan []byte, 1),
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	target, err := url.Parse(f.server.URL)
	require.NoError(t, err)

	original := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
		return original.RoundTrip(r)
	})
	t.Cleanup(func() {
		http.DefaultTransport = original
		f.server.Close()
	})
	return f
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (f *fakeDiscord) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/ws/"):
		f.serveGateway(w, r)
	case strings.HasSuffix(r.URL.Path, "/gateway"):
		fmt.Fprintf(w, `{"url":"ws%s/ws"}`, strings.TrimPrefix(f.server.URL, "http"))
	case strings.HasSuffix(r.URL.Path, "/applications/app-1/commands"):
		w.WriteHeader(f.commandStatus)
		_, _ = w.Write([]byte(`[]`))
	case strings.HasSuffix(r.URL.Path, "/messages"):
		if f.history != "" && r.URL.Query().Get("after") == "0" {
			_, _ = w.Write([]byte(f.history))
		} else {
			_, _ = w.Write([]byte(`[]`))
		}
	case strings.HasSuffix(r.URL.Path, "/callback"):
		body, _ := io.ReadAll(r.Body)
		f.replies <- body
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDiscord) serveGateway(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	if conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`)) != nil {
		return
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		return
	}
	if conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"v":9,"session_id":"session-1",`+
		`"user":{"id":"bot-1","bot":true},"application":{"id":"app-1"},"guilds":[]}}`)) != nil {
		return
	}
	f.ready <- conn
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// runningBot is the command running against a fakeDiscord.
type runningBot struct {
	discord *fakeDiscord
	conn    *websocket.Conn
	seq     int
	logs    *syncBuffer
	cancel  context.CancelFunc
	done    chan error
}

// startBot runs the command with args and waits until it is connected.
func startBot(t *testing.T, discord *fakeDiscord, args ...string) *runningBot {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b := &runningBot{discord: discord, seq: 1, logs: &syncBuffer{}, cancel: cancel, done: make(chan error, 1)}
	t.Cleanup(cancel)

	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetErr(b.logs)
	go func() { b.done <- cmd.ExecuteContext(ctx) }()

	select {
	case b.conn = <-discord.ready:
	case err := <-b.done:
		require.FailNow(t, "command ended early", "error: %v", err)
	case <-time.After(waitTime):
		require.FailNow(t, "bot did not connect")
	}
	require.Eventually(t, func() bool {
		return strings.Contains(b.logs.String(), "bot is running")
	}, waitTime, 5*time.Millisecond)
	return b
}

// stop cancels the command's context, as a signal does, and waits for it.
func (b *runningBot) stop(t *testing.T) {
	t.Helper()
	b.cancel()
	select {
	case err := <-b.done:
		require.NoError(t, err)
	case <-time.After(waitTime):
		require.FailNow(t, "command did not stop")
	}
}

func (b *runningBot) send(t *testing.T, event, data string) {
	t.Helper()
	b.seq++
	msg := fmt.Sprintf(`{"op":0,"s":%d,"t":%q,"d":%s}`, b.seq, event, data)
	require.NoError(t, b.conn.WriteMessage(websocket.TextMessage, []byte(msg)))
}

func (b *runningBot) say(t *testing.T, user, text string) {
	t.Helper()
	b.discord.lastID++
	b.send(t, "MESSAGE_CREATE", fmt.Sprintf(
		`{"id":"%d","guild_id":"guild-1","channel_id":"10","content":%q,"author":{"id":%q}}`, b.discord.lastID, text, user))
}

// leaderboard uses the slash command and returns the text of the reply.
func (b *runningBot) leaderboard(t *testing.T) string {
	t.Helper()
	b.send(t, "INTERACTION_CREATE", `{"id":"interaction-1","type":2,"token":"interaction-token","guild_id":"guild-1",`+
		`"data":{"id":"command-1","name":"leaderboard","type":1}}`)

	select {
	case body := <-b.discord.replies:
		var reply struct {
			Data struct {
				Embeds []struct {
					Description string `json:"description"`
				} `json:"embeds"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &reply))
		require.Len(t, reply.Data.Embeds, 1)
		return reply.Data.Embeds[0].Description
	case <-time.After(waitTime):
		require.FailNow(t, "no reply to /leaderboard")
		return ""
	}
}

// waitForLeaderboard polls because the bot handles events concurrently.
func (b *runningBot) waitForLeaderboard(t *testing.T, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(waitTime); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got = b.leaderboard(t); got == want {
			return
		}
	}
	require.Equal(t, want, got)
}

func TestCountsSurviveRestart(t *testing.T) {
	setEnv(t, testToken)
	discord := newFakeDiscord(t)
	args := []string{"--word", "foo", "--data-file", filepath.Join(t.TempDir(), "data", "counts.db"), "--log-level", "debug"}

	b := startBot(t, discord, args...)
	b.say(t, "user-1", "Foo foo food")
	b.say(t, "user-2", "**foo** https://foo.example/foo <:foo:1>")
	b.waitForLeaderboard(t, "🥇 <@user-1>: 2 times\n🥈 <@user-2>: 1 time")
	b.stop(t)
	assert.Contains(t, b.logs.String(), "shutting down")
	assert.NotContains(t, b.logs.String(), testToken)

	b = startBot(t, discord, args...)
	assert.Equal(t, "🥇 <@user-1>: 2 times\n🥈 <@user-2>: 1 time", b.leaderboard(t))
	b.say(t, "user-2", "foo, FOO!")
	b.waitForLeaderboard(t, "🥇 <@user-2>: 3 times\n🥈 <@user-1>: 2 times")
	b.stop(t)
}

func TestLeaderboardSizeFlag(t *testing.T) {
	setEnv(t, testToken)
	path := filepath.Join(t.TempDir(), "counts.db")
	st, err := store.Open(path)
	require.NoError(t, err)
	require.NoError(t, st.Record("guild-1", "foo", "10", 1, map[string]int{"user-1": 5, "user-2": 9}))
	require.NoError(t, st.Close())

	b := startBot(t, newFakeDiscord(t), "--word", "foo", "--data-file", path, "--leaderboard-size", "1")
	assert.Equal(t, "🥇 <@user-2>: 9 times", b.leaderboard(t))
	b.stop(t)
}

func TestCommandErrors(t *testing.T) {
	tests := []struct {
		name string
		// noToken leaves the token unset.
		noToken bool
		// setup may prepare the database path.
		setup func(t *testing.T, dataFile string)
		// commandStatus is Discord's reply to registering commands.
		commandStatus int
		args          []string
		want          string
		// wantReleased checks that the database is not left locked.
		wantReleased bool
	}{
		{name: "unexpected argument", args: []string{"foo"}, want: "unknown command"},
		{name: "token as a flag", args: []string{"--token", "x"}, want: "unknown flag: --token"},
		{name: "missing config file", args: []string{"--config", "missing.yaml"}, want: "load config: "},
		{name: "missing token", noToken: true, want: "load config: "},
		{
			name: "database in use",
			setup: func(t *testing.T, dataFile string) {
				st, err := store.Open(dataFile)
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, st.Close()) })
			},
			want: "open store: ",
		},
		{
			name:          "command registration refused",
			commandStatus: http.StatusForbidden,
			want:          "start bot: register commands: ",
			wantReleased:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token := testToken
			if tt.noToken {
				token = ""
			}
			setEnv(t, token)
			discord := newFakeDiscord(t)
			if tt.commandStatus != 0 {
				discord.commandStatus = tt.commandStatus
			}
			dataFile := filepath.Join(t.TempDir(), "counts.db")
			if tt.setup != nil {
				tt.setup(t, dataFile)
			}

			// The timeout only matters if the command wrongly starts.
			ctx, cancel := context.WithTimeout(context.Background(), waitTime)
			defer cancel()
			var out syncBuffer
			cmd := newRootCmd()
			cmd.SetArgs(append([]string{"--word", "foo", "--data-file", dataFile}, tt.args...))
			cmd.SetOut(&out)
			cmd.SetErr(&out)

			err := cmd.ExecuteContext(ctx)
			require.ErrorContains(t, err, tt.want)
			assert.NotContains(t, err.Error(), testToken)
			assert.NotContains(t, out.String(), testToken)
			assert.NotContains(t, out.String(), "Usage:", "errors must not be buried under the usage text")

			if tt.wantReleased {
				st, err := store.Open(dataFile)
				require.NoError(t, err)
				require.NoError(t, st.Close())
			}
		})
	}
}

func TestMainExitCode(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     string
	}{
		{name: "help", args: []string{"--help"}, wantCode: 0, want: "--leaderboard-size"},
		{name: "error", args: []string{"--config", "missing.yaml"}, wantCode: 1, want: "Error: load config: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, testToken)
			exe, err := os.Executable()
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 2*waitTime)
			defer cancel()

			cmd := exec.CommandContext(ctx, exe, tt.args...)
			cmd.Env = append(os.Environ(), runMainEnv+"=1")
			cmd.Dir = t.TempDir()
			out, _ := cmd.CombinedOutput()

			require.NotNil(t, cmd.ProcessState, "command did not start")
			assert.Equal(t, tt.wantCode, cmd.ProcessState.ExitCode())
			assert.Contains(t, string(out), tt.want)
		})
	}
}

func TestHistoryIsCountedAcrossRestart(t *testing.T) {
	setEnv(t, testToken)
	discord := newFakeDiscord(t)
	discord.history = `[{"id":"1","channel_id":"10","content":"foo foo","author":{"id":"user-1"}}]`
	discord.lastID = 1
	args := []string{"--word", "foo", "--data-file", filepath.Join(t.TempDir(), "counts.db")}

	b := startBot(t, discord, args...)
	b.say(t, "user-1", "foo") // Makes the channel known.
	b.waitForLeaderboard(t, "🥇 <@user-1>: 3 times")
	b.stop(t)

	b = startBot(t, discord, args...)
	b.say(t, "user-1", "foo")
	b.waitForLeaderboard(t, "🥇 <@user-1>: 4 times")
	b.stop(t)
}
