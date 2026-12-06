// Package instruction 是指令的数据访问（GORM，system-design 1.2）。
// 仓储只提供带属主条件的方法，不提供按主键直取的通用方法（ADR-0006）；
// 接口定义在使用它的 services/instructions 包里。
// 状态转换全部是带条件的 UPDATE：WHERE status='queued'（system-design 2.2
// 只有 queued 能转换出去），影响行数为 0 表示状态已被别人改走——先到先得
// 在数据库层落地；一次送达的认领逐条进行，顺序里第一次失手就停在那里，
// 保持同会话内按创建顺序送达。
// 加密（票 15）：Body 写前经 repository/codec 按记录加密、读后解密
// （表 instructions、字段 body 进 AAD）；解密失败按错误返回，不把密文
// 当明文放行。
package instruction

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// Store 是指令的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db    *gorm.DB
	codec *codec.Codec
}

// NewStore 返回仓储实现。db 与加解密 codec 都由装配层传入；codec 为 nil
// 时拒绝构造——加密列的仓储不允许无密钥写明文。
func NewStore(db *gorm.DB, c *codec.Codec) (*Store, error) {
	if c == nil {
		return nil, errors.New("repository/instruction 需要 codec.Codec：加密列的仓储不允许无密钥构造")
	}
	return &Store{db: db, codec: c}, nil
}

// CreateInstruction 插入一条指令行：Body 先按记录加密，BodyLen 记明文的
// 字符数（rune，§6 的 9000 上限按它计）。正文为空按错误拒绝（列 NOT NULL，
// 空正文也没有意义）。
func (s *Store) CreateInstruction(ctx context.Context, in *model.Instruction) error {
	blob, err := s.codec.SealInstructionsBody(in.UserID, in.ID, in.Body)
	if err != nil {
		return fmt.Errorf("failed to seal instruction body: %w", err)
	}
	if len(blob) == 0 {
		return errors.New("指令正文不能为空")
	}
	row := *in
	row.Body = blob
	row.BodyLen = len([]rune(string(in.Body)))
	// on_stop / on_prompt 带列默认值：GORM 在 Create 时会用默认值顶掉
	// 零值（false），而"只在提交提示词送达"就是 on_stop=false。用 Select
	// 强制写入这两列，尊重调用方给的取值（ADR-0008）。
	if err := dbtx.From(ctx, s.db).Select("*").Create(&row).Error; err != nil {
		return fmt.Errorf("failed to create instruction: %w", err)
	}
	return nil
}

// openBody 解密一行的正文，返回新副本；不改调用方的结构体。
func (s *Store) openBody(row model.Instruction) (model.Instruction, error) {
	body, err := s.codec.OpenInstructionsBody(row.UserID, row.ID, row.Body)
	if err != nil {
		return row, fmt.Errorf("failed to open instruction body: %w", err)
	}
	row.Body = body
	return row, nil
}

// GetInstructionByID 取属主的一条指令；查不到或不属于该用户一律
// model.ErrNotFound（不泄露是否存在，api.md 第 2 节）。Body 读后解密。
func (s *Store) GetInstructionByID(ctx context.Context, userID, instructionID string) (*model.Instruction, error) {
	var row model.Instruction
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, instructionID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("instruction %s 不存在: %w", instructionID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get instruction: %w", err)
	}
	out, err := s.openBody(row)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListInstructionsBySession 取属主一个会话的全部指令，按创建顺序升序
// （api.md 第 8 节的指令列表：排队、送达与失效的都在时间线里）。
// Body 逐条解密。
func (s *Store) ListInstructionsBySession(ctx context.Context, userID, sessionID string) ([]model.Instruction, error) {
	var rows []model.Instruction
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND claude_session_id = ?", userID, sessionID).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list instructions: %w", err)
	}
	return s.openBodies(rows)
}

// ListQueuedBySession 取属主一个会话仍可送达的排队指令：queued 且未超过
// 有效期，按创建顺序升序（system-design 2.2 同一会话内按创建顺序送达）。
// Body 逐条解密。
func (s *Store) ListQueuedBySession(ctx context.Context, userID, sessionID string, now time.Time) ([]model.Instruction, error) {
	var rows []model.Instruction
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND claude_session_id = ? AND status = ? AND expires_at > ?",
			userID, sessionID, model.InstructionStatusQueued, now).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list queued instructions: %w", err)
	}
	return s.openBodies(rows)
}

// CountQueuedBySession 数属主一个会话仍可送达的排队指令条数：
// 会话详情的“排队中的指令数”（api.md 第 8 节）。只数不读正文。
func (s *Store) CountQueuedBySession(ctx context.Context, userID, sessionID string, now time.Time) (int64, error) {
	var count int64
	err := dbtx.From(ctx, s.db).Model(&model.Instruction{}).
		Where("user_id = ? AND claude_session_id = ? AND status = ? AND expires_at > ?",
			userID, sessionID, model.InstructionStatusQueued, now).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("failed to count queued instructions: %w", err)
	}
	return count, nil
}

// openBodies 解密一批行的正文：任一行解不开就整体失败（fail closed）。
func (s *Store) openBodies(rows []model.Instruction) ([]model.Instruction, error) {
	out := make([]model.Instruction, len(rows))
	for i := range rows {
		row, err := s.openBody(rows[i])
		if err != nil {
			return nil, err
		}
		out[i] = row
	}
	return out, nil
}

// DeliverQueued 原子认领一次送达：逐条把 ids 里仍是 queued 的行置为
// delivered 并写送达记录（时间、由哪类事件带走、是哪次入口记录），
// 第一次失手就停在那里——后面就算还有 queued 也不越过（FIFO 不重不漏）。
// 返回真正带走的行（重读，字段以库为准）。
func (s *Store) DeliverQueued(ctx context.Context, userID, sessionID string, ids []string, deliveredVia, deliveredEventID string, at time.Time) ([]model.Instruction, error) {
	var delivered []model.Instruction
	for _, id := range ids {
		result := dbtx.From(ctx, s.db).Model(&model.Instruction{}).
			Where("user_id = ? AND claude_session_id = ? AND id = ? AND status = ?",
				userID, sessionID, id, model.InstructionStatusQueued).
			Updates(map[string]any{
				"status":             model.InstructionStatusDelivered,
				"delivered_at":       at,
				"delivered_via":      deliveredVia,
				"delivered_event_id": deliveredEventID,
			})
		if result.Error != nil {
			return nil, fmt.Errorf("failed to deliver instruction: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			break // 输给另一个送达点或用户撤销：停住，保持顺序
		}
		row, err := s.GetInstructionByID(ctx, userID, id)
		if err != nil {
			return nil, err
		}
		delivered = append(delivered, *row)
	}
	return delivered, nil
}

// ExpireOverdueQueued 把一个会话里超过有效期的排队指令置为 expired
// （system-design 2.2），返回被改走的行。调用方在读路径上顺带调用：
// 过期不需要后台任务，有人看或有人送的时候登记即可。幂等。
func (s *Store) ExpireOverdueQueued(ctx context.Context, userID, sessionID string, now time.Time) ([]model.Instruction, error) {
	var ids []string
	if err := dbtx.From(ctx, s.db).Model(&model.Instruction{}).
		Where("user_id = ? AND claude_session_id = ? AND status = ? AND expires_at <= ?",
			userID, sessionID, model.InstructionStatusQueued, now).
		Pluck("id", &ids).Error; err != nil {
		return nil, fmt.Errorf("failed to find overdue instructions: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if err := dbtx.From(ctx, s.db).Model(&model.Instruction{}).
		Where("user_id = ? AND claude_session_id = ? AND id IN ? AND status = ?",
			userID, sessionID, ids, model.InstructionStatusQueued).
		Update("status", model.InstructionStatusExpired).Error; err != nil {
		return nil, fmt.Errorf("failed to expire instructions: %w", err)
	}
	rows := make([]model.Instruction, 0, len(ids))
	for _, id := range ids {
		row, err := s.GetInstructionByID(ctx, userID, id)
		if err != nil {
			return nil, err
		}
		rows = append(rows, *row)
	}
	return rows, nil
}

// CancelQueuedByID 带条件撤销：WHERE status='queued' 命中才更新，返回是否
// 撤销成功。查不到、非属主或状态已不是 queued 都是 false（服务层先查再撤，
// 用 GetInstructionByID 区分 404 与 409）。
func (s *Store) CancelQueuedByID(ctx context.Context, userID, instructionID string, at time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.Instruction{}).
		Where("user_id = ? AND id = ? AND status = ?", userID, instructionID, model.InstructionStatusQueued).
		Update("status", model.InstructionStatusCancelled)
	if result.Error != nil {
		return false, fmt.Errorf("failed to cancel instruction: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}
