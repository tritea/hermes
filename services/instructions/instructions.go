// Package instructions 是指令域的业务（architecture.md 第 2 节“指令队列”）：
// 下指令、撤销、列表与三个送达点的原子认领。本票接第一个送达点——本地提交
// 提示词（UserPromptSubmit）附带；追问窗口内直接送达与一轮结束时带指令续做
// 随票 11 接入，复用同一个原子认领方法（ClaimForDelivery）。
//
// 依赖：model、pkg（含 pkg/realtime 总线）、services/userfeed（事件流写入）。
// 仓储接口在本包定义，由 repository/instruction 实现；会话归属校验复用
// repository/session 的 GetClaudeSessionByID。
package instructions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// InstructionStore 是指令的仓储能力，由 repository/instruction.Store 实现。
// 全部方法带属主条件；状态转换是带条件的 UPDATE（先到先得）。
type InstructionStore interface {
	CreateInstruction(ctx context.Context, in *model.Instruction) error
	GetInstructionByID(ctx context.Context, userID, instructionID string) (*model.Instruction, error)
	ListInstructionsBySession(ctx context.Context, userID, sessionID string) ([]model.Instruction, error)
	ListQueuedBySession(ctx context.Context, userID, sessionID string, now time.Time) ([]model.Instruction, error)
	DeliverQueued(ctx context.Context, userID, sessionID string, ids []string, deliveredVia, deliveredEventID string, at time.Time) ([]model.Instruction, error)
	ExpireOverdueQueued(ctx context.Context, userID, sessionID string, now time.Time) ([]model.Instruction, error)
	CancelQueuedByID(ctx context.Context, userID, instructionID string, at time.Time) (bool, error)
}

// SessionReader 校验会话归属，由 repository/session.Store 实现。
type SessionReader interface {
	GetClaudeSessionByID(ctx context.Context, userID, sessionID string) (*model.ClaudeSession, error)
}

// SettingsReader 读属主设置：指令有效期按用户设置（system-design 第 6 节）取。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// Config 是构造参数。Clock、Tx、Store、Sessions、Feed 必填；Settings 允许为
// nil（读不到设置按部署默认值兜底）；Bus 允许为 nil（不往总线发布）。
type Config struct {
	Clock    clock.Clock
	Tx       Transactor
	Store    InstructionStore
	Sessions SessionReader
	Settings SettingsReader
	Feed     FeedAppender
	Bus      *realtime.Bus
	Log      *slog.Logger
}

// Service 是指令域服务。
type Service struct {
	clock    clock.Clock
	tx       Transactor
	store    InstructionStore
	sessions SessionReader
	settings SettingsReader
	feed     FeedAppender
	bus      *realtime.Bus
	log      *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:    cfg.Clock,
		tx:       cfg.Tx,
		store:    cfg.Store,
		sessions: cfg.Sessions,
		settings: cfg.Settings,
		feed:     cfg.Feed,
		bus:      cfg.Bus,
		log:      cfg.Log,
	}
}

// ErrNotCancellable 表示指令已经不在排队：只有 queued 能撤销
// （api.md 第 2 节的 409 conflict）。传输层按这个哨兵错误映射状态码。
var ErrNotCancellable = errors.New("instruction not cancellable")

// Create 下一条指令（system-design 3.5）：校验正文与会话归属 → 入队 →
// 事件流发一条 instruction.updated。追问窗口内的立即送达随票 11 接入，
// 本票的 create 只入队。via 记创建来源（web | api）。
func (s *Service) Create(ctx context.Context, userID, sessionID, body string, via string) (*model.Instruction, error) {
	// 兼容旧调用：默认在下一轮结束时送达（ADR-0008）。
	return s.CreateWithDelivery(ctx, userID, sessionID, body, via, true, false)
}

// CreateWithDelivery 按调用方选定的送达时机入队（ADR-0008）：onStop 在
// 一轮结束时续做，onPrompt 在下次本地提交提示词时附带，至少选一个。
func (s *Service) CreateWithDelivery(ctx context.Context, userID, sessionID, body string, via string, onStop, onPrompt bool) (*model.Instruction, error) {
	if issues := model.ValidateInstructionBody(body); len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	// 送达时机至少选一个（ADR-0008）：都不选等于永远不会被带走。
	if !onStop && !onPrompt {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "delivery", Rule: "required"}})
	}
	if _, err := s.sessions.GetClaudeSessionByID(ctx, userID, sessionID); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, fmt.Errorf("failed to read session for instruction: %w", err)
	}
	now := s.clock.Now()
	row := &model.Instruction{
		ID:              newInstructionID(),
		UserID:          userID,
		ClaudeSessionID: sessionID,
		Body:            []byte(body),
		BodyLen:         len([]rune(body)),
		Status:          model.InstructionStatusQueued,
		CreatedVia:      via,
		OnStop:          onStop,
		OnPrompt:        onPrompt,
		ExpiresAt:       s.expiresAt(ctx, userID, now),
		CreatedAt:       now,
	}
	// 指令行与它的 created 事件原子生效（services/userfeed 的协作契约）。
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.store.CreateInstruction(ctx, row); err != nil {
			return err
		}
		_, err := s.feed.Append(ctx, userID, model.UserEventInstructionUpdated, row.ID, instructionPayload(*row))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create instruction: %w", err)
	}
	if ownsTx {
		s.wake(userID, row.ID)
	}
	return row, nil
}

// List 列出属主一个会话的全部指令，按创建顺序（api.md 第 8 节）。读路径
// 顺带把超过有效期的排队指令登记为 expired：过期不需要后台任务。
func (s *Service) List(ctx context.Context, userID, sessionID string) ([]model.Instruction, error) {
	if _, err := s.sessions.GetClaudeSessionByID(ctx, userID, sessionID); err != nil {
		return nil, wrapNotFound(err)
	}
	now := s.clock.Now()
	if _, err := s.store.ExpireOverdueQueued(ctx, userID, sessionID, now); err != nil {
		return nil, fmt.Errorf("failed to expire overdue instructions: %w", err)
	}
	return s.store.ListInstructionsBySession(ctx, userID, sessionID)
}

// Cancel 撤销一条指令（system-design 2.2 的 queued ──▶ cancelled）：
// 未知/非属主 404，已不在排队的 409 conflict，成功后发事件。
func (s *Service) Cancel(ctx context.Context, userID, instructionID string) (*model.Instruction, error) {
	row, err := s.store.GetInstructionByID(ctx, userID, instructionID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	if model.IsInstructionTerminal(row.Status) {
		return nil, ErrNotCancellable
	}
	ok, err := s.store.CancelQueuedByID(ctx, userID, instructionID, s.clock.Now())
	if err != nil {
		return nil, fmt.Errorf("failed to cancel instruction: %w", err)
	}
	if !ok {
		return nil, ErrNotCancellable // 输给并发转换：先到先得
	}
	row.Status = model.InstructionStatusCancelled
	ownsTx := !dbtx.HasTx(ctx)
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		_, err := s.feed.Append(ctx, userID, model.UserEventInstructionUpdated, row.ID, instructionPayload(*row))
		return err
	})
	if err != nil {
		s.log.Warn("failed to append instruction event", "instruction_id", row.ID, "err", err)
	}
	if ownsTx {
		s.wake(userID, row.ID)
	}
	return row, nil
}

// expiresAt 有效期按属主设置（1 到 720 小时，默认 72）；读不到设置按部署
// 默认值兜底。
func (s *Service) expiresAt(ctx context.Context, userID string, now time.Time) time.Time {
	ttl := 0 // 0 走部署默认值
	if s.settings != nil {
		st, err := s.settings.GetSettingsByUserID(ctx, userID)
		if err == nil && st != nil {
			ttl = st.InstructionTTLHours
		}
	}
	return model.InstructionExpiresAt(now, ttl)
}

// wrapNotFound 把仓储的 ErrNotFound 映射成 404（api.md 第 2 节）。
func wrapNotFound(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return err
}

// wake 在写入随本次调用提交时唤醒等待中的长轮询并发布总线事件；
// 加入外层事务时不发布——由提交方在提交后发布（services/userfeed 契约）。
func (s *Service) wake(userID, refID string) {
	if s.bus != nil {
		s.bus.Publish(userID, realtime.Event{Type: realtime.EventInstructionUpdated, RefID: refID})
	}
}
