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
	"strings"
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
//
// 票 64 幂等（spec 决策 72）：只返回真正落库的行。带 uuid 的消息按（对
// 话、uuid）去重——已存在的跳过；会话还是存量行形态（没有任何带 uuid 的
// 消息）时首次按内容一对一匹配（dedup.go），被吸收的把 uuid 记到存量行上。
// 跳过的不占 seq——seq 只在真正插入时分配；(对话, uuid) 唯一索引是并发去
// 重的最后一道闸；撞的是 (对话, seq) 时消息没有落库，返回错误由代理重发。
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
	known, absorbed, err := s.dedupTargets(ctx, userID, claudeSessionID, msgs, maxSeq)
	if err != nil {
		return nil, err
	}
	out := make([]model.AgentMessage, 0, len(msgs))
	for i := range msgs {
		row := msgs[i]
		if row.SourceUUID != "" && known[row.SourceUUID] {
			continue // uuid 已存在：跳过，不占 seq
		}
		if row.SourceUUID != "" && absorbed[i] != "" {
			// 被存量行按内容吸收：把 uuid 记到那一行上，之后的同步按 uuid 就
			// 认得它（不记的话代理重启重传尾部时会把它当新消息再插一遍）。
			if err := s.adoptSourceUUID(ctx, claudeSessionID, absorbed[i], row.SourceUUID); err != nil {
				return nil, err
			}
			continue
		}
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
			if row.SourceUUID != "" && errors.Is(err, gorm.ErrDuplicatedKey) {
				// 撞了唯一索引。可能是 (对话, uuid)——重放或并发去重，按已
				// 存在处理；也可能是 (对话, seq)——同一属主的两条连接并发追
				// 加读到同一个最大序号，这时消息并没有落库，不能当重复跳过。
				// 按 uuid 再查一次分清两者。
				storedNow, qerr := s.existingUUIDs(ctx, claudeSessionID, []string{row.SourceUUID})
				if qerr != nil {
					return nil, qerr
				}
				if storedNow[row.SourceUUID] {
					continue // 已分配的 seq 随失败插入烧掉（序号出现一个缺口），无害。
				}
				return nil, fmt.Errorf("agent message seq conflict, uuid %s not stored: %w", row.SourceUUID, err)
			}
			return nil, fmt.Errorf("failed to create agent message: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}

// MessagePresence 批量报告哪些会话行已有消息（票 64）：认证通过后下发
// session.follow 时按它判定 import_history（行上没有 agent_messages 才置
// true，取代逐行 HasMessages）。属主条件内建（join 会话行），别人的行与
// 不存在的行都不在返回集合里。
func (s *Store) MessagePresence(ctx context.Context, userID string, sessionIDs []string) (map[string]bool, error) {
	presence := make(map[string]bool, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return presence, nil
	}
	var found []string
	err := dbtx.From(ctx, s.db).
		Table("agent_messages").
		Joins("JOIN claude_sessions ON claude_sessions.id = agent_messages.claude_session_id AND claude_sessions.user_id = ?", userID).
		Where("agent_messages.claude_session_id IN ?", sessionIDs).
		Distinct().
		Pluck("agent_messages.claude_session_id", &found).Error
	if err != nil {
		return nil, fmt.Errorf("failed to check agent message presence: %w", err)
	}
	for _, sid := range found {
		presence[sid] = true
	}
	return presence, nil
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

// LastUserMessageText 取属主会话最近一条真实用户文本消息的明文（票 72：
// 对话名 last_prompt 的来源）。只认 role=user、content_type=text；工具结果
// （以 role=user、content_type=text 上传的“工具结果：/工具出错：”摘要）与
// 空白正文不算，视为没有这条并继续按 seq 倒序往前找上一条。属主条件与
// AppendMessages/LastUserMessageAt 相同：会话不存在或非属主按
// model.ErrNotFound；没有用户文本消息返回空串。原文读后解密，规范化由
// 服务层/模型层的 NormalizeLastPrompt 做。
func (s *Store) LastUserMessageText(ctx context.Context, userID, claudeSessionID string) (string, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return "", fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return "", fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var rows []model.AgentMessage
	if err := dbtx.From(ctx, s.db).
		Select("id", "text").
		Where("claude_session_id = ? AND role = ? AND content_type = ?",
			claudeSessionID, model.AgentMessageRoleUser, model.AgentMessageContentTypeText).
		Order("seq DESC").
		Find(&rows).Error; err != nil {
		return "", fmt.Errorf("failed to read user messages: %w", err)
	}
	for _, row := range rows {
		if len(row.Text) == 0 {
			continue
		}
		text, err := s.codec.OpenAgentMessageText(userID, row.ID, row.Text)
		if err != nil {
			return "", fmt.Errorf("failed to open agent message text: %w", err)
		}
		plain := string(text)
		if strings.TrimSpace(plain) == "" || model.IsAgentMessageToolResultText(plain) {
			continue
		}
		return plain, nil
	}
	return "", nil
}

// LastLocalWindowAt 取属主会话最近一条 origin=local_window 消息的创建时刻
// （票 68：“谁在驱动”的推断材料——没有本机行但 60 秒内有本机窗口消息
// 视为电脑上在跑）。属主条件与其他读取方法一致；没有本机窗口消息返回
// (nil, nil)，不是错误。
func (s *Store) LastLocalWindowAt(ctx context.Context, userID, claudeSessionID string) (*time.Time, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", claudeSessionID, userID).
		Count(&exists).Error; err != nil {
		return nil, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", claudeSessionID, model.ErrNotFound)
	}
	var row struct {
		CreatedAt time.Time
	}
	err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Select("created_at").
		Where("claude_session_id = ? AND origin = ?", claudeSessionID, model.AgentMessageOriginLocalWindow).
		Order("created_at DESC, seq DESC").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read last local window message: %w", err)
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
