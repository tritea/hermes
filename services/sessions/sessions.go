// Package sessions 是 Claude 会话视图域的业务（api.md 第 8 节）：
// 列表、详情与事件时间线（只含元数据）。本包只读：状态的判定在
// services/ingest 与清理任务里（system-design 2.3 的状态机），视图
// 服务只渲染行上已有的状态。
//
// 依赖：model、pkg；仓储接口在本包定义，由 repository/session、
// repository/instruction 与 repository/hookevent 实现。
package sessions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
)

// SessionStore 是会话视图的仓储能力，由 repository/session.Store 实现。
type SessionStore interface {
	ListClaudeSessionViewsByUser(ctx context.Context, userID, state string, page, limit int) ([]model.ClaudeSessionView, int64, error)
	GetClaudeSessionViewByID(ctx context.Context, userID, sessionID string) (*model.ClaudeSessionView, error)
	// FollowRowIDOfLocal 取属主某本机行当前的跟随行 ID（票 65，详情字段）：
	// 没有返回空串。
	FollowRowIDOfLocal(ctx context.Context, userID, localRowID string) (string, error)
	// ListHookRowsBySessionKey 列出属主某会话键下 hooks 用途的本机行，最新的
	// 在前（票 67 详情的 interject 块：只读跟随行按会话键找本机行）。
	ListHookRowsBySessionKey(ctx context.Context, userID, sessionKey string) ([]model.ClaudeSession, error)
	// GetWebRowOfLocal 取属主某本机行当前的网页行（票 68）；
	// 没有返回 model.ErrNotFound。
	GetWebRowOfLocal(ctx context.Context, userID, localRowID string) (*model.ClaudeSession, error)
	// ListWebRowsByToken 列出属主某代理 Token 名下 agent_id 为空的网页行
	// （含只读跟随行，票 68）。
	ListWebRowsByToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error)
	// ListHookRowsLinkedToToken 列出被该 Token 的网页行 follows_session_id
	// 指向的本机行（hooks 用途、agent_id 为空，票 68）。
	ListHookRowsLinkedToToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error)
	// ListUnlinkedHookRows 列出没有任何跟随行指向的 hooks 主行（票 68）。
	ListUnlinkedHookRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListHookMainRows 列出属主全部 hooks 主行（agent_id 为空，票 68 审查
	// 第 4 条：统一归属规则按归属助手筛选本机成员）。
	ListHookMainRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListFollowRowsByUser 列出属主全部带 follows_session_id 指向的网页行，
	// 最新创建的在前（票 68 审查第 4 条）。
	ListFollowRowsByUser(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListHookSubAgentRows 列出 hooks 用途的子代理行（agent_id 非空，票 68：
	// 子代理行独立成条）。
	ListHookSubAgentRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
}

// InstructionCounter 是排队指令的计数能力，由 repository/instruction.Store 实现：
// 会话详情的“排队中的指令数”（api.md 第 8 节）。
type InstructionCounter interface {
	CountQueuedBySession(ctx context.Context, userID, sessionID string, now time.Time) (int64, error)
}

// PendingRequestCounter 是待处理请求的计数能力，由 repository/pendingrequest
// 实现（票 06，spec 4.4）：一条 GROUP BY 查询数出属主各会话仍处 pending 的
// 请求行数。列表页按页的会话 ID 批量计数（一次 IN 查询，不逐会话 N+1），
// 详情复用同一方法、只传一个 ID。计数只认 pending：终态不算，别人的请求
// 不串数（user_id 条件，ADR-0006），值守等待中的提醒不在请求表里、天然不计。
type PendingRequestCounter interface {
	CountPendingBySessions(ctx context.Context, userID string, sessionIDs []string) (map[string]int64, error)
}

// EventReader 是入口记录的读取能力，由 repository/hookevent.Store 实现：
// 事件时间线读 hook_events（只含元数据，不含载荷内容）。
type EventReader interface {
	ListBySession(ctx context.Context, userID, sessionID string, page, limit int) ([]model.HookEvent, int64, error)
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
// Pending 允许为 nil：只有不装配计数仓储的单元测试会缺省，此时跳过
// 计数与状态校正，视图原样返回；生产装配恒有（internal/app）。
type Config struct {
	Clock        clock.Clock
	Sessions     SessionStore
	Instructions InstructionCounter
	Events       EventReader
	Pending      PendingRequestCounter
	// Messages 是代理消息的读取能力（票 01，ADR-0013）：与 Pending 同理，
	// 不装配的单元测试缺省，生产装配恒有（internal/app）。
	Messages MessageStore
	// Holds 是值守挂起提醒的读取能力（票 67）：详情 interject 块的
	// hold_notice_id。缺省（nil，最小装配）时不算挂起字段。
	Holds HoldReader
	// 票 68 的对话读取模型依赖：AgentPresence 报告代理在线（缺省 nil 时
	// agent_online 恒 false）；Tokens 反查网页行接入码的 public_id；
	// AgentTokens/AgentFolders 决定本机行的目录覆盖归属（多个助手都覆盖
	// 时取 Token 清单里第一个覆盖的）；LocalWindow 取最近一条本机窗口消息；
	// LastPrompt 取最近一条用户文本消息（票 72，缺省 nil 时 last_prompt 为空串）。
	AgentPresence AgentPresence
	Tokens        PublicIDReader
	AgentTokens   AgentTokenReader
	AgentFolders  AgentFolderReader
	LocalWindow   LocalWindowReader
	LastPrompt    LastPromptReader
	// Log 允许为 nil（用 slog.Default()）。票 67：插话块的查询降级时记 Warn。
	Log *slog.Logger
}

// Service 是会话视图域服务。
type Service struct {
	clock        clock.Clock
	sessions     SessionStore
	instructions InstructionCounter
	events       EventReader
	pending      PendingRequestCounter
	messages     MessageStore
	holds        HoldReader
	presence     AgentPresence
	tokens       PublicIDReader
	agentTokens  AgentTokenReader
	agentFolders AgentFolderReader
	localWindow  LocalWindowReader
	lastPrompt   LastPromptReader
	log          *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:        cfg.Clock,
		sessions:     cfg.Sessions,
		instructions: cfg.Instructions,
		events:       cfg.Events,
		pending:      cfg.Pending,
		messages:     cfg.Messages,
		holds:        cfg.Holds,
		presence:     cfg.AgentPresence,
		tokens:       cfg.Tokens,
		agentTokens:  cfg.AgentTokens,
		agentFolders: cfg.AgentFolders,
		localWindow:  cfg.LocalWindow,
		lastPrompt:   cfg.LastPrompt,
		log:          cfg.Log,
	}
}

// ListInput 是会话列表的查询参数。
type ListInput struct {
	State string
	Page  int
	Limit int
}

// List 分页返回属主的会话视图（api.md 第 8 节 GET /sessions）：
// state 过滤取会话状态封闭词汇。条目另带 pending_requests 计数，state
// 按读视图校正（票 06，spec 4.4）——只影响回应，不写库、不发事件。
func (s *Service) List(ctx context.Context, userID string, in ListInput) ([]model.ClaudeSessionView, int64, error) {
	if in.State != "" && !model.IsValidClaudeSessionState(in.State) {
		return nil, 0, services.ValidationError([]model.FieldIssue{{Field: "state", Rule: "oneof"}})
	}
	if in.Page < 1 {
		in.Page = 1
	}
	if in.Limit < 1 || in.Limit > 100 {
		in.Limit = 20
	}
	views, total, err := s.sessions.ListClaudeSessionViewsByUser(ctx, userID, in.State, in.Page, in.Limit)
	if err != nil {
		return nil, 0, err
	}
	corrected, err := s.correctViews(ctx, userID, views)
	if err != nil {
		return nil, 0, err
	}
	return corrected, total, nil
}

// Get 取属主的一条会话视图与排队指令数（api.md 第 8 节 GET /sessions/{id}）：
// 未知或不属于该用户一律 404（api.md 第 2 节，不泄露是否存在）。条目另带
// pending_requests 计数，state 按读视图校正（与 List 同一规则，票 06）。
func (s *Service) Get(ctx context.Context, userID, sessionID string) (*model.ClaudeSessionView, int64, error) {
	view, err := s.sessions.GetClaudeSessionViewByID(ctx, userID, sessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, 0, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, 0, err
	}
	queued, err := s.instructions.CountQueuedBySession(ctx, userID, sessionID, s.clock.Now())
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count queued instructions: %w", err)
	}
	// 经 correctViews 拷贝后返回：不回写仓储给的原视图（不可变更新，
	// 也防调用方经由返回值改到别处持有的行值）。
	corrected, err := s.correctViews(ctx, userID, []model.ClaudeSessionView{*view})
	if err != nil {
		return nil, 0, err
	}
	// 票 65：本机对话行的详情补其跟随行 ID（只读跟随可进入页面）；空串由
	// 传输层输出为 null。只对 hook 用途的行查询。
	if view.TokenPurpose == model.APITokenPurposeHooks {
		followID, err := s.sessions.FollowRowIDOfLocal(ctx, userID, view.ClaudeSession.ID)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to load follow row id of local session: %w", err)
		}
		corrected[0].FollowSessionID = followID
	}
	// 票 67：详情补插话块——只读形态的页面行（本机行或只读跟随行）非 nil，
	// 代理行为 nil（传输层输出 null）；附加查询出错时降级为不可插话，详情
	// 照常返回。
	corrected[0].Interject = s.interjectViewOf(ctx, userID, &corrected[0])
	// 票 68：详情补对话读取模型（成员行归并、谁在驱动、助手归属）；附加
	// 查询失败在 conversationOfView 内降级，不让详情失败。
	corrected[0].Conversation = s.conversationOfView(ctx, userID, &corrected[0])
	return &corrected[0], queued, nil
}

// correctViews 给视图补 pending_requests 计数并按读视图校正 state
// （票 06，spec 4.4）。有 pending 就是 waiting；ended_at 非空就是 ended；
// 存的是 waiting 但已无 pending 就是 running；其余照存值（规则见
// EffectiveSessionState）。只改拷贝出的视图，不写库、不发事件。
// Pending 计数仓储缺省（nil）时跳过：没有计数就没有校正依据，视图原样
// 返回——生产装配恒有该依赖，缺省只出现在单元测试的记录型仓储里。
func (s *Service) correctViews(ctx context.Context, userID string, views []model.ClaudeSessionView) ([]model.ClaudeSessionView, error) {
	if s.pending == nil || len(views) == 0 {
		return views, nil
	}
	ids := make([]string, 0, len(views))
	for i := range views {
		ids = append(ids, views[i].ClaudeSession.ID)
	}
	counts, err := s.pending.CountPendingBySessions(ctx, userID, ids)
	if err != nil {
		// 计数失败让接口失败，不静默成 0（票 06）：0 会把“在等”伪装成
		// “没事”，比 5xx 更误导。
		return nil, fmt.Errorf("failed to count pending requests: %w", err)
	}
	out := make([]model.ClaudeSessionView, len(views))
	for i := range views {
		v := views[i] // 值拷贝：不改仓储返回的切片元素
		v.PendingRequests = counts[v.ClaudeSession.ID]
		v.ClaudeSession.State = EffectiveSessionState(v.ClaudeSession.State, v.ClaudeSession.EndedAt, v.PendingRequests)
		out[i] = v
	}
	return out, nil
}

// EventsInput 是事件时间线的查询参数。
type EventsInput struct {
	Page  int
	Limit int
}

// Events 分页返回属主一条会话的入口记录（api.md 第 8 节
// GET /sessions/{id}/events 的事件时间线）。入口记录只存元数据：
// 事件名、处理结果、HTTP 状态、延迟与请求 ID——不含载荷内容。
func (s *Service) Events(ctx context.Context, userID, sessionID string, in EventsInput) ([]model.HookEvent, int64, error) {
	if _, err := s.sessions.GetClaudeSessionViewByID(ctx, userID, sessionID); err != nil {
		return nil, 0, wrapNotFound(err)
	}
	if in.Page < 1 {
		in.Page = 1
	}
	if in.Limit < 1 || in.Limit > 100 {
		in.Limit = 20
	}
	return s.events.ListBySession(ctx, userID, sessionID, in.Page, in.Limit)
}

// wrapNotFound 把仓储的 ErrNotFound 映射成 404（api.md 第 2 节）。
func wrapNotFound(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return err
}
