// create.go 是指令建行的公共段与立即送达入口（票 69）：CreateWithDelivery
// （票 11 起的排队建行）与 CreateDeliveredViaInbox（票 69 的收件箱立即送达）
// 共用同一"行 + created 事件原子生效"的写入路径，REST 视图与事件载荷不漂移。
package instructions

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/services"
)

// createRow 把一行指令与它的 created 事件原子落库（services/userfeed 的协作
// 契约）；写入随本次调用提交时唤醒等待中的长轮询并发布总线事件，加入外层
// 事务时不发布——由提交方在提交后发布。
func (s *Service) createRow(ctx context.Context, userID string, row *model.Instruction) error {
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.store.CreateInstruction(ctx, row); err != nil {
			return err
		}
		_, err := s.feed.Append(ctx, userID, model.UserEventInstructionUpdated, row.ID, instructionPayload(*row))
		return err
	})
	if err != nil {
		return err
	}
	if ownsTx {
		s.wake(userID, row.ID)
	}
	return nil
}

// CreateDeliveredViaInbox 立即送达的建行（票 69）：插话经远程助手往返验签且
// 代理回 delivered_via=inbox 时，服务器跳过排队直接以已送达建行——气泡不会
// 先"排队中"再跳"已送达"。行形态：status=delivered、delivered_via=inbox、
// delivered_event_id 为空（没有入口事件）、on_stop=true/on_prompt=false（与
// 插话的排队建行同形，api.md 第 8 节）。校验与会话归属同 CreateWithDelivery；
// 来源固定 web（当前只有插话调用它）。
func (s *Service) CreateDeliveredViaInbox(ctx context.Context, userID, sessionID, body string) (*model.Instruction, error) {
	if issues := model.ValidateInstructionBody(body); len(issues) > 0 {
		return nil, services.ValidationError(issues)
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
		Status:          model.InstructionStatusDelivered,
		CreatedVia:      model.InstructionViaWeb,
		OnStop:          true,
		OnPrompt:        false,
		ExpiresAt:       s.expiresAt(ctx, userID, now),
		DeliveredAt:     &now,
		DeliveredVia:    model.InstructionDeliveredViaInbox,
		CreatedAt:       now,
	}
	if err := s.createRow(ctx, userID, row); err != nil {
		return nil, fmt.Errorf("failed to create instruction: %w", err)
	}
	return row, nil
}
