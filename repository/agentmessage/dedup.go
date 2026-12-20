// dedup.go 是消息幂等键的去重判定（票 64，spec 决策 72）：带 uuid 的消息
// 按（对话、source_uuid）查已存在的集合，命中即跳过；存量行（还没有任何
// 带 uuid 的消息）只此一次按内容一对一匹配——role、content_type、text 全
// 等且 created_at 相差不超过 LegacyMatchWindow，每条已有行只吸收一条。本
// 文件只做查询与内存匹配；seq 分配与插入仍在 store.go 的 AppendMessages。
package agentmessage

import (
	"context"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// 去重常量（规划 §1.2 的两个定案）。
const (
	// legacyMatchRows 是存量行内容匹配的取样上限：text 记录级加密，SQL 比
	// 不了——取最近 600 行解密后在内存里匹配。
	legacyMatchRows = 600
	// LegacyMatchWindow 是存量行内容匹配的 created_at 容差：实时消息的
	// created_at 是代理处理事件的时钟，记录行的时间是 CLI 写的时间，实测
	// 相差几秒；60 秒覆盖时钟偏差，61 秒即算新条。
	LegacyMatchWindow = 60 * time.Second
)

// splitByUUID 把一批消息按是否带幂等键分成两份（各自保持帧内顺序）。调用
// 方用它判断本帧是否需要跑 uuid 去重。
func splitByUUID(msgs []model.AgentMessage) (withUUID, withoutUUID []model.AgentMessage) {
	for _, m := range msgs {
		if m.SourceUUID == "" {
			withoutUUID = append(withoutUUID, m)
			continue
		}
		withUUID = append(withUUID, m)
	}
	return withUUID, withoutUUID
}

// dedupTargets 收敛 AppendMessages 的去重判定：known 是本帧命中的已存在
// uuid 集合；absorbed 是被存量行内容匹配吸收的下标 → 被吸收的那条已有行的
// ID（调用方要把入站消息的 uuid 记到那一行上，否则之后的同步只按 uuid 判
// 重时会把它当新消息再插一遍）。帧里没有带 uuid 的消息时两个集合都为空。
func (s *Store) dedupTargets(ctx context.Context, userID, claudeSessionID string, msgs []model.AgentMessage, maxSeq int64) (map[string]bool, map[int]string, error) {
	withUUID, _ := splitByUUID(msgs)
	if len(withUUID) == 0 {
		return nil, nil, nil
	}
	uuids := make([]string, 0, len(withUUID))
	for _, m := range withUUID {
		uuids = append(uuids, m.SourceUUID)
	}
	known, err := s.existingUUIDs(ctx, claudeSessionID, uuids)
	if err != nil {
		return nil, nil, err
	}
	// 存量行只此一次：会话还没有任何带 uuid 的消息、但已有消息（maxSeq>0）
	// 时按内容一对一匹配；行上没有消息直接插入；已有 uuid 消息只按 uuid。
	count, err := s.countUUIDRows(ctx, claudeSessionID)
	if err != nil {
		return nil, nil, err
	}
	if count == 0 && maxSeq > 0 {
		absorbed, err := s.legacyMatches(ctx, userID, claudeSessionID, msgs)
		if err != nil {
			return nil, nil, err
		}
		return known, absorbed, nil
	}
	return known, nil, nil
}

// adoptSourceUUID 把入站消息的 uuid 记到被它吸收的那条存量行上（只改还没有
// uuid 的行）。一对一匹配保证同一行不会被两个 uuid 抢，不会撞唯一索引。
func (s *Store) adoptSourceUUID(ctx context.Context, claudeSessionID, rowID, sourceUUID string) error {
	err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Where("id = ? AND claude_session_id = ? AND source_uuid IS NULL", rowID, claudeSessionID).
		Updates(map[string]any{"source_uuid": sourceUUID}).Error
	if err != nil {
		return fmt.Errorf("failed to record agent message source uuid on legacy row: %w", err)
	}
	return nil
}

// existingUUIDs 查（对话、uuid）已在库里的那部分 uuid。
func (s *Store) existingUUIDs(ctx context.Context, claudeSessionID string, uuids []string) (map[string]bool, error) {
	known := make(map[string]bool, len(uuids))
	if len(uuids) == 0 {
		return known, nil
	}
	var found []string
	err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Where("claude_session_id = ? AND source_uuid IN ?", claudeSessionID, uuids).
		Distinct().
		Pluck("source_uuid", &found).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query existing agent message uuids: %w", err)
	}
	for _, u := range found {
		known[u] = true
	}
	return known, nil
}

// countUUIDRows 数会话行上带 uuid 的消息数：0 表示还是存量行形态。
func (s *Store) countUUIDRows(ctx context.Context, claudeSessionID string) (int64, error) {
	var count int64
	err := dbtx.From(ctx, s.db).Model(&model.AgentMessage{}).
		Where("claude_session_id = ? AND source_uuid IS NOT NULL", claudeSessionID).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("failed to count agent message uuids: %w", err)
	}
	return count, nil
}

// legacyMatchRow 是一条参与内容匹配的已有消息（解密后的明文形态）。
type legacyMatchRow struct {
	id          string
	role        string
	contentType string
	text        string
	createdAt   time.Time
	used        bool
}

// legacyMatches 是存量行的一次性内容匹配：取最近 legacyMatchRows 行解密后
// 在内存里逐条对——role、content_type、text 全等且 |Δcreated_at| 不超过
// LegacyMatchWindow 的已有行吸收一条入站消息（一对一：每条已有行只吸收
// 一条）。返回 msgs 里被吸收的下标 → 吸收它的那条已有行的 ID。
func (s *Store) legacyMatches(ctx context.Context, userID, claudeSessionID string, msgs []model.AgentMessage) (map[int]string, error) {
	var rows []model.AgentMessage
	err := dbtx.From(ctx, s.db).
		Where("claude_session_id = ?", claudeSessionID).
		Order("seq DESC").
		Limit(legacyMatchRows).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to sample recent agent messages: %w", err)
	}
	// seq DESC 取的是最近 600 行，翻回文档序再一对一匹配。
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	cands := make([]legacyMatchRow, 0, len(rows))
	for _, row := range rows {
		text, err := s.codec.OpenAgentMessageText(userID, row.ID, row.Text)
		if err != nil {
			return nil, fmt.Errorf("failed to open agent message text for legacy match: %w", err)
		}
		cands = append(cands, legacyMatchRow{
			id: row.ID, role: row.Role, contentType: row.ContentType,
			text: string(text), createdAt: row.CreatedAt,
		})
	}
	absorbed := map[int]string{}
	for i := range msgs {
		m := msgs[i]
		if m.SourceUUID == "" {
			continue // 只匹配带 uuid 的入站消息
		}
		for j := range cands {
			c := &cands[j]
			if c.used || c.role != m.Role || c.contentType != m.ContentType || c.text != string(m.Text) {
				continue
			}
			diff := c.createdAt.Sub(m.CreatedAt)
			if diff < 0 {
				diff = -diff
			}
			if diff > LegacyMatchWindow {
				continue
			}
			c.used = true
			absorbed[i] = c.id
			break
		}
	}
	return absorbed, nil
}
