// Package agentmessage 是代理通道消息的数据访问（GORM，票 01、ADR-0013）。
// 仓储只提供带属主条件的方法，不提供按主键直取的通用方法（ADR-0006）；
// 接口定义在使用它的 services 包里（services/agentserver、services/sessions）。
// text 列按记录加密经 codec.Codec：写前加密、读后解密，空文本按“没有值”
// 处理（与 request.body 同一契约）。时间戳由服务层按业务时钟盖好再进来
// （与本仓库其他域一致），仓储不碰时钟。
package agentmessage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// Store 是代理消息的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db    *gorm.DB
	codec *codec.Codec
}

// NewStore 返回仓储实现。codec 为 nil 时构造报错：加密不是可选的，
// 没有密钥就不该有能写明文的仓储。
func NewStore(db *gorm.DB, c *codec.Codec) (*Store, error) {
	if c == nil {
		return nil, errors.New("repository/agentmessage 需要 codec.Codec：加密列的仓储不允许无密钥构造")
	}
	return &Store{db: db, codec: c}, nil
}

// AppendMessages 把一批消息落到会话上：逐条分配每会话自增的服务端 seq
// （1 起、连续），text 先按记录加密。输入行的 ID、Seq、CreatedAt 为零值时
// 由本方法填充（ID 生成 UUID、seq 接着最大值分配、时间照抄入参行——调用方
// 已按业务时钟盖好）。返回带 seq 的明文副本，不改调用方的切片元素
// （不可变原则）。
//
// 属主条件（ADR-0006）：claude_session_id 必须是 token 属主的会话行——
// 代理不能往别人的会话塞消息，也不给不存在的会话凭空造消息。
//
// WHY 先读 MAX 再逐条插入而不是 INSERT…SELECT：同一 token 的连接在
// services/agentserver 的读循环里单协程串行处理，同会话并发追加只可能
// 来自同一属主的多条连接，量级极小；(claude_session_id, seq) 唯一约束
// 兜底，冲突按错误返回、由代理按 seq 重发。
func (s *Store) AppendMessages(ctx context.Context, userID, claudeSessionID string, msgs []model.AgentMessage) ([]model.AgentMessage, error) {
	if len(msgs) == 0 {
		return nil, nil
	}
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return nil, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var maxSeq int64
	if err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Select("COALESCE(MAX(seq), 0)").
		Where("claude_session_id = ?", claudeSessionID).
		Scan(&maxSeq).Error; err != nil {
		return nil, fmt.Errorf("failed to read max agent message seq: %w", err)
	}
	out := make([]model.AgentMessage, 0, len(msgs))
	for i := range msgs {
		row := msgs[i]
		if row.ID == "" {
			row.ID = newAgentMessageID()
		}
		row.ClaudeSessionID = claudeSessionID
		maxSeq++
		row.Seq = maxSeq
		blob, err := s.codec.SealAgentMessageText(userID, row.ID, row.Text)
		if err != nil {
			return nil, fmt.Errorf("failed to seal agent message text: %w", err)
		}
		stored := row
		stored.Text = blob
		if err := dbtx.From(ctx, s.db).Create(&stored).Error; err != nil {
			return nil, fmt.Errorf("failed to create agent message: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}

// HasMessages 报告属主会话是否已有任何 agent 消息（票 20）：resume 下发
// 路径的 import_history 判定——只在目标行还是“零消息”时让代理回填本机
// transcript 历史，行上有了消息就不再置位（agent 重启重复 resume 不产生
// 重复回填）。属主条件与 AppendMessages 一致（ADR-0006）。
func (s *Store) HasMessages(ctx context.Context, userID, claudeSessionID string) (bool, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return false, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return false, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Where("claude_session_id = ?", claudeSessionID).
		Limit(1).Count(&count).Error; err != nil {
		return false, fmt.Errorf("failed to count agent messages: %w", err)
	}
	return count > 0, nil
}

// LatestAssistantText 取属主会话最后一条 assistant 消息的明文（票 06：
// 一轮结束提醒的正文来源）。属主条件与 AppendMessages/ListMessagesBySession
// 相同：先校验 claude_sessions 归属，不存在或非属主按 model.ErrNotFound。
// 没有消息或没有 assistant 消息都返回空串（提醒正文为空不是错误）；
// 读到后解密。
func (s *Store) LatestAssistantText(ctx context.Context, userID, claudeSessionID string) (string, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return "", fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return "", fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var row model.AgentMessage
	err := dbtx.From(ctx, s.db).
		Where("claude_session_id = ? AND role = ?", claudeSessionID, model.AgentMessageRoleAssistant).
		Order("seq DESC").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to read latest assistant message: %w", err)
	}
	if len(row.Text) == 0 {
		return "", nil
	}
	text, err := s.codec.OpenAgentMessageText(userID, row.ID, row.Text)
	if err != nil {
		return "", fmt.Errorf("failed to open agent message text: %w", err)
	}
	return string(text), nil
}

// LastUserMessageAt 取属主会话最后一条 user 消息的时间（票 14：一轮结束
// 提醒的在场判定——“本轮开始”时间）。属主条件与 AppendMessages/
// LatestAssistantText/ListMessagesBySession 相同：先校验 claude_sessions
// 归属，不存在或非属主按 model.ErrNotFound。没有 user 消息返回 (nil, nil)：
// 调用方按“宁多勿漏”创建提醒（后台触发的会话没有 user 消息也该提醒）。
// 取 seq 最大的一条而不是 created_at 最大：seq 是服务端分配的会话内顺序，
// 比 agent 上报的时间戳更可靠。
func (s *Store) LastUserMessageAt(ctx context.Context, userID, claudeSessionID string) (*time.Time, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return nil, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var row model.AgentMessage
	err := dbtx.From(ctx, s.db).
		Where("claude_session_id = ? AND role = ?", claudeSessionID, model.AgentMessageRoleUser).
		Order("seq DESC").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read last user message: %w", err)
	}
	at := row.CreatedAt
	return &at, nil
}

// ListMessagesBySession 分页取属主会话的消息：按 seq 升序，after 是调用方
// 已有的最大 seq（增量拉取），limit 之外多取一条只用来算 has_more，
// 返回的切片已裁剪。text 读后解密；会话不存在或不属于该用户按
// model.ErrNotFound 返回（服务层包成 404，不泄露存在性）。
func (s *Store) ListMessagesBySession(ctx context.Context, userID, claudeSessionID string, after int64, limit int) ([]model.AgentMessage, bool, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return nil, false, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return nil, false, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	if limit < 0 {
		limit = 0
	}
	rows := make([]model.AgentMessage, 0, limit+1)
	if err := dbtx.From(ctx, s.db).
		Where("claude_session_id = ? AND seq > ?", claudeSessionID, after).
		Order("seq ASC").
		Limit(limit + 1).
		Find(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("failed to list agent messages: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]model.AgentMessage, 0, len(rows))
	for _, row := range rows {
		text, err := s.codec.OpenAgentMessageText(userID, row.ID, row.Text)
		if err != nil {
			return nil, false, fmt.Errorf("failed to open agent message text: %w", err)
		}
		row.Text = text
		out = append(out, row)
	}
	return out, hasMore, nil
}

// newAgentMessageID 生成消息行的 UUID 主键。
func newAgentMessageID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
