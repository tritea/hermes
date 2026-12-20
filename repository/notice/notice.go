// Package notice 是提醒的数据访问（GORM，system-design 1.2 notices）。
// 本工单只落加密接缝：Body 写前加密、读后解密（票 15）；提醒的创建、
// 已读等服务能力随票 10、11 扩展。仓储只提供带属主条件的方法（ADR-0006）。
package notice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// Store 是提醒的仓储实现。
type Store struct {
	db    *gorm.DB
	codec *codec.Codec
}

// NewStore 返回仓储实现；codec 为 nil 时拒绝构造（加密列不可无密钥）。
func NewStore(db *gorm.DB, c *codec.Codec) (*Store, error) {
	if c == nil {
		return nil, errors.New("repository/notice 需要 codec.Codec：加密列的仓储不允许无密钥构造")
	}
	return &Store{db: db, codec: c}, nil
}

// CreateNotice 插入一条提醒行：Body 先按记录加密；空正文存 NULL。
func (s *Store) CreateNotice(ctx context.Context, n *model.Notice) error {
	blob, err := s.codec.SealNoticesBody(n.UserID, n.ID, n.Body)
	if err != nil {
		return fmt.Errorf("failed to seal notice body: %w", err)
	}
	row := *n
	row.Body = blob
	if err := dbtx.From(ctx, s.db).Create(&row).Error; err != nil {
		return fmt.Errorf("failed to create notice: %w", err)
	}
	return nil
}

// GetNoticeByID 取属主的一条提醒；查不到或不属于该用户一律
// model.ErrNotFound。Body 读后解密；正文已被到期清理置空的行返回
// Body == nil，元数据照常。
func (s *Store) GetNoticeByID(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	row, err := s.getNoticeRow(ctx, userID, noticeID)
	if err != nil {
		return nil, err
	}
	body, err := s.openBody(*row)
	if err != nil {
		return nil, err
	}
	return &body, nil
}

// getNoticeRow 取属主的一条提醒行（不解密）：Get 与 MarkRead 共用。
func (s *Store) getNoticeRow(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	var row model.Notice
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, noticeID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("notice %s 不存在: %w", noticeID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get notice: %w", err)
	}
	return &row, nil
}

// openBody 解密一行的正文，返回新副本；不改调用方的结构体。正文被置空
// 的行（NULL 或零长度密文，repository/codec 的空值语义）读回 Body == nil。
func (s *Store) openBody(row model.Notice) (model.Notice, error) {
	body, err := s.codec.OpenNoticesBody(row.UserID, row.ID, row.Body)
	if err != nil {
		return row, fmt.Errorf("failed to open notice body: %w", err)
	}
	row.Body = body
	return row, nil
}

// ListNoticesByUser 分页取属主的提醒（api.md 第 7 节）：新的在前，
// 返回属主全部提醒的总数供分页 meta。正文逐条解密。
func (s *Store) ListNoticesByUser(ctx context.Context, userID string, page, limit int) ([]model.Notice, int64, error) {
	var total int64
	if err := dbtx.From(ctx, s.db).Model(&model.Notice{}).
		Where("user_id = ?", userID).
		Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count notices: %w", err)
	}
	var rows []model.Notice
	offset := (page - 1) * limit
	err := dbtx.From(ctx, s.db).
		Where("user_id = ?", userID).
		Order("created_at DESC, id DESC").
		Offset(offset).Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list notices: %w", err)
	}
	out := make([]model.Notice, 0, len(rows))
	for _, row := range rows {
		opened, err := s.openBody(row)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, opened)
	}
	return out, total, nil
}

// MarkNoticeRead 带条件标记已读：read_at 仍为空的行才写（先到先得），
// 返回是否本次写入。查不到、非属主或已读过的行都返回 false；服务层用
// Get 区分 404 与“已读过”（幂等）。
func (s *Store) MarkNoticeRead(ctx context.Context, userID, noticeID string, at time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.Notice{}).
		Where("user_id = ? AND id = ? AND read_at IS NULL", userID, noticeID).
		Update("read_at", at)
	if result.Error != nil {
		return false, fmt.Errorf("failed to mark notice read: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// MarkNoticeHoldEnded 把值守挂起到点的提醒标为“等待已结束”：只写
// hold_ended_at 仍为空的行（先到先得，幂等）。返回是否本次写入。
func (s *Store) MarkNoticeHoldEnded(ctx context.Context, userID, noticeID string, at time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.Notice{}).
		Where("user_id = ? AND id = ? AND hold_ended_at IS NULL", userID, noticeID).
		Update("hold_ended_at", at)
	if result.Error != nil {
		return false, fmt.Errorf("failed to mark notice hold ended: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// GetNoticeRow 取属主的一条提醒行（不解密正文）：已读与挂起结束的
// notice.updated 事件载荷要读行拼摘要视图（票 08），正文不参与。
// 查不到或不属于该用户一律 model.ErrNotFound。
func (s *Store) GetNoticeRow(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	return s.getNoticeRow(ctx, userID, noticeID)
}

// GetActiveHoldBySession 取属主一条会话仍在值守挂起中的最新 turn_finished
// 提醒的 ID（票 67 详情的 hold_notice_id）：kind='turn_finished' 且
// hold_ended_at 为空，最新的在前；没有返回 model.ErrNotFound。属主条件
// 内建（ADR-0006）。只 SELECT id 一列，不读出也不解密正文（调用方只需要
// 提醒 ID，票 67 审查）。
func (s *Store) GetActiveHoldBySession(ctx context.Context, userID, claudeSessionID string) (*model.Notice, error) {
	var row model.Notice
	err := dbtx.From(ctx, s.db).Model(&model.Notice{}).
		Select("id").
		Where("user_id = ? AND claude_session_id = ? AND kind = ? AND hold_ended_at IS NULL",
			userID, claudeSessionID, model.NoticeKindTurnFinished).
		Order("created_at DESC, id DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("active hold notice of session %s 不存在: %w", claudeSessionID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get active hold notice: %w", err)
	}
	return &row, nil
}

// GetNoticeNotificationMeta 取属主一条提醒的通知源字段（标题与类型，
// 邮件主题按类型分派，票 P2-02；票 07 起另带来源：接入名、项目名、
// 短标识与子代理标记经 LEFT JOIN 会话行带出——会话行被到期清理时
// ProjectName/ShortKey/SubAgent 留空，spec 4.6 的缺项省略交给分发器）。
// 查不到或不属于该用户一律 model.ErrNotFound。
func (s *Store) GetNoticeNotificationMeta(ctx context.Context, userID, noticeID string) (*model.NoticeNotificationMeta, error) {
	var row struct {
		Title       string `gorm:"column:title"`
		Kind        string `gorm:"column:kind"`
		SessionID   string `gorm:"column:claude_session_id"`
		TokenName   string `gorm:"column:token_name"`
		ProjectName string `gorm:"column:project_name"`
		SessionKey  string `gorm:"column:session_key"`
		AgentID     string `gorm:"column:agent_id"`
	}
	err := dbtx.From(ctx, s.db).
		Table("notices").
		Select("notices.title, notices.kind, notices.claude_session_id, "+
			"api_tokens.name AS token_name, "+
			"claude_sessions.project_name AS project_name, "+
			"claude_sessions.session_key AS session_key, claude_sessions.agent_id AS agent_id").
		Joins("LEFT JOIN claude_sessions ON claude_sessions.id = notices.claude_session_id").
		Joins("LEFT JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id").
		Where("notices.user_id = ? AND notices.id = ?", userID, noticeID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("notice %s 不存在: %w", noticeID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get notice notification meta: %w", err)
	}
	return &model.NoticeNotificationMeta{
		Title:       row.Title,
		Kind:        row.Kind,
		SessionID:   row.SessionID,
		TokenName:   row.TokenName,
		ProjectName: row.ProjectName,
		ShortKey:    model.SessionShortKeyOf(row.SessionKey, row.AgentID),
		SubAgent:    strings.TrimSpace(row.AgentID) != "",
	}, nil
}
