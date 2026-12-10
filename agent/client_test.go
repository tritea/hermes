// WS 客户端的用例（票 02，BDD）：首帧认证、出站客户端 seq、服务器 seq
// 幂等去重、ping/pong、断线退避重连（重连后 seq 重新编号、积压帧放行）、
// 认证被拒不重试。跑真网络（httptest + coder/websocket），对端是测试内
// 起的假服务器——对拍线协议，不依赖服务器实现。
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// serverConn 是假服务器一侧的一条连接：读帧进 received，写帧给客户端。
type serverConn struct {
	ws       *websocket.Conn
	mu       sync.Mutex
	received []agentserver.Frame
}

// readLoop 读到连接断开为止。
func (c *serverConn) readLoop() {
	for {
		var f agentserver.Frame
		if err := wsjson.Read(context.Background(), c.ws, &f); err != nil {
			return
		}
		c.mu.Lock()
		c.received = append(c.received, f)
		c.mu.Unlock()
	}
}

func (c *serverConn) write(f agentserver.Frame) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return wsjson.Write(ctx, c.ws, f)
}

func (c *serverConn) awaitReceived(t *testing.T, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.received) >= want
	}, 5*time.Second, 10*time.Millisecond, "服务器应在超时前收到至少 %d 帧", want)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]agentserver.Frame, len(c.received))
	copy(out, c.received)
	return out
}

// fakeServer 起一个假代理通道端点：每条连接交给 onConn（升级已完成）。
func fakeServer(t *testing.T, onConn func(c *serverConn)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		conn := &serverConn{ws: ws}
		onConn(conn)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// authThen 处理首帧认证：token 匹配回 auth_ok 并调 then；否则回 auth_error
// 后断开。returnAfterAuth 控制“认证完立即断开”（重连用例的第一次连接）。
func authThen(t *testing.T, conn *serverConn, token string, returnAfterAuth bool, then func(c *serverConn)) {
	t.Helper()
	var f agentserver.Frame
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wsjson.Read(ctx, conn.ws, &f); err != nil {
		return
	}
	if f.Type != agentserver.FrameAuth || f.Token != token {
		_ = conn.write(agentserver.Frame{Type: agentserver.FrameAuthError})
		_ = conn.ws.Close(websocket.StatusPolicyViolation, "auth")
		return
	}
	_ = conn.write(agentserver.Frame{Type: agentserver.FrameAuthOK, AgentID: "pub123456789"})
	if returnAfterAuth {
		_ = conn.ws.CloseNow()
		return
	}
	if then != nil {
		then(conn)
	}
	conn.readLoop()
}

// newTestClient 构造一个快退避的客户端（重连等待 5ms 起、20ms 封顶）。
func newTestClient(t *testing.T, serverURL string, token string) *Client {
	t.Helper()
	return NewClient(ClientConfig{
		ServerURL:    serverURL,
		Token:        token,
		Log:          testLogger(t),
		BackoffBase:  5 * time.Millisecond,
		BackoffCap:   20 * time.Millisecond,
		PingInterval: -1, // 用例按需单独开
	})
}

// clientURL 把 httptest 的 http 地址换成 ws 地址（复用生产归一逻辑）。
func clientURL(httpURL string) string {
	u, err := agentWSURL(httpURL)
	if err != nil {
		panic(err)
	}
	return u
}

// 认证与出站 seq：auth_ok 后客户端帧按连接内 1,2,3 连续编号到齐。
func TestClient_AuthAndOutboundSeq(t *testing.T) {
	connCh := make(chan *serverConn, 1) // 连接经 channel 交接（-race 干净）
	srv := fakeServer(t, func(c *serverConn) {
		connCh <- c
		authThen(t, c, "tok-ok", false, nil)
	})
	client := newTestClient(t, srv.URL, "tok-ok")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)

	// 连接建立（auth_ok 之后）再发帧，避免排队路径干扰 seq 断言。
	var conn *serverConn
	select {
	case conn = <-connCh:
	case <-time.After(5 * time.Second):
		t.Fatal("连接没有建立")
	}
	<-time.After(100 * time.Millisecond) // auth_ok 已写出、读循环已就位
	require.NoError(t, client.Send(agentserver.Frame{Type: agentserver.FrameMessagesAppend, ClaudeSessionID: "row-1"}))
	require.NoError(t, client.Send(agentserver.Frame{Type: agentserver.FrameSessionState, State: "idle"}))

	frames := conn.awaitReceived(t, 2)
	require.Len(t, frames, 2)
	assert.Equal(t, int64(1), frames[0].Seq, "本连接第一帧 seq=1")
	assert.Equal(t, int64(2), frames[1].Seq)
	assert.Equal(t, agentserver.FrameMessagesAppend, frames[0].Type)
}

// 服务器 seq 幂等：重复 seq 的入站指令只透传一次给 OnFrame。
func TestClient_ServerSeqDedup(t *testing.T) {
	var mu sync.Mutex
	var seen []agentserver.Frame
	srv := fakeServer(t, func(c *serverConn) {
		authThen(t, c, "tok-ok", false, func(c *serverConn) {
			_ = c.write(agentserver.Frame{Type: agentserver.FrameSessionStart, Seq: 1, SessionRowID: "row-1"})
			_ = c.write(agentserver.Frame{Type: agentserver.FrameSessionStart, Seq: 1, SessionRowID: "row-1"}) // 重放
			_ = c.write(agentserver.Frame{Type: agentserver.FrameMessageSend, Seq: 2, SessionRowID: "row-1", Text: "hi"})
		})
	})
	client := newTestClient(t, srv.URL, "tok-ok")
	client.cfg.OnFrame = func(f agentserver.Frame) {
		mu.Lock()
		seen = append(seen, f)
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) >= 2
	}, 5*time.Second, 10*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 2, "重复 seq 应被丢弃")
	assert.Equal(t, agentserver.FrameSessionStart, seen[0].Type)
	assert.Equal(t, agentserver.FrameMessageSend, seen[1].Type)
}

// 保活：服务器下发 ping，客户端答 pong。
func TestClient_ServerPingAnswersPong(t *testing.T) {
	connCh := make(chan *serverConn, 1)
	srv := fakeServer(t, func(c *serverConn) {
		connCh <- c
		authThen(t, c, "tok-ok", false, func(c *serverConn) {
			_ = c.write(agentserver.Frame{Type: agentserver.FramePing})
		})
	})
	client := newTestClient(t, srv.URL, "tok-ok")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)

	var conn *serverConn
	select {
	case conn = <-connCh:
	case <-time.After(5 * time.Second):
		t.Fatal("连接没有建立")
	}
	frames := conn.awaitReceived(t, 1)
	found := false
	for _, f := range frames {
		if f.Type == agentserver.FramePong {
			found = true
		}
	}
	assert.True(t, found, "应回 pong 帧")
}

// 断线重连：认证后立即断开的第一次连接让客户端退避重连；重连成功后
// OnConnected 再触发，积压帧按新连接的 seq（从 1 起）放行。
func TestClient_ReconnectReplaysQueuedFrames(t *testing.T) {
	var mu sync.Mutex
	authCount := 0
	var second *serverConn
	// secondReady 在测试开始就建好：select 对 nil channel 会永远阻塞，
	// 不能等连接来了再建。
	secondReady := make(chan struct{})
	srv := fakeServer(t, func(c *serverConn) {
		mu.Lock()
		authCount++
		n := authCount
		if n == 2 {
			second = c
		}
		mu.Unlock()
		authThen(t, c, "tok-ok", n == 1, func(c *serverConn) {
			if n == 2 {
				close(secondReady)
				c.readLoop()
			}
		})
	})
	client := newTestClient(t, srv.URL, "tok-ok")
	var connected int
	client.cfg.OnConnected = func() {
		mu.Lock()
		connected++
		n := connected
		mu.Unlock()
		if n == 2 {
			// 第二次认证通过才发：第一次连接的写循环还没起，帧必然积压。
			_ = client.Send(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Folders: []string{`C:/w`}})
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)

	select {
	case <-secondReady:
	case <-time.After(5 * time.Second):
		t.Fatal("第二次连接没有建立")
	}
	frames := second.awaitReceived(t, 1)
	require.NotEmpty(t, frames)
	assert.Equal(t, agentserver.FrameWhitelistAnnounce, frames[0].Type)
	assert.Equal(t, int64(1), frames[0].Seq, "重连后 seq 从 1 重新编号（服务器水位按连接重置）")
}

// 认证被拒：Run 退出（凭证无效不会自愈，不做无限重试）。
func TestClient_AuthRejectedExits(t *testing.T) {
	srv := fakeServer(t, func(c *serverConn) {
		// 服务器只认 other-token；客户端拿的是 tok-bad → 认证被拒。
		authThen(t, c, "other-token", false, nil)
	})
	client := newTestClient(t, srv.URL, "tok-bad")
	done := make(chan struct{})
	go func() {
		client.Run(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("认证被拒后 Run 应退出")
	}
}

// 应用层保活：周期 ping（服务器静默受理）。
func TestClient_PeriodicPing(t *testing.T) {
	connCh := make(chan *serverConn, 1)
	srv := fakeServer(t, func(c *serverConn) {
		connCh <- c
		authThen(t, c, "tok-ok", false, nil)
	})
	client := newTestClient(t, srv.URL, "tok-ok")
	client.cfg.PingInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)

	var conn *serverConn
	select {
	case conn = <-connCh:
	case <-time.After(5 * time.Second):
		t.Fatal("连接没有建立")
	}
	frames := conn.awaitReceived(t, 2)
	pings := 0
	for _, f := range frames {
		if f.Type == agentserver.FramePing {
			pings++
		}
	}
	assert.GreaterOrEqual(t, pings, 1, "应周期性发出 ping")
}

// 服务器地址归一：http(s) 换 ws(s)，路径补 /api/v1/agent/ws。
func TestAgentWSURL(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"https://hermes.example.com", "wss://hermes.example.com/api/v1/agent/ws"},
		{"http://localhost:8080", "ws://localhost:8080/api/v1/agent/ws"},
		{"https://hermes.example.com/hermes", "wss://hermes.example.com/hermes/api/v1/agent/ws"},
		{"wss://hermes.example.com", "wss://hermes.example.com/api/v1/agent/ws"},
	} {
		got, err := agentWSURL(tc.in)
		require.NoError(t, err, "in=%s", tc.in)
		assert.Equal(t, tc.want, got)
	}
	_, err := agentWSURL("ftp://x")
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "unsupported scheme"))
}
