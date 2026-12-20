// WS 客户端（票 02、ADR-0013）：首帧认证、断线指数退避重连（1s→30s 封顶）、
// 出站客户端 seq、入站服务器 seq 幂等、ping/pong 保活。契约对齐
// services/agentserver/frames.go（同 module 引用，单一事实源）。
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"git.podcode.net/podcode/hermes/pkg/clock"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 重连退避的默认值（ADR-0013：1s 起、30s 封顶）；测试注入更小的值。
const (
	DefaultBackoffBase  = time.Second
	DefaultBackoffCap   = 30 * time.Second
	DefaultPingInterval = 30 * time.Second
)

// errAuthRejected 是首帧认证被拒：Token 不合法不会自愈，Run 直接退出
// 而不是无限重试。
var errAuthRejected = errors.New("agent token rejected by server")

// ClientConfig 是 WS 客户端的构造参数。OnFrame 在读循环里串行调用
// （session 管理器按此假设实现）；OnConnected 在每次认证通过后触发一次。
type ClientConfig struct {
	ServerURL string // http(s)/ws(s) 的服务器地址（路径自动补 /api/v1/agent/ws）
	Token     string // hermes_ 明文（首帧认证）
	Clock     clock.Clock
	Log       *slog.Logger
	// ServerFingerprint 是服务器证书的 SHA-256 指纹（票 23，可选）：非空时
	// 拨号只信任叶子证书指纹完全匹配的服务器（钉扎，替代 CA 链验证）——
	// 冒充服务器/被替换证书的中间人在升级前即被拒。
	ServerFingerprint string
	// BackoffBase/BackoffCap 是重连退避的起点与封顶（0 用默认）。
	BackoffBase time.Duration
	BackoffCap  time.Duration
	// PingInterval 是代理侧应用层保活的周期（0 用默认，负数禁用）：
	// 服务器对 ping 静默受理，流量本身用于探测死连接。
	PingInterval time.Duration
	// OnFrame 收到入站业务帧（已过服务器 seq 幂等）。票 54 的 image.fetch/
	// ack/cancel 同样从这里进来（帧字段在 agentserver.Frame 上，单一契约）。
	OnFrame func(agentserver.Frame)
	// OnConnected 认证通过（重连后同样触发，用于白名单与会话状态重报）。
	OnConnected func()
}

// ErrAgentOffline 是“当前没有在线连接”的哨兵错误（票 54）：SendLive 的取
// 图分块不进出站队列，离线即失败、不补发。
var ErrAgentOffline = errors.New("agent offline")

// Client 是代理通道客户端。
type Client struct {
	cfg ClientConfig
	log *slog.Logger
	// queue 是出站帧队列：连接断开期间积压，重连后按新连接的 seq 放行
	//（服务器水位按连接重置，见 connection.go 的 serverSeq 注释）。
	// 队列是客户端级生命周期：连接更替不清空，只在 Close 后拒绝入队。
	queue outboundQueue
	// live 是当前连接的直写器（票 54）：nil = 离线。image.chunk 经它直写
	// 当前连接（与写循环共用一把锁盖 seq），不进出站队列——断线即失败，
	// 不补发（plan §3.2 的取消/重连语义）。
	live atomic.Pointer[liveWriter]
}

// liveWriter 是一条在线连接的出站直写器：队列帧与 image.chunk 共用同一把
// 锁盖 seq——服务器按严格水位收帧（ADR-0013），seq 乱序会让服务端永久错
// 位丢帧（plan §风险）。锁内“盖 seq＋写”是硬要求。
type liveWriter struct {
	conn *websocket.Conn
	mu   sync.Mutex
	seq  int64
}

// queuedWriteTimeout/ liveWriteTimeout 是两路写帧的写超时（审查发现，票 54）：
// 队列帧维持 10 秒；取图分块是 512KiB 的 base64（代理侧切片步长 384KiB，
// 见 imagefetch.go），慢上行下 10 秒写超时会让 coder/websocket 的
// timeoutLoop 拆掉整条代理连接（所有会话跟着重报）——live 帧给 30 秒（仍
// 在取图 90 秒总预算之内）。
const (
	queuedWriteTimeout = 10 * time.Second
	liveWriteTimeout   = 30 * time.Second
)

// write 在锁内盖客户端 seq 后直写一帧（写循环与 SendLive 共用的唯一入口
// ——队列帧与取图分块严格同序，ADR-0013 的水位契约）；timeout 是本次写
// 的超时预算。
func (lw *liveWriter) write(ctx context.Context, frame agentserver.Frame, timeout time.Duration) error {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.seq++
	frame.Seq = lw.seq
	wctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := wsjson.Write(wctx, lw.conn, frame); err != nil {
		return fmt.Errorf("failed to write agent frame: %w", err)
	}
	return nil
}

// SendLive 直写一帧（票 54）：不进出站队列、断线即失败、不补发。离线返回
// ErrAgentOffline。取图分块经它与写循环共用同一把锁盖 seq。
func (c *Client) SendLive(ctx context.Context, frame agentserver.Frame) error {
	lw := c.live.Load()
	if lw == nil {
		return ErrAgentOffline
	}
	return lw.write(ctx, frame, liveWriteTimeout)
}

// outboundQueue 是无界出站队列（本地代理，量级为对话消息；无界胜过丢弃）。
type outboundQueue struct {
	mu     sync.Mutex
	frames []agentserver.Frame
	notify chan struct{}
	// closed 是客户端级关闭标记：Close 之后不再收帧。
	closed bool
}

func (q *outboundQueue) push(frame agentserver.Frame) bool {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.frames = append(q.frames, frame)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
	return true
}

// take 在锁外取走全部待发帧；closed 报告客户端是否已关闭。
func (q *outboundQueue) take() ([]agentserver.Frame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.frames
	q.frames = nil
	return out, q.closed
}

func (q *outboundQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
}

// NewClient 构造客户端。
func NewClient(cfg ClientConfig) *Client {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.NewSystem()
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = DefaultBackoffBase
	}
	if cfg.BackoffCap <= 0 {
		cfg.BackoffCap = DefaultBackoffCap
	}
	if cfg.PingInterval == 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	return &Client{
		cfg:   cfg,
		log:   cfg.Log,
		queue: outboundQueue{notify: make(chan struct{}, 1)},
	}
}

// Send 把一帧排进出站队列（seq 由写循环在写入时盖，重连后从 1 重新编号）。
func (c *Client) Send(frame agentserver.Frame) error {
	if !c.queue.push(frame) {
		return errors.New("agent client is closed")
	}
	return nil
}

// Run 阻塞跑连接循环：断线退避重连，ctx 取消或 Token 被拒时退出。
func (c *Client) Run(ctx context.Context) {
	backoff := c.cfg.BackoffBase
	for {
		if ctx.Err() != nil {
			c.queue.close()
			return
		}
		authed, err := c.connectOnce(ctx)
		if ctx.Err() != nil {
			c.queue.close()
			return
		}
		if errors.Is(err, errAuthRejected) {
			c.queue.close()
			c.log.Error("agent token rejected, giving up（凭证无效不会自愈，请检查 --token）")
			return
		}
		if err != nil {
			c.log.Warn("agent connection lost, will retry", "err", err)
		}
		if authed {
			backoff = c.cfg.BackoffBase // 认证成功过：抖动重连不必越等越久
		}
		// 指数退避：1s→2s→4s…封顶 30s（ADR-0013）。
		c.log.Info("agent reconnecting", "backoff", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-c.cfg.Clock.After(backoff):
		}
		backoff *= 2
		if backoff > c.cfg.BackoffCap {
			backoff = c.cfg.BackoffCap
		}
	}
}

// Close 关闭客户端（进程退出路径调用；连接本身随 ctx 取消断开）。
// 之后入队被拒，已积压的帧留在队列里随进程消亡。
func (c *Client) Close() {
	c.queue.close()
}

// connectOnce 跑一次完整连接：拨号 → 首帧认证 → 读写循环。authed 报告
// 本次连接是否认证通过（Run 据此重置退避）；连接断开或 ctx 取消返回
// （errAuthRejected 例外，Run 据此放弃重试）。
func (c *Client) connectOnce(ctx context.Context) (authed bool, err error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.CloseNow() }()

	// 首帧认证（ADR-0013）：认证前不排任何业务帧。
	authCtx, cancelAuth := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAuth()
	if err := wsjson.Write(authCtx, conn, agentserver.Frame{
		Type:  agentserver.FrameAuth,
		Token: c.cfg.Token,
		Proto: agentserver.ProtoVersion,
	}); err != nil {
		return false, fmt.Errorf("failed to write auth frame: %w", err)
	}
	var hello agentserver.Frame
	if err := wsjson.Read(authCtx, conn, &hello); err != nil {
		return false, fmt.Errorf("failed to read auth reply: %w", err)
	}
	switch hello.Type {
	case agentserver.FrameAuthOK:
		authed = true
	case agentserver.FrameAuthError:
		return false, errAuthRejected
	default:
		return false, fmt.Errorf("unexpected first frame %q", hello.Type)
	}
	c.log.Info("agent connected", "agent_id", hello.AgentID)

	// 票 54：认证通过后创建本连接的直写器；函数返回（断线/退出）前清掉——
	// SendLive 的取图分块只写当前连接，绝不写给下一条连接。
	lw := &liveWriter{conn: conn}
	c.live.Store(lw)
	defer c.live.CompareAndSwap(lw, nil)

	// 每连接重置序号：服务器水位按连接重置（watermark 从 0 起），两侧
	// 一致地重新编号才能对上。序号迁进 liveWriter（队列帧与直写帧共用）。
	lastServerSeq := int64(0)

	// 认证通过后的第一件事：白名单与会话状态重报（OnConnected）。
	if c.cfg.OnConnected != nil {
		c.cfg.OnConnected()
	}

	// 写循环：排空积压 + 消费新帧，写入时盖客户端 seq。连接结束（读循环
	// 关 connDone）或 ctx 取消时退出；队列本身跨连接存活。
	connDone := make(chan struct{})
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for {
			frames, _ := c.queue.take()
			for _, frame := range frames {
				if err := lw.write(ctx, frame, queuedWriteTimeout); err != nil {
					c.log.Warn("failed to write agent frame", "type", frame.Type, "err", err)
					return
				}
			}
			// 队列空：等新帧、连接结束或 ctx 取消。
			select {
			case <-c.queue.notify:
			case <-connDone:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	// 应用层保活：定时 ping（服务器静默受理）。
	var pingStop chan struct{}
	if c.cfg.PingInterval > 0 {
		pingStop = make(chan struct{})
		go func() {
			for {
				wait := c.cfg.Clock.After(c.cfg.PingInterval)
				select {
				case <-wait:
				case <-pingStop:
					return
				case <-ctx.Done():
					return
				}
				c.queue.push(agentserver.Frame{Type: agentserver.FramePing})
			}
		}()
	}

	// 读循环：入站帧按服务器 seq 幂等后交给 OnFrame；ping 答 pong。
	// 退出只可能是读错误（对端断开、ctx 取消）。
	var readErr error
	for {
		var frame agentserver.Frame
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			readErr = err
			break
		}
		switch {
		case frame.Type == agentserver.FramePing:
			c.queue.push(agentserver.Frame{Type: agentserver.FramePong})
			continue
		case frame.Type == agentserver.FramePong:
			continue
		case frame.Seq > 0 && frame.Seq <= lastServerSeq:
			// WHY 幂等丢弃：重连重放的残留指令按 seq 去重（ADR-0013）。
			c.log.Warn("drop duplicate server frame", "type", frame.Type, "seq", frame.Seq)
			continue
		}
		if frame.Seq > 0 {
			lastServerSeq = frame.Seq
		}
		if c.cfg.OnFrame != nil {
			c.cfg.OnFrame(frame)
		}
	}
	// 收尾次序：先停 ping、再关 connDone（唤醒写循环）、等写循环退出——
	// 连接关闭交给 defer（不能有协程并发写已死的连接）。
	if pingStop != nil {
		close(pingStop)
	}
	close(connDone)
	<-writeDone
	// 读循环唯一的退出路径是读错误（见上），readErr 此时恒非空——原分支
	// 的“没有读错误”判断是永假条件（静态分析判为 tautological）。
	return authed, fmt.Errorf("read loop ended: %w", readErr)
}

// dial 拨号到代理通道端点：先过通道门禁（明文 ws 仅限 loopback，票 23），
// 服务器地址归一成 ws(s)://…/api/v1/agent/ws；配置了证书指纹时改用钉扎
// 客户端（升级前校验叶子证书 SHA-256，票 23）。
func (c *Client) dial(ctx context.Context) (*websocket.Conn, error) {
	u, err := agentWSURL(c.cfg.ServerURL)
	if err != nil {
		return nil, err
	}
	// WHY 每次重连都重验：配置可能在重启间变化，校验是纯本地判定，成本
	// 可忽略；拒绝发生在任何字节发出之前（升级前）。
	if err := validateServerTransport(u); err != nil {
		return nil, err
	}
	conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		HTTPClient: c.httpTransport(),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to dial %s: %w", u, err)
	}
	// 票 43：读服务端帧的上限 1 MiB——库默认 32 KiB，而 session.start 的
	// 9000 字上限在多字节字符下已经逼近 32 KiB，正常指令会被打成 1009。
	conn.SetReadLimit(agentReadLimit)
	return conn, nil
}

// agentReadLimit 是代理读服务端帧的上限（票 43）。
const agentReadLimit = 1 << 20

// httpTransport 构造拨号用 HTTP 客户端（票 23）：默认不走系统代理；配置了
// 证书指纹时启用钉扎——VerifyConnection 用叶子证书 SHA-256 比对配置指纹
// （归一冒号/空白/大小写后），替代 CA 链验证。指纹钉扎比 CA 链更严：证书
// 被任何 CA 签发但指纹不符的中间人一律拒绝。
func (c *Client) httpTransport() *http.Client {
	return pinnedHTTPTransport(c.cfg.ServerFingerprint)
}

// pinnedHTTPTransport 是 HTTP 客户端的包级构造（票 23 的指纹钉扎；票 66
// 抽成包级供转发 hook 复用，行为不变）：默认不走系统代理；指纹非空时校验
// 叶子证书 SHA-256（归一冒号/空白/大小写后），替代 CA 链验证。
func pinnedHTTPTransport(fingerprint string) *http.Client {
	if strings.TrimSpace(fingerprint) == "" {
		return &http.Client{Transport: &http.Transport{}}
	}
	want := normalizeFingerprint(fingerprint)
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			// WHY InsecureSkipVerify：指纹钉扎本身就是验证——叶子证书的
			// SHA-256 必须与部署者在本机配置里的指纹逐字节一致，任何 CA
			// 签发的其他证书都过不了。#nosec G402
			InsecureSkipVerify: true, // #nosec G402 -- 指纹钉扎替代 CA 链验证
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("server presented no certificate")
				}
				got := sha256Hex(cs.PeerCertificates[0].Raw)
				if got != want {
					return fmt.Errorf("服务器证书指纹不匹配：期望 %s，实际 %s", shortFP(want), shortFP(got))
				}
				return nil
			},
		},
	}}
}

// shortFP 取指纹前 12 位（日志/错误里的短形态）。测试辅助收口在
// security.go，生产路径只用于可读性。
func shortFP(fp string) string {
	if len(fp) > 12 {
		return fp[:12] + "…"
	}
	return fp
}

// agentWSURL 把 http(s)/ws(s) 的服务器地址归一成代理通道的 WS 地址。
func agentWSURL(server string) (string, error) {
	raw := strings.TrimSpace(server)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid server url %q: %w", server, err)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported scheme %q in %q", u.Scheme, server)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/v1/agent/ws"
	return u.String(), nil
}
