// Package request 是请求的数据访问（GORM，system-design 1.2）。
// 仓储只提供带属主条件的方法，不提供按主键直取的通用方法（ADR-0006）；
// 接口定义在使用它的 services/requests 包里。
// 状态转换全部是带条件的 UPDATE：WHERE status='pending'（或调用方给的
// 起点状态），影响行数为 0 表示状态已被别人改走——先到先得在数据库层
// 落地（system-design 2.1）。
package request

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

// Store 是请求的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。加密列的加解密经 codec.Codec：
// 写前加密、读后解密（architecture.md 第 6 节“加密”）。
type Store struct {
	db    *gorm.DB
	codec *codec.Codec
}

// NewStore 返回仓储实现。db 与加解密 codec 都由装配层传入；codec 为 nil
// 时构造报错——加密不是可选的，没有密钥就不该有能写明文的仓储。
func NewStore(db *gorm.DB, c *codec.Codec) (*Store, error) {
	if c == nil {
		return nil, errors.New("repository/request 需要 codec.Codec：加密列的仓储不允许无密钥构造")
	}
	return &Store{db: db, codec: c}, nil
}

// sealContent 返回一份新行：Content 加密后的副本。不改调用方的结构体
// （不可变原则）：服务层继续用明文，落库的是密文。
func (s *Store) sealContent(req *model.Request) (*model.Request, error) {
	blob, err := s.codec.SealRequestsContent(req.UserID, req.ID, req.Content)
	if err != nil {
		return nil, fmt.Errorf("failed to seal request content: %w", err)
	}
	row := *req
	row.Content = blob
	return &row, nil
}

// CreateRequest 插入一条请求行：Content 先按记录加密。
func (s *Store) CreateRequest(ctx context.Context, req *model.Request) error {
	row, err := s.sealContent(req)
	if err != nil {
		return err
	}
	if err := dbtx.From(ctx, s.db).Create(row).Error; err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	return nil
}

// GetRequestByID 取属主的一条请求；查不到或不属于该用户一律
// model.ErrNotFound（不泄露是否存在，api.md 第 2 节）。加密列读后解密：
// 解密失败按错误返回（fail closed），不把密文当明文放行。
func (s *Store) GetRequestByID(ctx context.Context, userID, requestID string) (*model.Request, error) {
	var row model.Request
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, requestID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("request %s 不存在: %w", requestID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get request: %w", err)
	}
	return s.openRequestRow(&row)
}

// openRequestRow 解密一行请求的三个加密列，返回新副本。
func (s *Store) openRequestRow(row *model.Request) (*model.Request, error) {
	out := *row
	content, err := s.codec.OpenRequestsContent(row.UserID, row.ID, row.Content)
	if err != nil {
		return nil, fmt.Errorf("failed to open request content: %w", err)
	}
	out.Content = content
	message, err := s.codec.OpenRequestDecisionMessage(row.UserID, row.ID, row.DecisionMessage)
	if err != nil {
		return nil, fmt.Errorf("failed to open request decision_message: %w", err)
	}
	out.DecisionMessage = message
	answers, err := s.codec.OpenRequestAnswers(row.UserID, row.ID, row.Answers)
	if err != nil {
		return nil, fmt.Errorf("failed to open request answers: %w", err)
	}
	out.Answers = answers
	return &out, nil
}

// TransitionRequest 带条件的状态转换：WHERE id、user_id 与起点状态全部
// 命中才更新。patch 里非零值的字段写库。返回是否转换成功。
func (s *Store) TransitionRequest(ctx context.Context, userID, requestID, fromStatus string, patch model.RequestPatch) (bool, error) {
	fields := map[string]any{}
	if patch.Status != "" {
		fields["status"] = patch.Status
	}
	if patch.DecidedAt != nil {
		fields["decided_at"] = *patch.DecidedAt
	}
	if patch.DecisionType != "" {
		fields["decision_type"] = patch.DecisionType
	}
	if patch.DecisionVia != "" {
		fields["decision_via"] = patch.DecisionVia
	}
	if patch.DecisionMessage != nil {
		blob, err := s.codec.SealRequestDecisionMessage(userID, requestID, patch.DecisionMessage)
		if err != nil {
			return false, fmt.Errorf("failed to seal decision message: %w", err)
		}
		fields["decision_message"] = blob
	}
	if patch.Answers != nil {
		blob, err := s.codec.SealRequestAnswers(userID, requestID, patch.Answers)
		if err != nil {
			return false, fmt.Errorf("failed to seal answers: %w", err)
		}
		fields["answers"] = blob
	}
	if patch.RespondedAt != nil {
		fields["responded_at"] = *patch.RespondedAt
	}
	if patch.ResponseStatus != "" {
		fields["response_status"] = patch.ResponseStatus
	}
	if len(fields) == 0 {
		return false, fmt.Errorf("空 patch 的状态转换被拒绝")
	}
	result := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND id = ? AND status = ?", userID, requestID, fromStatus).
		Updates(fields)
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to transition request: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// ExpirePendingBySession 把一个会话当前 pending 的请求标记为 toStatus
// （本地先处理的判定：同会话下一个入口事件到达，system-design 2.1），
// 返回被改走的请求 ID——挂起中的调用靠总线事件醒来写空回应。
func (s *Store) ExpirePendingBySession(ctx context.Context, userID, sessionID, toStatus string) ([]string, error) {
	var ids []string
	if err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND claude_session_id = ? AND status = ?", userID, sessionID, model.RequestStatusPending).
		Pluck("id", &ids).Error; err != nil {
		return nil, fmt.Errorf("failed to expire pending requests: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND claude_session_id = ? AND status = ?", userID, sessionID, model.RequestStatusPending).
		Update("status", toStatus).Error; err != nil {
		return nil, fmt.Errorf("failed to expire pending requests: %w", err)
	}
	return ids, nil
}

// AbandonPendingOfUser 把一个属主当前 pending 的请求标记为 abandoned
// （system-design 2.4：停用用户时，该用户正在挂起的调用立即回空回应，
// 对应的请求转入 abandoned），返回被改走的请求 ID——挂起中的调用靠总线
// 事件醒来写空回应。回应状态记 client_gone：等待被砍断，空回应只是让
// Claude Code 不挂死的收尾，与启动路径的 none（没有调用可回应）不同。
func (s *Store) AbandonPendingOfUser(ctx context.Context, userID string, at time.Time) ([]string, error) {
	ids, err := s.pendingIDsOfUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	result := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND status = ?", userID, model.RequestStatusPending).
		Updates(map[string]any{
			"status":          model.RequestStatusAbandoned,
			"responded_at":    at,
			"response_status": model.ResponseStatusClientGone,
		})
	if err := result.Error; err != nil {
		return nil, fmt.Errorf("failed to abandon pending requests of user: %w", err)
	}
	return ids, nil
}

// pendingIDsOfUser 先取属主当前 pending 的请求 ID：转换与取 ID 之间
// 仍可能被决策抢先，唤醒多余的 ID 无害（醒来重读行，终态直接收尾）。
func (s *Store) pendingIDsOfUser(ctx context.Context, userID string) ([]string, error) {
	var ids []string
	if err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND status = ?", userID, model.RequestStatusPending).
		Pluck("id", &ids).Error; err != nil {
		return nil, fmt.Errorf("failed to list pending requests of user: %w", err)
	}
	return ids, nil
}

// AbandonAllPending 把遗留的 pending 请求标记为 abandoned：服务重启后
// 持有它们的调用已不存在（system-design 3.8 第 3 步）。回应记 none。
func (s *Store) AbandonAllPending(ctx context.Context, at time.Time) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("status = ?", model.RequestStatusPending).
		Updates(map[string]any{
			"status":          model.RequestStatusAbandoned,
			"responded_at":    at,
			"response_status": model.ResponseStatusNone,
		})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to abandon pending requests: %w", err)
	}
	return result.RowsAffected, nil
}

// AbandonStalePending 把等待窗口已过去超过 olderThan 的 pending 请求标记为
// abandoned（system-design 2.1：清理任务每分钟检查一次，只把 wait_until
// 已过去超过 2 分钟却仍为 pending 的请求标走——持有它们的调用按自己的
// 等待窗口计时器先到期，这里只是兜底，不会抢在正常到期处理前面）。
// 回应记 none。返回受影响的行数。
func (s *Store) AbandonStalePending(ctx context.Context, at time.Time, olderThan time.Duration) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("status = ? AND wait_until IS NOT NULL AND wait_until < ?",
			model.RequestStatusPending, at.Add(-olderThan)).
		Updates(map[string]any{
			"status":          model.RequestStatusAbandoned,
			"responded_at":    at,
			"response_status": model.ResponseStatusNone,
		})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to abandon stale pending requests: %w", err)
	}
	return result.RowsAffected, nil
}

// GetRequestViewByID 取属主的一条请求视图：请求行加上会话与 Token 摘要
// （api.md 第 7 节详情形态）。任何一段缺失或不属于该用户一律
// model.ErrNotFound。
func (s *Store) GetRequestViewByID(ctx context.Context, userID, requestID string) (*model.RequestView, error) {
	req, err := s.GetRequestByID(ctx, userID, requestID)
	if err != nil {
		return nil, err
	}
	view := &model.RequestView{Request: *req}
	var sess model.ClaudeSession
	err = dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, req.ClaudeSessionID).
		First(&sess).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, fmt.Errorf("request %s 的会话不存在: %w", requestID, model.ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("failed to get request session: %w", err)
	}
	view.SessionID = sess.ID
	view.ProjectName = sess.ProjectName
	view.SessionCWD = sess.CWD
	view.SessionState = sess.State
	// 会话短标识三元组（票 02）用 model 的纯函数派生：与历史列表投影的
	// 派生同一出处，列表、详情与事件载荷三处同形。
	ref := model.SessionRefOf(sess)
	view.SessionTitle = sess.Title
	view.SessionShortKey = ref.ShortKey
	view.SessionSubAgent = ref.SubAgent
	// 上报 Token 经会话行追溯：requests 表不存 api_token_id，
	// 会话的唯一键带它（system-design 1.2）。
	var tok model.APIToken
	err = dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, sess.APITokenID).
		First(&tok).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, fmt.Errorf("request %s 的 Token 不存在: %w", requestID, model.ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("failed to get request token: %w", err)
	}
	view.TokenName = tok.Name
	view.TokenPurpose = tok.Purpose
	return view, nil
}

// ListRequestViewsByUser 分页取属主的请求视图。onlyPending 为 true 时只取
// pending（api.md 第 7 节的 status=pending|all）。返回视图与总数。
func (s *Store) ListRequestViewsByUser(ctx context.Context, userID string, onlyPending bool, page, limit int) ([]model.RequestView, int64, error) {
	query := dbtx.From(ctx, s.db).Model(&model.Request{}).Where("user_id = ?", userID)
	if onlyPending {
		query = query.Where("status = ?", model.RequestStatusPending)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count requests: %w", err)
	}
	var rows []model.Request
	offset := (page - 1) * limit
	if err := query.Order("created_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to list requests: %w", err)
	}
	views := make([]model.RequestView, 0, len(rows))
	for i := range rows {
		view, err := s.GetRequestViewByID(ctx, userID, rows[i].ID)
		if err != nil {
			return nil, 0, err
		}
		views = append(views, *view)
	}
	return views, total, nil
}

// GetRequestNotificationMeta 取属主一条请求的通知源字段（状态、工具名、
// 摘要、上报 Token 名与会话来源，票 07）。请求行不解密；Token 经会话行
// 追溯；现有的 JOIN 已带会话行，多取 project_name / session_key /
// agent_id，短标识经 SessionShortKeyOf 派生。任何一段缺失或不属于该用户
// 一律 model.ErrNotFound。
func (s *Store) GetRequestNotificationMeta(ctx context.Context, userID, requestID string) (*model.RequestNotificationMeta, error) {
	// 平铺的扫描目标：多取的会话列不进 model（短标识由纯函数派生），
	// RiskFlags 与直接扫进 meta 的序列化行为保持一致。
	var row struct {
		Status      string   `gorm:"column:status"`
		ToolName    string   `gorm:"column:tool_name"`
		Summary     string   `gorm:"column:summary"`
		RiskFlags   []string `gorm:"column:risk_flags;serializer:json"`
		TokenID     string   `gorm:"column:token_id"`
		TokenName   string   `gorm:"column:token_name"`
		ProjectName string   `gorm:"column:project_name"`
		SessionKey  string   `gorm:"column:session_key"`
		AgentID     string   `gorm:"column:agent_id"`
	}
	err := dbtx.From(ctx, s.db).
		Table("requests").
		Select("requests.status, requests.tool_name, requests.summary, requests.risk_flags, "+
			"api_tokens.id AS token_id, api_tokens.name AS token_name, "+
			"claude_sessions.project_name AS project_name, "+
			"claude_sessions.session_key AS session_key, claude_sessions.agent_id AS agent_id").
		Joins("JOIN claude_sessions ON claude_sessions.id = requests.claude_session_id").
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id").
		Where("requests.user_id = ? AND requests.id = ?", userID, requestID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("request %s 不存在: %w", requestID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get request notification meta: %w", err)
	}
	return &model.RequestNotificationMeta{
		Status:      row.Status,
		ToolName:    row.ToolName,
		Summary:     row.Summary,
		TokenName:   row.TokenName,
		ProjectName: row.ProjectName,
		ShortKey:    model.SessionShortKeyOf(row.SessionKey, row.AgentID),
		TokenID:     row.TokenID,
		RiskFlags:   row.RiskFlags,
	}, nil
}
