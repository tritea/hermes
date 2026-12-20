// 远程代理的登录态 REST 端点（票 05b，spec 3.11）：代理面板、新建会话、
// 可续开列表与续开。与会话视图一样要求登录且属主隔离；代理侧指令仍走
// WS 通道（ADR-0013），这里只做请求解码与回应编码。
package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentCreateReq 是 POST /agent/sessions 的请求体（前端契约 AgentCreateInput）。
type agentCreateReq struct {
	AgentID string `json:"agent_id"`
	Folder  string `json:"folder"`
	Text    string `json:"text"`
	// 票 58：可选模型与推理强度（只从当前上报清单里选；空 = 代理配置默认）。
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Auth 是已配对设备的指令签名信封（票 24，可选）：服务器只验形状、
	// 原样透传到 session.start 帧（验签在本机代理）。
	Auth *agentserver.CommandAuth `json:"auth,omitempty"`
}

// agentResumeReq 是 POST /agent/sessions/resume 的请求体。Folder 是可选的
// transcript 所在目录（票 19，来自可续开扫描结果）：源行不存在时服务端用
// 它补 cwd。Mode 是续开模式（票 19 方案 C）：fork（分叉，默认）| takeover
// （原地接管）；缺省按旧 fork 布尔回退归一。
type agentResumeReq struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
	Fork      bool   `json:"fork"`
	Folder    string `json:"folder"`
	Mode      string `json:"mode"`
	// 票 58：可选模型与推理强度（缺省沿用目标行已有取值或空）。
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Auth 是已配对设备的指令签名信封（票 24，可选）：透传到
	// session.resume 帧。
	Auth *agentserver.CommandAuth `json:"auth,omitempty"`
}

// listProxies 处理 GET /agent/proxies（api.md 第 7 节）：当前用户全部有效
// purpose=agent 的 Token 行，带在线状态、最后上报的白名单快照（票 36：离线
// 保留最后已知值）与运行中会话数。
//
// @Summary     代理面板
// @Description 返回当前用户全部有效的代理接入（purpose=agent 的 Token）：agent_id 是 Token 的 public_id（与 WS auth_ok 一致），online 取注册表；folders/proxy_fp/require_signed/paused 是代理最后上报的快照（票 36：离线保留最后已知值，网页签名态跨断线稳定；从未上报的 Token 为空数组/空串），running_sessions 是该 Token 名下 state=running 且未结束的会话数（票 16：空闲 idle 不算“运行中”）。无代理时返回空数组。该端点不依赖代理在线。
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
			"proxy_fp":         row.ProxyFP,
			"require_signed":   row.RequireSigned,
			// 票 27：本机急停状态（网页显示“已暂停”并禁用发送）。
			"paused": row.Paused,
			// 票 58：可选模型/推理强度清单与缺省值（最后上报的快照；旧代理
			// 不上报时为 []/空串，网页不出下拉）。
			"models":         row.Models,
			"efforts":        row.Efforts,
			"default_model":  row.DefaultModel,
			"default_effort": row.DefaultEffort,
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
	// 票 26：高危操作先过邮箱二次验证，再走票 24 的签名透传。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	rowID, err := h.agents.CreateSession(c.Request.Context(), userIDOf(c), req.AgentID, req.Folder, req.Text,
		agentserver.ModelChoice{Model: req.Model, Effort: req.Effort}, req.Auth)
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
// @Description 查询某在线代理某个白名单目录下的本地 Claude 会话（ADR-0014，扫描范围为该目录子树，票 13）：服务端经代理通道下发 resumable.query 并等待 resumable.report（超时 10 秒）。返回 [{session_id, display_name, summary, created_at, interactive, folder, conversation_id}]；created_at/folder 可能为空串。票 68 起每条增 conversation_id（string|null）：该会话键在本助手下对应对话的规范行 ID，没有对话为 null（"只在电脑上"）；不再剔除 hook 归属条目。分页回应另带 stale（布尔）与 scanned_at（RFC3339）：在线 stale=false；离线有同参数快照回 200、stale=true，没有（参数不同也算没有）回 409。快照按 tokenID|folder|subtree|offset|limit 键存最近 20 页、撤销接入码即清。interactive=true 表示终端交互会话，续开必须分叉；false 表示代理托管会话，可原地续开。folder 是该会话所在编码目录对应的本地子目录（供前端分组）。代理只上报只读元数据，不上传 transcript 正文。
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
	// 票 43（spec 决策 50）：offset/limit 可选——两个参数都不给时保持旧的
	// 数组回应（未刷新的旧前端照常工作）；给了任一参数回
	// {items,total,offset,limit}（offset 默认 0，limit 默认 50、夹在 1..200）。
	// subtree=0/false 只要恰好等于 folder 的目录（默认子树扫描）。
	offset, limit, paged, ok := pageQuery(c)
	if !ok {
		return
	}
	subtree := subtreeQuery(c)
	outcome, err := h.agents.ResumableSessionsWithMeta(c.Request.Context(), userIDOf(c),
		c.Query("agent_id"), c.Query("folder"), offset, limit, subtree)
	if err != nil {
		// 客户端断开时没有必要（也写不出去）再回错误：等待表项已由服务层清理。
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	rows, total := outcome.Items, outcome.Total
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
			// 票 68：该会话键在本助手下对应对话的规范行 ID；没有对话为 null
			// （只在电脑上的条目）。
			"conversation_id": nullableID(row.ConversationID),
		})
	}
	if !paged {
		httpx.OK(c, http.StatusOK, items)
		return
	}
	// 票 68 §2.2：分页回应增 stale / scanned_at（旧数组形态不带）。
	resp := pagedResponse(c, items, total, offset, limit)
	resp["stale"] = outcome.Stale
	resp["scanned_at"] = outcome.ScannedAt.UTC().Format(time.RFC3339)
	httpx.OK(c, http.StatusOK, resp)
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
	// 票 43：与 GET /agent/resumable 同一分页约定（无参数=旧数组，有参数=
	// {items,total,offset,limit}）。
	offset, limit, paged, ok := pageQuery(c)
	if !ok {
		return
	}
	rows, total, err := h.agents.AgentDirs(c.Request.Context(), userIDOf(c),
		c.Query("agent_id"), c.Query("folder"), offset, limit)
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
	if !paged {
		httpx.OK(c, http.StatusOK, items)
		return
	}
	httpx.OK(c, http.StatusOK, pagedResponse(c, items, total, offset, limit))
}

// pageQuery 解析分页参数（票 43）：两个参数都不出现 = 旧形态（offset 0、
// limit 0=全部）且 paged=false；出现任一参数即分页，offset 默认 0、limit
// 默认 50 并夹在 1..200。解析失败时已写 400 validation_failed 并返回 ok=false。
func pageQuery(c *gin.Context) (offset, limit int, paged, ok bool) {
	q := c.Request.URL.Query()
	hasOffset, hasLimit := q.Has("offset"), q.Has("limit")
	if !hasOffset && !hasLimit {
		return 0, 0, false, true
	}
	parse := func(key string, def int) (int, error) {
		raw := q.Get(key)
		if raw == "" {
			return def, nil
		}
		return strconv.Atoi(raw)
	}
	offset, err := parse("offset", 0)
	if err != nil || offset < 0 {
		httpx.ErrorWithDetails(c, http.StatusBadRequest, model.CodeValidationFailed, "请求参数不合法",
			[]httpx.FieldError{{Field: "offset", Rule: "non_negative_integer"}})
		return 0, 0, false, false
	}
	limit, err = parse("limit", defaultPageLimit)
	if err != nil || limit < 1 {
		httpx.ErrorWithDetails(c, http.StatusBadRequest, model.CodeValidationFailed, "请求参数不合法",
			[]httpx.FieldError{{Field: "limit", Rule: "positive_integer"}})
		return 0, 0, false, false
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	return offset, limit, true, true
}

// subtreeQuery 解析 subtree 参数（票 43 增补）：缺省为真（子树扫描）；
// 0/false 表示只要恰好等于 folder 的目录。
func subtreeQuery(c *gin.Context) bool {
	raw := strings.ToLower(c.Query("subtree"))
	return !(raw == "0" || raw == "false")
}

// 分页默认值与上限（票 43）：一页 50 条，最多 200。
const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// pagedResponse 组装分页回应 {items,total,offset,limit}。
func pagedResponse(c *gin.Context, items []gin.H, total, offset, limit int) gin.H {
	return gin.H{"items": items, "total": total, "offset": offset, "limit": limit}
}

// listFolders 处理 GET /agent/folders?agent_id=（票 43 增补）：目录索引
// [{folder,count}]，供会话页侧边栏按目录分组懒加载。
func (h *agentHandlers) listFolders(c *gin.Context) {
	infos, err := h.agents.AgentFolders(c.Request.Context(), userIDOf(c), c.Query("agent_id"))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(infos))
	for _, info := range infos {
		items = append(items, gin.H{"folder": info.Folder, "count": info.Count})
	}
	httpx.OK(c, http.StatusOK, items)
}

// resumeSession 处理 POST /agent/sessions/resume：mode=fork 分叉续开终端
// 交互会话（ADR-0014），mode=takeover 原地接管（票 19 方案 C）。
//
// @Summary     续开远程会话
// @Description 续开一条本地 Claude 会话（ADR-0014；票 19/方案 C）：body {agent_id, session_id, fork, folder?, mode?}。mode=fork（默认分叉档）：源行允许是 hook 记录的终端会话（必须属于当前用户，否则 404），服务端新建代理托管的目标行并下发 --fork-session；源行不存在时用 folder（可续开扫描的归属目录）补 cwd——folder 须过该代理白名单子树校验（否则 409 agent_offline），仍缺则 404 既有文案。mode=takeover（原地接管，单线历史）：代理托管行原地续开（running 409 conflict）；终端会话接管建 session_key=源会话键的目标行；无行+folder+takeover 的目标行 session_key 直接用源会话键。mode 缺省按旧 fork 布尔回退（fork=true 视同 fork、false 视同 takeover），未知值 400 validation_failed。回应 {claude_session_id} 是会话行 ID（分叉/接管时是新行 ID，代理托管行原地续开时是原行 ID），前端据此跳转。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AgentResumeRequestDoc true "代理、会话键与续开模式"
// @Success     200  {object} http.AgentSessionCreatedDoc
// @Failure     400  {object} httpx.Envelope "validation_failed：mode 不是 fork/takeover"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：代理或会话不属于当前用户，或终端会话未被 Hermes 记录"
// @Failure     409  {object} httpx.Envelope "conflict：会话正在运行；agent_offline：代理离线或目录不在白名单内"
// @Router      /api/v1/agent/sessions/resume [post]
func (h *agentHandlers) resumeSession(c *gin.Context) {
	var req agentResumeReq
	if !bindJSON(c, &req) {
		return
	}
	// 票 26：高危操作先过邮箱二次验证，再走票 19 的模式归一与票 24 签名透传。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	// mode 归一（票 19 方案 C）：mode 字段优先于旧 fork 布尔；缺省按旧布尔
	// 回退——fork=true 视同 mode=fork（分叉），fork=false 视同 takeover
	// （旧原地续开与接管同一 frame.fork=false 语义）。旧客户端只发 fork
	// 布尔的行为完全不变；mode 显式给值时以 mode 为准。未知值由服务层
	// 400（validation_failed）。
	mode := req.Mode
	if mode == "" {
		if req.Fork {
			mode = agentserver.ResumeModeFork
		} else {
			mode = agentserver.ResumeModeTakeover
		}
	}
	rowID, err := h.agents.ResumeRemoteSession(c.Request.Context(), userIDOf(c),
		req.AgentID, req.SessionID, req.Folder, mode,
		agentserver.ModelChoice{Model: req.Model, Effort: req.Effort}, req.Auth)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	// WHY 键名沿用前端契约 claude_session_id：值实际是会话行 ID（分叉时是
	// 新行 ID），前端按它拼 /sessions/{id} 跳转。字段名不改。
	httpx.OK(c, http.StatusOK, gin.H{"claude_session_id": rowID})
}
