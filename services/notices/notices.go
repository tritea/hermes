// Package notices 是提醒域的业务（architecture.md 第 4 节方向表里的 notify）：
// 提醒的创建、列表与已读标记。turn_finished 的创建由 services/turns 在
// §3.3 的提醒分支调用；turn_failed 与 permission_prompt_seen 由
// services/ingest 的提醒分支调用（票 P2-02）；列表与已读服务
// transports/http 的通知接口（api.md 第 7 节）。
//
// 依赖：model、pkg（含 pkg/realtime 总线）、services/userfeed（事件流写入）。
// 仓储接口在本包导出，由 repository/notice 实现；本包不接触 *gorm.DB。
package notices

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// NoticeStore 是提醒的仓储能力，由 repository/notice.Store 实现。
// 全部方法带属主条件（ADR-0006）。
type NoticeStore interface {
	CreateNotice(ctx context.Context, n *model.Notice) error
	GetNoticeByID(ctx context.Context, userID, noticeID string) (*model.Notice, error)
	// GetNoticeRow 读一行提醒但不解密正文（票 08）：notice.updated 事件
	// 的摘要载荷需要行上的元数据，正文不参与。
	GetNoticeRow(ctx context.Context, userID, noticeID string) (*model.Notice, error)
	ListNoticesByUser(ctx context.Context, userID string, page, limit int) ([]model.Notice, int64, error)
	MarkNoticeRead(ctx context.Context, userID, noticeID string, at time.Time) (bool, error)
	MarkNoticeHoldEnded(ctx context.Context, userID, noticeID string, at time.Time) (bool, error)
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// NotificationEnqueuer 是通知出站表的入队与取消能力（票 13、票 02）：
// 提醒创建时与提醒行同事务写出站行（not_before 由调用方决定，值守模式
// 下是宽限或挂起结束时刻）；指令续做或对端断开时取消还没发出的行。
// 由 services/notify.Service 实现。
type NotificationEnqueuer interface {
	EnqueueNoticeNotificationAt(ctx context.Context, userID, noticeID string, notBefore time.Time) error
	CancelNoticeNotification(ctx context.Context, userID, noticeID, reason string) error
}

// PendingRequestReader 报告一个会话是否还有 pending 的请求（票 P2-02）：
// permission_prompt 提醒创建前先查一次，该会话已有 pending 请求就不重复
// 提醒。由 repository/pendingrequest.Store 实现。
type PendingRequestReader interface {
	HasPendingBySession(ctx context.Context, userID, sessionID string) (bool, error)
}

// SessionRefReader 批量读属主的会话标识摘要（票 03）：列表与详情按页拼
// session 块用——一次 IN 查询，属主条件在仓储（ADR-0006）。由
// repository/session.Store 实现；nil 时（部分测试省装配）列表与详情的
// session 块按“会话行不在”的空块处理。
type SessionRefReader interface {
	GetSessionRefsByIDs(ctx context.Context, userID string, ids []string) (map[string]model.SessionRef, error)
}

// Config 是构造参数。Clock、Tx、Store、Feed 必填；Bus、Notifications、
// Pending 与 Sessions 允许为 nil（不往总线发布 / 不写出站行 / 去重按
// 没有 pending 处理 / session 块按空块处理——测试可省）。
type Config struct {
	Clock         clock.Clock
	Tx            Transactor
	Store         NoticeStore
	Feed          FeedAppender
	Bus           *realtime.Bus
	Notifications NotificationEnqueuer
	Pending       PendingRequestReader
	Sessions      SessionRefReader
	Log           *slog.Logger
}

// Service 是提醒域服务。
type Service struct {
	clock         clock.Clock
	tx            Transactor
	store         NoticeStore
	feed          FeedAppender
	bus           *realtime.Bus
	notifications NotificationEnqueuer
	pending       PendingRequestReader
	sessions      SessionRefReader
	log           *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:         cfg.Clock,
		tx:            cfg.Tx,
		store:         cfg.Store,
		feed:          cfg.Feed,
		bus:           cfg.Bus,
		notifications: cfg.Notifications,
		pending:       cfg.Pending,
		sessions:      cfg.Sessions,
		log:           cfg.Log,
	}
}

// newNoticeID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一条提醒。
func newNoticeID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// wrapNotFound 把仓储的 ErrNotFound 映射成 404（api.md 第 2 节）：
// 查不到、非属主一律 404，不泄露是否存在（ADR-0005）。
func wrapNotFound(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return err
}

// EndHold 结束一次值守挂起（ADR-0011）：用户从收件箱点“结束”时调用。
// 只接受一轮工作结束的提醒；把结束信号发到总线唤醒挂起循环（回空回应，
// Claude 停止本轮），并把提醒标为等待已结束（幂等）。总线不可用时只标
// 提醒——挂起循环会等到超时，不会误以为指令继续。
func (s *Service) EndHold(ctx context.Context, userID, noticeID string) error {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return wrapNotFound(err)
	}
	if row.Kind != model.NoticeKindTurnFinished {
		return services.NewError(409, model.CodeConflict, "只有一轮工作结束的提醒可以结束等待")
	}
	if s.bus != nil {
		s.bus.Publish(userID, realtime.Event{Type: realtime.EventStopHoldEnded, RefID: noticeID})
	}
	return s.MarkHoldEnded(ctx, userID, noticeID)
}

// noticesDefaultLimit 是分页参数缺省时的每页条数（传输层也有自己的
// 默认与上限，这里是服务层的兜底）。
const noticesDefaultLimit = 20

// List 分页取属主的提醒（api.md 第 7 节）：新的在前。每条带会话摘要块
// （票 03）：整页的会话行用一条 IN 查询批量取（属主条件在仓储，
// ADR-0006）；批量读失败只进日志并按空块降级——列表不为一次富化查询
// 整页 500（spec 4.5：接口照常 200）。
func (s *Service) List(ctx context.Context, userID string, page, limit int) ([]model.NoticeView, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = noticesDefaultLimit
	}
	rows, total, err := s.store.ListNoticesByUser(ctx, userID, page, limit)
	if err != nil {
		return nil, 0, err
	}
	return s.withSessionBlocks(ctx, userID, rows), total, nil
}

// Get 取属主的一条提醒（票 01，api.md 第 7 节）：详情接口的单条读取，
// 正文已解密，带会话摘要块（票 03，与列表条目同形）。查不到或不属主
// 一律 404，不泄露是否存在（ADR-0006）。
func (s *Service) Get(ctx context.Context, userID, noticeID string) (*model.NoticeView, error) {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	views := s.withSessionBlocks(ctx, userID, []model.Notice{*row})
	return &views[0], nil
}

// withSessionBlocks 给一批提醒拼会话摘要块（票 03）：先收集去重后的
// 会话行 ID，一条 IN 查询批量取（ nil 依赖或查询失败都按空块降级——
// 会话行被到期清理时块里只带 id，列表与详情都不得 500，spec 第 9 节）。
func (s *Service) withSessionBlocks(ctx context.Context, userID string, rows []model.Notice) []model.NoticeView {
	ids := make([]string, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		id := rows[i].ClaudeSessionID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	refs := map[string]model.SessionRef{}
	if len(ids) > 0 && s.sessions != nil {
		found, err := s.sessions.GetSessionRefsByIDs(ctx, userID, ids)
		if err != nil {
			// 失败即退回：块按“会话行不在”处理，一次富化查询不拖垮列表。
			s.log.Warn("failed to read session refs for notices",
				"user_id", userID, "sessions", len(ids), "err", err)
		} else {
			refs = found
		}
	}
	views := make([]model.NoticeView, 0, len(rows))
	for i := range rows {
		ref, ok := refs[rows[i].ClaudeSessionID]
		sess := model.NoticeSessionMissingOf(rows[i].ClaudeSessionID)
		if ok {
			sess = model.NoticeSessionOf(ref)
		}
		views = append(views, model.NoticeView{Notice: rows[i], Session: sess})
	}
	return views
}

// MarkRead 标记属主的一条提醒已读（api.md 第 7 节）：幂等——已经读过的
// 再标一次仍成功；未知或非属主 404，不泄露是否存在。写入成功（首标）
// 追加一条 notice.updated（票 08，spec 4.7）；重复标记不发。
func (s *Service) MarkRead(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	now := s.clock.Now()
	ok, err := s.store.MarkNoticeRead(ctx, userID, noticeID, now)
	if err != nil {
		return nil, fmt.Errorf("failed to mark notice read: %w", err)
	}
	if ok {
		row.ReadAt = ptrOf(now)
		s.appendUpdatedEvent(ctx, userID, *row)
	}
	return row, nil
}

// MarkHoldEnded 把一条提醒标为“等待已结束”（ADR-0007、票 02）：值守
// 挂起的四条收尾路径（到点、指令续做、对端断开、用户点结束）都经这里。
// 标记是幂等的——已经标过的行不再改写。写入成功（首标）追加一条
// notice.updated（票 08，spec 4.7）；重复标记不发。查不到、非属主或
// 已标记都不报错（收尾路径不能让一次上报失败）。
func (s *Service) MarkHoldEnded(ctx context.Context, userID, noticeID string) error {
	at := s.clock.Now()
	ok, err := s.store.MarkNoticeHoldEnded(ctx, userID, noticeID, at)
	if err != nil {
		return fmt.Errorf("failed to mark notice hold ended: %w", err)
	}
	if !ok {
		s.log.Debug("notice hold-ended marker missed", "notice_id", noticeID)
		return nil
	}
	row, err := s.store.GetNoticeRow(ctx, userID, noticeID)
	if err != nil {
		// 事件失败只进日志：标记已生效，不能让它回滚或上抛（spec 第 9 节）。
		s.log.Warn("failed to read notice for updated event", "notice_id", noticeID, "err", err)
		return nil
	}
	row.HoldEndedAt = ptrOf(at)
	s.appendUpdatedEvent(ctx, userID, *row)
	return nil
}

// appendUpdatedEvent 在标记成功后追加一条 notice.updated（票 08，spec 4.7）：
// 载荷与 notice.created 同形的摘要视图（带 session 块与当前 read_at /
// hold_ended_at，不含正文）。session 块经票 03 的 SessionRefReader，取不到
// （依赖为 nil、查询失败或行已被清理）按只带 id 的空块降级。事件写失败
// 只进日志，不影响标记本身（spec 第 9 节）；Append 自开事务时提交后自动
// 唤醒长轮询并发布总线（services/userfeed 的协作契约，与 notice.created
// 的提交方发布同款）。
func (s *Service) appendUpdatedEvent(ctx context.Context, userID string, row model.Notice) {
	if s.feed == nil {
		return
	}
	block := model.NoticeSessionMissingOf(row.ClaudeSessionID)
	if s.sessions != nil && row.ClaudeSessionID != "" {
		refs, err := s.sessions.GetSessionRefsByIDs(ctx, userID, []string{row.ClaudeSessionID})
		if err != nil {
			// 失败即退回：块按“会话行不在”处理，一条事件不拖垮标记路径。
			s.log.Warn("failed to read session ref for notice updated event",
				"notice_id", row.ID, "err", err)
		} else if ref, ok := refs[row.ClaudeSessionID]; ok {
			block = model.NoticeSessionOf(ref)
		}
	}
	if _, err := s.feed.Append(ctx, userID, model.UserEventNoticeUpdated, row.ID, noticeSummaryPayload(row, block)); err != nil {
		s.log.Warn("failed to append notice updated event", "notice_id", row.ID, "err", err)
	}
}

// CancelNotification 取消一条提醒还没发出的通知（票 02）：指令续做或
// 对端断开时调用。通知域不可用（nil）时无事可做；取消失败只返回错误，
// 由调用方决定是否进日志。
func (s *Service) CancelNotification(ctx context.Context, userID, noticeID, reason string) error {
	if s.notifications == nil {
		return nil
	}
	if err := s.notifications.CancelNoticeNotification(ctx, userID, noticeID, reason); err != nil {
		return fmt.Errorf("failed to cancel notice notification: %w", err)
	}
	return nil
}

// ptrOf 构造时间指针的小帮手。
func ptrOf(t time.Time) *time.Time { return &t }
