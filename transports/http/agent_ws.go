// 代理通道的 WS 端点（票 01、ADR-0013）：GET /api/v1/agent/ws。认证不在
// URL 也不在请求头——首帧认证（auth 帧），端点本身只做升级与同 IP 未认证
// 上限的拒绝；连接生命周期交给 services/agentserver。
package http

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// registerAgentRoutes 挂代理通道端点。WS 端点挂在 /api/v1 组下但**不带**
// requireAuth：hermes_ 凭证在首帧里出现，中间件层不做鉴权（ADR-0013）。
// 票 05b 的四个 REST 端点走登录态（requireAuth）：浏览器里操作当前用户的
// 代理接入，与 WS 的首帧 Token 是两个不同的鉴权域。
func registerAgentRoutes(api gin.IRouter, deps Deps) {
	h := &agentHandlers{agents: deps.Agents, auth: deps.Auth, log: deps.Log}
	api.GET("/agent/ws", h.ws)

	limit := agentRateLimit(agentRateLimitOf(deps))
	g := api.Group("", requireAuth(deps), requireStepUpGate(deps))
	g.GET("/agent/proxies", h.listProxies)
	// 票 24：设备配对与只读设备清单（登录态；归属校验与其他代理端点一致）。
	g.POST("/agent/proxies/:id/pair", h.pairProxy)
	g.GET("/agent/proxies/:id/devices", h.listProxyDevices)
	g.GET("/agent/resumable", h.listResumable)
	g.GET("/agent/dirs", h.listDirs)
	g.GET("/agent/folders", h.listFolders)
	g.POST("/agent/sessions/stop-all", h.stopAllSessions) // 安全操作：不限流

	// 票 23 C0：建会话/续开是"发起动作"，挂每用户限流；GET 是读，不占预算。
	// 票 65：看进展（只读跟随）让代理读记录文件并上传，与建会话/续开共享
	// 每用户桶。
	c := g.Group("", limit)
	c.POST("/agent/sessions", h.createSession)
	c.POST("/agent/sessions/resume", h.resumeSession)
	c.POST("/agent/sessions/follow", h.followSession)
	// 票 67：插话是"发起动作"，与建会话/续开/看进展/发消息共享每用户桶。
	c.POST("/agent/sessions/interject", h.interjectSession)
	// 票 73：统一发话同样按“发起动作”计，与上面共享每用户桶。
	c.POST("/agent/conversations/:id/say", h.sayConversation)
}

// stopAllSessions 处理 POST /agent/sessions/stop-all（票 23 C0“停止全部”）：
// 属主名下全部活跃远程会话逐一下发 session.stop（代理在线的才计数），
// 200 {stopped: N}。安全操作：不受限流约束（不在限流组里）。
//
// @Summary     停止全部远程会话
// @Description 一次性停止当前用户名下全部活跃（running/waiting/idle）远程会话（票 23）：逐一下发 session.stop（代理在线的才计数；离线代理的行已由下线回调标 ended）。回应 {stopped: N}。安全操作：不受限流约束，随时可达。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} http.AgentStopAllDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     500 {object} httpx.Envelope "internal"
// @Router      /api/v1/agent/sessions/stop-all [post]
func (h *agentHandlers) stopAllSessions(c *gin.Context) {
	stopped, err := h.agents.StopAllSessions(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"stopped": stopped})
}

type agentHandlers struct {
	agents *agentserver.Service
	auth   *servicesauth.Service
	log    *slog.Logger
}

// ws 升级一条代理连接：先取未认证名额（超限拒绝升级，429），再交给
// services/agentserver 跑首帧认证与帧循环。名额在认证落定后由
// HandleConnection 释放（升级失败在这里自己释放）。
func (h *agentHandlers) ws(c *gin.Context) {
	release := h.agents.BeginUnauth(c.ClientIP())
	if release == nil {
		httpx.Error(c, http.StatusTooManyRequests, model.CodeRateLimited,
			"同一地址未认证的连接过多，请稍后再试")
		return
	}

	ws, err := websocket.Accept(unwrapWriter(c.Writer), c.Request, nil)
	if err != nil {
		// Accept 已把 HTTP 错误写回客户端（握手不合法等）。
		release()
		return
	}
	// 票 43：认证前维持 32 KiB（首帧只有 Token 与协议版本）；认证通过后
	// 由 HandleConnection 经 SetReadLimit 上调到 4 MiB。
	ws.SetReadLimit(agentserver.AgentReadLimitPreAuth)
	conn := &wsAgentConn{ws: ws}
	// WHY 用请求的 context 作父：服务器关闭或对端断开时请求 context 取消，
	// 阻塞中的读循环随之退出，测试与服务停止都不会悬挂连接；handler 自身
	// 退出时同样 cancel。coder/websocket 提示的“r.Context() 陷阱”只影响
	// handler 返回后还继续用连接的写法——本端点全程阻塞在这次调用里。
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	defer conn.CloseNow()
	h.agents.HandleConnection(ctx, conn, release)
}

// unwrapWriter 绕开 gin 与 coder/websocket 的一个已知不兼容：gin 的
// responseWriter 在 WriteHeader 之后拒绝 Hijack（“gin: response already
// written”），而 coder/websocket v1.8.12 的 Accept 正是先 WriteHeader(101)
// 再 Hijack。沿 Unwrap 链取 net/http 的原始 writer 交给 Accept，行为与裸
// http.Handler 一致。代价是 gin 在 handler 返回后仍会对已劫持连接调用
// WriteHeaderNow，net/http 打一条“WriteHeader on hijacked connection”的
// 无害日志（每条连接一次）；吞掉它需要手工补写 101 握手响应，不值得。
// TODO(02): 若日志噪声需要消除，再考虑手工握手或升级 gin。

// unwrapper 是 gin v1.11+ 提供的解包接口（responseWriter.Unwrap）。
type unwrapper interface {
	Unwrap() http.ResponseWriter
}

// unwrapWriter 沿 Unwrap 链取最底层的 http.ResponseWriter。
func unwrapWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		u, ok := w.(unwrapper)
		if !ok {
			return w
		}
		w = u.Unwrap()
	}
}

// wsAgentConn 把 coder/websocket 的连接适配成 agentserver.AgentConn：
// JSON 帧经 wsjson 读写，关闭码按 int 传递。
type wsAgentConn struct {
	ws *websocket.Conn
}

// ReadFrame 读一帧 JSON。
func (c *wsAgentConn) ReadFrame(ctx context.Context) (agentserver.Frame, error) {
	var frame agentserver.Frame
	if err := wsjson.Read(ctx, c.ws, &frame); err != nil {
		return agentserver.Frame{}, err
	}
	return frame, nil
}

// WriteFrame 写一帧 JSON。
func (c *wsAgentConn) WriteFrame(ctx context.Context, frame agentserver.Frame) error {
	return wsjson.Write(ctx, c.ws, frame)
}

// Close 按 WS 关闭码优雅关闭。
func (c *wsAgentConn) Close(code int, reason string) error {
	return c.ws.Close(websocket.StatusCode(code), reason)
}

// CloseNow 立即断开（不等待对端回执）。
func (c *wsAgentConn) CloseNow() { _ = c.ws.CloseNow() }

// SetReadLimit 调整本连接的读上限（票 43 的可选能力，认证后由
// agentserver.HandleConnection 上调）。
func (c *wsAgentConn) SetReadLimit(n int64) { c.ws.SetReadLimit(n) }
