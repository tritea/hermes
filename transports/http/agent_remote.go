// 远程代理的登录态 REST 端点（票 05b，spec 3.11）：代理面板、新建会话、
// 可续开列表与续开。与会话视图一样要求登录且属主隔离；代理侧指令仍走
// WS 通道（ADR-0013），这里只做请求解码与回应编码。
package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// agentCreateReq 是 POST /agent/sessions 的请求体（前端契约 AgentCreateInput）。
type agentCreateReq struct {
	AgentID string `json:"agent_id"`
	Folder  string `json:"folder"`
	Text    string `json:"text"`
}

// agentResumeReq 是 POST /agent/sessions/resume 的请求体。
type agentResumeReq struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
	Fork      bool   `json:"fork"`
}

// listProxies 处理 GET /agent/proxies（api.md 第 7 节）：当前用户全部有效
// purpose=agent 的 Token 行，带在线状态、当前连接上报的白名单与运行中会话数。
//
// @Summary     代理面板
// @Description 返回当前用户全部有效的代理接入（purpose=agent 的 Token）：agent_id 是 Token 的 public_id（与 WS auth_ok 一致），online 取注册表，folders 是代理当前连接上报的白名单（未上报为空数组），running_sessions 是该 Token 名下 state=running 且未结束的会话数（票 16：空闲 idle 不算“运行中”）。无代理时返回空数组。该端点不依赖代理在线。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Success     200 {array}  http.AgentProxyDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/agent/proxies [get]
func (h *agentHandlers) listProxies(c *gin.Context) {
	rows, err := h.agents.ListProxies(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"agent_id":         row.AgentID,
			"name":             row.Name,
			"online":           row.Online,
			"folders":          row.Folders,
			"running_sessions": row.RunningSessions,
		})
	}
	httpx.OK(c, http.StatusOK, items)
}

// createSession 处理 POST /agent/sessions（前端契约 createAgentSession）：
// 校验属主、文本、代理在线与目录白名单后新建会话行并下发 session.start。
//
// @Summary     新建远程会话
// @Description 在当前用户的在线代理上新建一条远程会话（spec 3.11）：body {agent_id, folder, text}，folder 必须在代理上报的白名单内，text 去空白后必填且不超过 9000 字符。服务端预分配 UUID 会话键（claude --session-id）并落一行会话，随后经代理通道下发 session.start。回应 {claude_session_id} 是会话行 ID（前端据此跳转 /sessions/{id}）；并非 claude 会话键。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AgentCreateRequestDoc true "代理、目录与首条消息"
// @Success     200  {object} http.AgentSessionCreatedDoc
// @Failure     400  {object} httpx.Envelope "validation_failed：text 缺失、空白或超过 9000 字符"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "agent_offline：代理离线或目录不在白名单内"
// @Router      /api/v1/agent/sessions [post]
func (h *agentHandlers) createSession(c *gin.Context) {
	var req agentCreateReq
	if !bindJSON(c, &req) {
		return
	}
	rowID, err := h.agents.CreateSession(c.Request.Context(), userIDOf(c), req.AgentID, req.Folder, req.Text)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	// WHY 键名沿用前端已提交的契约 claude_session_id：前端 resumeTargetId
	// 直接把它拼进 /sessions/{id}，而该路由的 id 是会话行 ID。这里放的
	// 是行 ID，不是 claude 的 UUID 会话键——不要按字段名改值。
	httpx.OK(c, http.StatusOK, gin.H{"claude_session_id": rowID})
}

// listResumable 处理 GET /agent/resumable?agent_id=&folder=（ADR-0014）：
// 经代理 WS 查询白名单目录下的本地 transcripts，interactive 由服务端计算。
//
// @Summary     可续开列表
// @Description 查询某在线代理某个白名单目录下的本地 Claude 会话（ADR-0014，扫描范围为该目录子树，票 13）：服务端经代理通道下发 resumable.query 并等待 resumable.report（超时 10 秒）。返回 [{session_id, display_name, summary, created_at, interactive, folder}]；created_at/folder 可能为空串。interactive=true 表示终端交互会话，续开必须分叉；false 表示代理托管会话，可原地续开。folder 是该会话所在编码目录对应的本地子目录（供前端分组）。代理只上报只读元数据，不上传 transcript 正文。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Param       agent_id query string true "代理的 public_id"
// @Param       folder   query string true "白名单目录"
// @Success     200 {array}  http.ResumableSessionDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     404 {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Failure     409 {object} httpx.Envelope "agent_offline：代理离线或目录不在白名单内"
// @Failure     504 {object} httpx.Envelope "agent_offline：代理未响应"
// @Router      /api/v1/agent/resumable [get]
func (h *agentHandlers) listResumable(c *gin.Context) {
	rows, err := h.agents.ResumableSessions(c.Request.Context(), userIDOf(c),
		c.Query("agent_id"), c.Query("folder"))
	if err != nil {
		// 客户端断开时没有必要（也写不出去）再回错误：等待表项已由服务层清理。
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"session_id":   row.SessionID,
			"display_name": row.DisplayName,
			"summary":      row.Summary,
			"created_at":   row.CreatedAt,
			"interactive":  row.Interactive,
			// 归属子目录（票 13）：子树扫描后每条有自己的归属目录（可以是
			// 查询目录的子目录），前端按它分组。
			"folder": row.Folder,
		})
	}
	httpx.OK(c, http.StatusOK, items)
}

// listDirs 处理 GET /agent/dirs?agent_id=&folder=（票 12，spec 增补 III
// 决策 17）：经代理 WS 查询白名单根下的直属子目录，web 新建表单用它做
// “根目录 → 子目录”两级选择。
//
// @Summary     子目录列表
// @Description 查询某在线代理某个白名单根的直属子目录（票 12，spec 决策 17）：服务端经代理通道下发 dir.list 并等待 dir.report（等待上限与可续开查询一致，10 秒）。返回 [{name, path}]，name 是目录名，path 是完整路径（前端直接用作新建会话的 folder）。folder 必须恰好是代理上报白名单根之一（根下第一层的列举语义；子树内但不是根的目录 409）。校验与超时口径与 GET /agent/resumable 完全一致：归属 404、代理离线 409 agent_offline、等待超时 504 agent_offline。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Param       agent_id query string true "代理的 public_id"
// @Param       folder   query string true "白名单根目录"
// @Success     200 {array}  http.AgentDirDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     404 {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Failure     409 {object} httpx.Envelope "agent_offline：代理离线或目录不是白名单根"
// @Failure     504 {object} httpx.Envelope "agent_offline：代理未响应"
// @Router      /api/v1/agent/dirs [get]
func (h *agentHandlers) listDirs(c *gin.Context) {
	rows, err := h.agents.AgentDirs(c.Request.Context(), userIDOf(c),
		c.Query("agent_id"), c.Query("folder"))
	if err != nil {
		// 客户端断开时没有必要（也写不出去）再回错误：等待表项已由服务层清理。
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"name": row.Name,
			"path": row.Path,
		})
	}
	httpx.OK(c, http.StatusOK, items)
}

// resumeSession 处理 POST /agent/sessions/resume：fork=false 原地续开代理
// 托管会话，fork=true 分叉续开终端交互会话（ADR-0014）。
//
// @Summary     续开远程会话
// @Description 续开一条本地 Claude 会话（ADR-0014）：body {agent_id, session_id, fork}。fork=false 时按 (当前用户, 该代理 Token, session_id) 找会话行，state 为 running 返回 409 conflict；fork=true 时源行允许是 hook 记录的终端会话（必须是当前用户的，否则 404），服务端新建代理托管的目标行并下发 --fork-session。回应 {claude_session_id} 是会话行 ID（分叉时是新行 ID），前端据此跳转。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AgentResumeRequestDoc true "代理、会话键与分叉标记"
// @Success     200  {object} http.AgentSessionCreatedDoc
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：代理或会话不属于当前用户，或终端会话未被 Hermes 记录"
// @Failure     409  {object} httpx.Envelope "conflict：会话正在运行；agent_offline：代理离线或目录不在白名单内"
// @Router      /api/v1/agent/sessions/resume [post]
func (h *agentHandlers) resumeSession(c *gin.Context) {
	var req agentResumeReq
	if !bindJSON(c, &req) {
		return
	}
	rowID, err := h.agents.ResumeRemoteSession(c.Request.Context(), userIDOf(c),
		req.AgentID, req.SessionID, req.Fork)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	// WHY 键名沿用前端契约 claude_session_id：值实际是会话行 ID（分叉时是
	// 新行 ID），前端按它拼 /sessions/{id} 跳转。字段名不改。
	httpx.OK(c, http.StatusOK, gin.H{"claude_session_id": rowID})
}
