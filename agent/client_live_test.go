// 客户端直写通道的用例（票 54，plan A11）：SendLive 离线报 ErrAgentOffline、
// 在线时与队列帧共用一把严格递增的出站 seq、断线即失败不进出站队列、服务
// 器下发的 image.fetch 帧带全字段经 OnFrame 送达。跑真网络（httptest +
// coder/websocket），对拍线协议。
package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestSendLive_OfflineReturnsSentinel 未连接时 SendLive 返回 ErrAgentOffline。
func TestSendLive_OfflineReturnsSentinel(t *testing.T) {
	c := newTestClient(t, "ws://127.0.0.1:1", "tok")
	err := c.SendLive(context.Background(), agentserver.Frame{
		Type: agentserver.FrameImageChunk, RequestID: "r", Data: "x",
	})
	require.ErrorIs(t, err, ErrAgentOffline)
}

// TestSendLive_SharesStrictSeqWithQueue 在线时交替 Send/SendLive：服务器读到
// 的 seq 严格 1..10 且顺序一致（分块不过队列但共用写锁与 seq——ADR-0013
// 的水位契约）。
func TestSendLive_SharesStrictSeqWithQueue(t *testing.T) {
	var (
		mu      sync.Mutex
		frames  []agentserver.Frame
		started = make(chan struct{})
	)
	srv := fakeServer(t, func(c *serverConn) {
		authThen(t, c, "tok", false, func(c *serverConn) {
			close(started)
			for {
				var f agentserver.Frame
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := wsjson.Read(ctx, c.ws, &f)
				cancel()
				if err != nil {
					return
				}
				switch f.Type {
				case agentserver.FrameAuth, agentserver.FrameAuthOK, agentserver.FramePong:
					continue
				}
				mu.Lock()
				frames = append(frames, f)
				mu.Unlock()
			}
		})
	})
	c := newTestClient(t, clientURL(srv.URL), "tok")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); c.Close() })
	go c.Run(ctx)
	<-started
	require.Eventually(t, func() bool {
		return c.live.Load() != nil
	}, 5*time.Second, 5*time.Millisecond, "客户端应进入在线状态")

	for i := 0; i < 5; i++ {
		require.NoError(t, c.Send(agentserver.Frame{Type: agentserver.FramePing}))
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(frames) >= i*2+1
		}, 5*time.Second, 5*time.Millisecond, "ping 应先于分块到达（严格交替）")
		require.NoError(t, c.SendLive(context.Background(), agentserver.Frame{
			Type: agentserver.FrameImageChunk, RequestID: "r", Index: i, Data: "YWJj",
		}))
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(frames) >= i*2+2
		}, 5*time.Second, 5*time.Millisecond, "分块应紧随其后到达")
	}
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, frames, 10)
	for i, f := range frames {
		assert.EqualValues(t, i+1, f.Seq, "第 %d 帧的 seq 应为 %d（严格递增）", i, i+1)
		if i%2 == 0 {
			assert.Equal(t, agentserver.FramePing, f.Type)
		} else {
			assert.Equal(t, agentserver.FrameImageChunk, f.Type)
			assert.Equal(t, "YWJj", f.Data)
			assert.Equal(t, i/2, f.Index)
		}
	}
}

// TestSendLive_DisconnectFailsWithoutQueueing 连接断开时 SendLive 即失败、
// 不进出站队列（重连后队列里没有积压的分块帧、不补发）。
func TestSendLive_DisconnectFailsWithoutQueueing(t *testing.T) {
	var (
		mu       sync.Mutex
		conns    = 0
		firstDie = make(chan struct{})
		once     sync.Once
	)
	srv := fakeServer(t, func(c *serverConn) {
		mu.Lock()
		conns++
		n := conns
		mu.Unlock()
		authThen(t, c, "tok", false, func(c *serverConn) {
			if n == 1 {
				once.Do(func() { close(firstDie) })
				_ = c.ws.Close(websocket.StatusGoingAway, "bye")
			}
			c.readLoop()
		})
	})
	c := newTestClient(t, clientURL(srv.URL), "tok")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); c.Close() })
	go c.Run(ctx)
	<-firstDie
	// 等客户端进入重连循环（live 指针清空）。
	require.Eventually(t, func() bool {
		return c.live.Load() == nil
	}, 5*time.Second, 5*time.Millisecond, "断线后 live 指针应清空")
	require.ErrorIs(t, c.SendLive(context.Background(), agentserver.Frame{
		Type: agentserver.FrameImageChunk, RequestID: "r",
	}), ErrAgentOffline, "断线窗口内直写失败")
	// 重连后队列里没有积压的分块帧（断线即弃、不补发）。
	require.Eventually(t, func() bool {
		return c.live.Load() != nil
	}, 5*time.Second, 5*time.Millisecond, "重连后应恢复在线")
	c.queue.mu.Lock()
	n := len(c.queue.frames)
	c.queue.mu.Unlock()
	assert.Zero(t, n, "直写失败的分块帧不进出站队列")
}

// TestOnFrame_FetchDeliveredWithAllFields 服务器下发的 image.fetch 带全字段
// 经 OnFrame 送达（agentserver.Frame 单一契约，字段名对拍 plan §3.1）。
func TestOnFrame_FetchDeliveredWithAllFields(t *testing.T) {
	var (
		mu    sync.Mutex
		got   *agentserver.Frame
		fetch = make(chan struct{})
	)
	srv := fakeServer(t, func(c *serverConn) {
		authThen(t, c, "tok", false, func(c *serverConn) {
			raw := `{"type":"image.fetch","seq":1,"request_id":"req-1","session_row_id":"row-1",` +
				`"claude_session_id":"sid-1","alt_claude_session_id":"sid-0","cwd":"C:/x",` +
				`"line_id":"line-1","image_index":2,"variant":"preview","window":3}`
			wctx, wcancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer wcancel()
			_ = c.ws.Write(wctx, websocket.MessageText, []byte(raw))
			c.readLoop()
		})
	})
	c := newTestClient(t, clientURL(srv.URL), "tok")
	c.cfg.OnFrame = func(f agentserver.Frame) {
		if f.Type != agentserver.FrameImageFetch {
			return
		}
		mu.Lock()
		cp := f
		got = &cp
		mu.Unlock()
		close(fetch)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); c.Close() })
	go c.Run(ctx)
	select {
	case <-fetch:
	case <-time.After(5 * time.Second):
		t.Fatal("image.fetch 未送达 OnFrame")
	}
	mu.Lock()
	defer mu.Unlock()
	require.NotNil(t, got)
	assert.Equal(t, agentserver.FrameImageFetch, got.Type)
	assert.Equal(t, "req-1", got.RequestID)
	assert.Equal(t, "row-1", got.SessionRowID)
	assert.Equal(t, "sid-1", got.ClaudeSessionID)
	assert.Equal(t, "sid-0", got.AltClaudeSessionID)
	assert.Equal(t, "C:/x", got.Cwd)
	assert.Equal(t, "line-1", got.LineID)
	assert.Equal(t, 2, got.ImageIndex)
	assert.Equal(t, "preview", got.Variant)
	assert.Equal(t, 3, got.Window)
}
