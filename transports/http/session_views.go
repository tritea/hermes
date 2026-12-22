// 会话视图接口（api.md 第 8 节）：列表、详情（含排队指令数）与事件
// 时间线（只含元数据，不含载荷内容）。全部要求登录且属主隔离：
// 会话行的 user_id 条件保证只能看到自己的会话。
package http

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/services"
	servicesagentserver "git.podcode.net/podcode/hermes/services/agentserver"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// registerClaudeSessionRoutes 挂会话视图接口。
func registerClaudeSessionRoutes(api gin.IRouter, deps Deps) {
	h := &sessionViewHandlers{sessions: deps.Sessions, agents: deps.Agents, auth: deps.Auth, log: deps.Log}
	limit := agentRateLimit(agentRateLimitOf(deps))
	g := api.Group("", requestMeta(), requireAuth(deps), requireStepUpGate(deps))
	g.GET("/sessions", h.list)
	g.GET("/sessions/:id", h.detail)
	g.GET("/sessions/:id/events", h.events)
	g.GET("/sessions/:id/messages", h.messages)
	// 票 68：对话列表（读接口，不进“发起动作”限流桶）。
	g.GET("/agent/conversations", h.listConversations)
	// 票 54：实时图片端点（requireAuth＋requireStepUpGate 组内，处理器内再
	// requireStepUp，与 detail/messages 同款）。
	g.GET("/sessions/:id/messages/:message_id/image", h.image)
	// 票 23 C0：发消息是"发起动作"，挂每用户限流；打断是安全操作，不限流。
	g.POST("/sessions/:id/messages", limit, h.sendMessage)
	g.POST("/sessions/:id/interrupt", h.interruptSession)
	// 票 60：结束远程会话（进程退出）与打断同一待遇——止损动作，随时能
	// 停手，不限流、免签、免邮箱安全验证（见 stepup.go 的门放行）。
	g.POST("/sessions/:id/stop", h.stopSession)
	// 票 58：切换模型/推理强度（发起动作，与发消息同组限流；处理器内
	// requireStepUp 与签名透传）。
	g.POST("/sessions/:id/model", limit, h.switchModel)
}

type sessionViewHandlers struct {
	sessions *servicessessions.Service
	agents   *servicesagentserver.Service
	auth     *servicesauth.Service
	log      *slog.Logger
}

// list 处理 GET /sessions?state=&page&limit（api.md 第 8 节）。
//
// @Summary     会话列表
// @Description 分页返回当前用户的会话（api.md 第 8 节）：状态、来源 Token、项目目录与最近活动，最近活动的在前。state 与 pending_requests（票 06）是读视图层的值：有 pending 请求就是 waiting；ended_at 非空就是 ended；存的是 waiting 但已无 pending 就是 running；其余照存值。校正只影响回应，不改库、不发 session.updated。
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       state query    string false "running、waiting、idle 或 ended"
// @Param       page  query    int    false "页码，默认 1"
// @Param       limit query    int    false "每页条数，默认 20，最大 100"
// @Success     200   {object} http.SessionsPageDoc
// @Failure     400   {object} httpx.Envelope "validation_failed：state 不合法"
// @Failure     401   {object} httpx.Envelope "unauthorized：请先登录"
// @Router      /api/v1/sessions [get]
func (h *sessionViewHandlers) list(c *gin.Context) {
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	views, total, err := h.sessions.List(c.Request.Context(), userIDOf(c), servicessessions.ListInput{
		State: c.Query("state"),
		Page:  page,
		Limit: limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(views))
	for i := range views {
		items = append(items, sessionView(&views[i]))
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": items}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// detail 处理 GET /sessions/{id}（api.md 第 8 节）：会话摘要加排队指令数。
//
// @Summary     会话详情
// @Description 返回当前用户的一条会话：摘要与排队中的指令数（api.md 第 8 节）。state 与 pending_requests 的读视图校正与列表一致（票 06）。未知或不属于当前用户按 404（api.md 第 2 节）。
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       id  path     string true "会话 ID"
// @Success     200 {object} http.SessionDetailDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     404 {object} httpx.Envelope "not_found：不存在或不属于当前用户"
// @Router      /api/v1/sessions/{id} [get]
func (h *sessionViewHandlers) detail(c *gin.Context) {
	// 票 46（spec 决策 52）：读会话内容纳入高危验证——登录后第一次访问
	// 会话（详情/消息/事件三者任一）要求邮箱验证，解锁按票 26 的登录会话
	// 语义 + 滑动续期生效。列表与止损（interrupt）不在此门内。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	view, queued, err := h.sessions.Get(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, sessionDetailView(view, queued))
}

// events 处理 GET /sessions/{id}/events?page&limit：只含元数据。
//
// @Summary     会话事件时间线
// @Description 分页返回该会话的入口记录（api.md 第 8 节）：只含元数据——事件名、处理结果、HTTP 状态、延迟与请求 ID，不含载荷内容。
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       id    path     string true  "会话 ID"
// @Param       page  query    int    false "页码，默认 1"
// @Param       limit query    int    false "每页条数，默认 20，最大 100"
// @Success     200   {object} http.SessionEventsPageDoc
// @Failure     401   {object} httpx.Envelope "unauthorized"
// @Failure     404   {object} httpx.Envelope "not_found：不存在或不属于当前用户"
// @Router      /api/v1/sessions/{id}/events [get]
func (h *sessionViewHandlers) events(c *gin.Context) {
	// 票 46：事件记录同属“读会话内容”（见 detail 的 WHY）。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	items, total, err := h.sessions.Events(c.Request.Context(), userIDOf(c), c.Param("id"), servicessessions.EventsInput{
		Page:  page,
		Limit: limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for i := range items {
		out = append(out, gin.H{
			"id":          items[i].ID,
			"event":       items[i].Event,
			"outcome":     items[i].Outcome,
			"http_status": items[i].HTTPStatus,
			"latency_ms":  items[i].LatencyMs,
			"request_id":  items[i].RequestID,
			"created_at":  items[i].CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": out}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// messages 处理 GET /sessions/{id}/messages?after=&limit=（票 01，ADR-0013）：
// 代理会话的消息增量读取，按 seq 升序返回解密文本，has_more 标记是否还有。
//
// @Summary     会话消息
// @Description 增量读取属主一条会话的代理消息（api.md 第 7.1 节）：按 seq 升序返回，text 已解密。after 是客户端已有的最大 seq（缺省 0 从头拉），limit 缺省 50、上限 200。data 是 {messages: [{id, seq, role, content_type, text, created_at}], has_more}；has_more=true 表示还有更多，客户端继续按最后一个 seq 追问。会话未知或不属于当前用户返回 404。
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       id    path     string true  "会话行 ID"
// @Param       after query    int    false "已有消息的最大 seq，缺省 0"
// @Param       limit query    int    false "本页上限，缺省 50，最大 200"
// @Success     200   {object} httpx.Envelope{data=http.SessionMessagesResponse}
// @Failure     400   {object} httpx.Envelope "validation_failed：after 或 limit 不合法"
// @Failure     401   {object} httpx.Envelope "unauthorized"
// @Failure     404   {object} httpx.Envelope "not_found：会话不存在或不属于当前用户"
// @Router      /api/v1/sessions/{id}/messages [get]
func (h *sessionViewHandlers) messages(c *gin.Context) {
	// 票 46：消息正文是最敏感的内容——与详情/事件同一道二次验证门。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	after := int64(0)
	if raw := c.Query("after"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "after", Rule: "int"}}))
			return
		}
		after = parsed
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "limit", Rule: "int"}}))
			return
		}
		limit = parsed
	}
	rows, hasMore, err := h.sessions.Messages(c.Request.Context(), userIDOf(c), c.Param("id"),
		servicessessions.MessagesInput{After: after, Limit: limit})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for i := range rows {
		out = append(out, gin.H{
			"id":           rows[i].ID,
			"seq":          rows[i].Seq,
			"role":         rows[i].Role,
			"content_type": rows[i].ContentType,
			"text":         string(rows[i].Text),
			"created_at":   rows[i].CreatedAt.UTC().Format(time.RFC3339),
			// 票 33：消息来源标注（空/local_window）——网页据此渲染“本机窗
			// 口”徽标；实时会话流的消息该键为空串。
			"origin": rows[i].Origin,
		})
	}
	httpx.OK(c, http.StatusOK, gin.H{"messages": out, "has_more": hasMore})
}

// sendMessageReq 是 POST /sessions/{id}/messages 的请求体（票 04 前端契约）。
type sendMessageReq struct {
	Text string `json:"text" binding:"required"`
	// 票 58：网页签的就是行上的当前取值；服务器把行上的值放进帧，请求体
	// 带了但与行不一致 → 409（切换并发时的兜底）。
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Auth 是已配对设备的指令签名信封（票 24，可选）：透传到 message.send
	// 帧（服务器只验形状）。
	Auth *servicesagentserver.CommandAuth `json:"auth,omitempty"`
}

// sendMessage 处理 POST /sessions/{id}/messages（票 02，票 04 的发送端点
// 后端）：登录用户、属主 404、会话 source=agent 且代理在线，否则 409
// agent_offline；校验通过把 message.send 帧经注册表下发给代理，204。
//
// @Summary     发送远程会话消息
// @Description 给属主一条远程会话（source=agent）发一条消息（spec 3.5）：校验属主与代理在线后经代理通道下发（message.send 帧），204 无正文——新消息经代理回传落库后由 agent.message 事件驱动增量拉取。回合中发送由代理并入当前轮（steering）。会话未知或不属于当前用户 404；非代理会话或代理离线 409 agent_offline。
// @Tags        会话
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                     true  "会话行 ID"
// @Param       body body     http.SendMessageRequestDoc true  "消息文本"
// @Success     204  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed：text 缺失、空白或超过 9000 字符"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：会话不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "agent_offline：非代理会话，或代理离线/白名单未就绪"
// @Router      /api/v1/sessions/{id}/messages [post]
func (h *sessionViewHandlers) sendMessage(c *gin.Context) {
	var req sendMessageReq
	if !bindJSON(c, &req) {
		return
	}
	// 票 26：发生内容是高危操作，先过邮箱二次验证；随后按票 24 透传签名。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	if err := h.agents.SendMessage(c.Request.Context(), userIDOf(c), c.Param("id"), req.Text,
		servicesagentserver.ModelChoice{Model: req.Model, Effort: req.Effort}, req.Auth); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// interruptSession 处理 POST /sessions/{id}/interrupt（票 21，spec 决策 33）：
// 打断远程会话的当前生成——进程保留，claude 中断当前动作并回 result，状态
// 随 idle 事件收敛；结束会话（杀进程）走 POST /sessions/{id}/stop（票 60）。
// 校验链与 sendMessage 完全一致：登录用户、属主 404、source=agent 且代理在
// 线 409 agent_offline；204 无正文。打断是止损通道，永远免二次验证（票 26）。
//
// @Summary     打断远程会话当前生成
// @Description 给属主一条远程会话（source=agent）打断当前生成（票 21，spec 决策 33）：校验链与发送端点完全一致（属主 404、非代理会话或代理离线 409 agent_offline），经代理通道下发 session.interrupt 帧——代理只 Interrupt 不关 stdin，进程保留、会话回到可继续状态；claude 吐出的 result 照常落库，状态经既有轮次事件收敛。幂等：已 idle 再点无害（claude 对空闲进程 Interrupt 无害）。
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string true "会话行 ID"
// @Success     204  {object} httpx.Envelope
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：会话不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "agent_offline：非代理会话，或代理离线"
// @Router      /api/v1/sessions/{id}/interrupt [post]
func (h *sessionViewHandlers) interruptSession(c *gin.Context) {
	if err := h.agents.InterruptSession(c.Request.Context(), userIDOf(c), c.Param("id")); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// stopSession 处理 POST /sessions/{id}/stop（票 60，spec 决策 67）：结束
// 远程会话——代理 Interrupt 并关 stdin，进程在当前轮结束后退出，行收敛
// "已结束"、释放并发名额；之后给该对话发消息会自动重新打开。校验链与
// interruptSession 完全一致：登录用户、属主 404、source=agent 且代理在线
// 409 agent_offline；204 无正文。与打断同待遇的止损通道：免二次验证
// （stepup.go 的门放行）、不限流、不要求指令签名。行上没有存活进程
// （远程助手重启留下的空闲行）时，代理按"已经结束"上报 exited（票 60 的
// 代理侧改动），行照常收敛。
//
// @Summary     结束远程会话
// @Description 给属主一条远程会话（source=agent）结束进程（票 60，spec 决策 67）：校验链与打断端点完全一致（会话未知或不属当前用户 404、非代理会话或代理离线 409 agent_offline），经代理通道下发 session.stop——代理 Interrupt 并关 stdin，进程退出、行收敛"已结束"、释放并发名额。与打断同一待遇的止损通道：免邮箱安全验证、不限流、不要求指令签名；未配对的设备同样能结束。幂等：行上没有存活进程（远程助手重启留下的空闲行）时，代理按已结束上报 session.state exited，不再回错误
// @Tags        会话
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string true "会话行 ID"
// @Success     204  {object} httpx.Envelope
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：会话不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "agent_offline：非代理会话，或代理离线"
// @Router      /api/v1/sessions/{id}/stop [post]
func (h *sessionViewHandlers) stopSession(c *gin.Context) {
	if err := h.agents.StopSession(c.Request.Context(), userIDOf(c), c.Param("id")); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// sessionView 拼列表条目（api.md 第 8 节）：状态、标题（票 P2-02）、来源
// Token、项目目录与最近活动。title 只在用户自定义了会话标题时非空。
// 短标识三元组（票 02）由 model.SessionRefOf 派生：display_name 标题优先、
// short_key 取标识末 4 位、sub_agent 标记子代理行；属主语义不变——行
// 已经过属主条件，派生是纯函数。state 与 pending_requests（票 06）由
// services/sessions 在读时补齐：state 是校正后的值（有 pending 就是
// waiting、ended_at 非空就是 ended、存值 waiting 且无 pending 就是
// running、其余照存值），pending_requests 只数 status=pending 的请求行，
// 没有就是 0；校正只影响回应，不改库、不发 session.updated。source
// （票 02）：上报 Token 用途是 agent 即远程会话（hook 为缺省）——票 15
// 起 web 不再按来源 gate 对话工作台，该键只用于列表标记与分叉卡显隐。
// session_key（票 15，spec 决策 21）：claude 会话键——web 工作台对 hook
// 会话的分叉续开要按它调 POST /agent/sessions/resume（服务端按会话键反
// 查源行，ADR-0014）；会话行已经属主隔离，会话键本就以 short_key 末 4 位
// / 可续开列表的形式对同一属主可见，属主可见不引入新暴露面。
func sessionView(v *model.ClaudeSessionView) gin.H {
	sess := &v.ClaudeSession
	ref := model.SessionRefOf(*sess)
	source := "hook"
	if v.TokenPurpose == model.APITokenPurposeAgent {
		source = "agent"
	}
	return gin.H{
		"id":           sess.ID,
		"state":        sess.State,
		"token_name":   v.TokenName,
		"source":       source,
		"session_key":  sess.SessionKey,
		"title":        sess.Title,
		"project_name": sess.ProjectName,
		"cwd":          sess.CWD,
		"model":        sess.Model,
		// 票 58：推理强度（--effort 原样值；空 = 不指定）。
		"effort":           sess.Effort,
		"last_event_at":    timeStrOf(sess.LastEventAt),
		"created_at":       sess.CreatedAt.UTC().Format(time.RFC3339),
		"display_name":     ref.DisplayName,
		"short_key":        ref.ShortKey,
		"sub_agent":        ref.SubAgent,
		"pending_requests": v.PendingRequests,
	}
}

// sessionDetailView 拼详情：列表条目加排队指令数与首见/结束时间点，以及
// 票 65 的只读跟随字段：view_only（布尔，缺省 false）与 follow_session_id
// （仅本机行：其跟随行 ID；没有或代理行为 null），以及票 67 的插话块
// interject（null 表示不适用：代理行；enabled=false 表示没有装 hook）。
func sessionDetailView(v *model.ClaudeSessionView, queued int64) gin.H {
	body := sessionView(v)
	body["queued_instructions"] = queued
	body["first_seen_at"] = v.ClaudeSession.FirstSeenAt.UTC().Format(time.RFC3339)
	body["ended_at"] = timeStrOf(v.ClaudeSession.EndedAt)
	body["view_only"] = v.ClaudeSession.ViewOnly
	if v.FollowSessionID != "" {
		body["follow_session_id"] = v.FollowSessionID
	} else {
		body["follow_session_id"] = nil
	}
	body["interject"] = interjectViewJSON(v.Interject)
	// 票 68：对话读取模型块（id/agent_id/web_session_id/local_session_id/
	// last_prompt/row_ids/driver）；传同一对话任一成员行 ID 都得到同一份块。
	body["conversation"] = conversationDetailJSON(v.Conversation)
	return body
}

// interjectViewJSON 把插话块映射成回应形态（api.md 第 8 节）：enabled 布尔，
// 其余字段在缺失时输出 null。
func interjectViewJSON(v *model.InterjectView) gin.H {
	if v == nil {
		return nil
	}
	out := gin.H{"enabled": v.Enabled}
	if v.Enabled && v.LocalSessionID != "" {
		out["local_session_id"] = v.LocalSessionID
	} else {
		out["local_session_id"] = nil
	}
	if v.Enabled && v.State != "" {
		out["state"] = v.State
	} else {
		out["state"] = nil
	}
	out["hold_until"] = timeStrOf(v.HoldUntil)
	if v.HoldNoticeID != "" {
		out["hold_notice_id"] = v.HoldNoticeID
	} else {
		out["hold_notice_id"] = nil
	}
	return out
}
