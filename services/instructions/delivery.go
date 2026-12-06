// delivery.go：三个送达点共用的原子认领。本票接第一个送达点（本地提交
// 提示词附带，ClaimForPromptSubmit）；追问窗口与一轮结束的送达随票 11
// 接入，直接调用 ClaimForDelivery。
package instructions

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// ClaimResult 是一次认领的结果：真正带走的指令、给 Claude 的合并文本，
// 以及顺带登记过期的指令。
type ClaimResult struct {
	// Delivered 是本次带走的指令（已落库为 delivered，按创建顺序）。
	Delivered []model.Instruction
	// Context 是固定说明加正文的合并文本（不超过 10000 字符）；
	// 没有带走任何指令时是空串——调用方回空回应。
	Context string
	// Expired 是这次认领顺带登记过期的指令（超过有效期，带不走）。
	Expired []model.Instruction
}

// ClaimForPromptSubmit 处理本地提交提示词的送达（system-design 3.4）：
// 原子认领属主会话的排队指令（FIFO），合并文本不超过 10000 字符，放不下
// 的留到下次；带走的标为 delivered，delivered_via=prompt_submit，
// delivered_event_id 记这次入口记录的 ID；指令行与事件原子生效，
// 提交后发布总线。没有排队指令时空结果（不拖慢本地提交）。
func (s *Service) ClaimForPromptSubmit(ctx context.Context, userID, sessionID, hookEventID string) (ClaimResult, error) {
	return s.ClaimForDelivery(ctx, userID, sessionID, model.InstructionDeliveredViaPromptSubmit, hookEventID)
}

// ClaimForDelivery 是三个送达点共用的原子认领（票 11 复用）：读队列 →
// 放得下的前缀 → 带条件置为 delivered（第一次失手就停住，FIFO 不重不漏）
// → 指令行的状态转换、过期登记与 instruction.updated 事件在同一事务里
// 生效，提交后发布总线。hookEventID 是消费这些指令的入口记录 ID。
func (s *Service) ClaimForDelivery(ctx context.Context, userID, sessionID string, via, hookEventID string) (ClaimResult, error) {
	now := s.clock.Now()
	res := ClaimResult{}
	// 提交后发布总线由本方法负责（提交方发布，services/userfeed 契约）。
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		// 懒惰过期：超过有效期的排队指令带不走，顺带登记。
		expired, err := s.store.ExpireOverdueQueued(ctx, userID, sessionID, now)
		if err != nil {
			return fmt.Errorf("failed to expire overdue instructions: %w", err)
		}
		res.Expired = expired
		queued, err := s.store.ListQueuedBySession(ctx, userID, sessionID, now)
		if err != nil {
			return fmt.Errorf("failed to list queued instructions: %w", err)
		}
		// 送达时机（ADR-0008）：只认领接受这类事件的指令，其余留给它们自己的
		// 断点。过滤后仍按创建顺序（FIFO）。
		matched := queued[:0]
		for _, row := range queued {
			if row.AcceptsDelivery(via) {
				matched = append(matched, row)
			}
		}
		queued = matched
		if len(queued) == 0 {
			return nil
		}
		bodies := instructionBodies(queued)
		ids := instructionIDs(queued)
		// 放得下的前缀：合并文本不超过 10000 字符（system-design 第 6 节）。
		_, take := model.FrameInstructionDelivery(bodies)
		if take == 0 {
			return nil // 一条也放不下：全部留到下次（创建入口保证不会发生）
		}
		delivered, err := s.store.DeliverQueued(ctx, userID, sessionID, ids[:take], via, hookEventID, now)
		if err != nil {
			return fmt.Errorf("failed to deliver instructions: %w", err)
		}
		if len(delivered) == 0 {
			return nil // 顺序头部被并发送代点带走：按空结果收尾
		}
		// 合并文本以真正带走的行为准（认领可能输给并发，少带走几条）。
		res.Delivered = delivered
		res.Context, _ = model.FrameInstructionDelivery(instructionBodies(delivered))
		for _, row := range delivered {
			if _, err := s.feed.Append(ctx, userID, model.UserEventInstructionUpdated, row.ID, instructionPayload(row)); err != nil {
				return fmt.Errorf("failed to append instruction event: %w", err)
			}
		}
		for _, row := range res.Expired {
			if _, err := s.feed.Append(ctx, userID, model.UserEventInstructionUpdated, row.ID, instructionPayload(row)); err != nil {
				return fmt.Errorf("failed to append instruction event: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return ClaimResult{}, fmt.Errorf("failed to claim instructions for delivery: %w", err)
	}
	if ownsTx {
		for _, row := range res.Delivered {
			s.wake(userID, row.ID)
		}
		for _, row := range res.Expired {
			s.wake(userID, row.ID)
		}
	}
	return res, nil
}

// instructionBodies 取指令行的正文列表（保持顺序）。
func instructionBodies(rows []model.Instruction) []string {
	out := make([]string, 0, len(rows))
	for i := range rows {
		out = append(out, string(rows[i].Body))
	}
	return out
}

// instructionIDs 取指令行的 ID 列表（保持顺序）。
func instructionIDs(rows []model.Instruction) []string {
	out := make([]string, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].ID)
	}
	return out
}

// instructionPayload 拼指令对象载荷：与 REST 列表同一条视图路径（api.md
// 第 8 节形态），REST 与事件流不漂移。
func instructionPayload(in model.Instruction) map[string]any {
	view := model.InstructionViewOf(in)
	raw, err := json.Marshal(view)
	if err != nil {
		// 视图全是可序列化字段，编不出错；真发生了也退回最小载荷。
		return map[string]any{"id": in.ID, "status": in.Status}
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return map[string]any{"id": in.ID, "status": in.Status}
	}
	return payload
}

// newInstructionID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一条指令。
func newInstructionID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
