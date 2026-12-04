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
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
)

// SessionStore 是会话视图的仓储能力，由 repository/session.Store 实现。
type SessionStore interface {
	ListClaudeSessionViewsByUser(ctx context.Context, userID, state string, page, limit int) ([]model.ClaudeSessionView, int64, error)
	GetClaudeSessionViewByID(ctx context.Context, userID, sessionID string) (*model.ClaudeSessionView, error)
}

// InstructionCounter 是排队指令的计数能力，由 repository/instruction.Store 实现：
// 会话详情的“排队中的指令数”（api.md 第 8 节）。
type InstructionCounter interface {
	CountQueuedBySession(ctx context.Context, userID, sessionID string, now time.Time) (int64, error)
}

// EventReader 是入口记录的读取能力，由 repository/hookevent.Store 实现：
// 事件时间线读 hook_events（只含元数据，不含载荷内容）。
type EventReader interface {
	ListBySession(ctx context.Context, userID, sessionID string, page, limit int) ([]model.HookEvent, int64, error)
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock        clock.Clock
	Sessions     SessionStore
	Instructions InstructionCounter
	Events       EventReader
}

// Service 是会话视图域服务。
type Service struct {
	clock        clock.Clock
	sessions     SessionStore
	instructions InstructionCounter
	events       EventReader
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	return &Service{
		clock:        cfg.Clock,
		sessions:     cfg.Sessions,
		instructions: cfg.Instructions,
		events:       cfg.Events,
	}
}

// ListInput 是会话列表的查询参数。
type ListInput struct {
	State string
	Page  int
	Limit int
}

// List 分页返回属主的会话视图（api.md 第 8 节 GET /sessions）：
// state 过滤取会话状态封闭词汇。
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
	return s.sessions.ListClaudeSessionViewsByUser(ctx, userID, in.State, in.Page, in.Limit)
}

// Get 取属主的一条会话视图与排队指令数（api.md 第 8 节 GET /sessions/{id}）：
// 未知或不属于该用户一律 404（api.md 第 2 节，不泄露是否存在）。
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
	return view, queued, nil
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
