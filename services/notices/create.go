// create.go：提醒的创建（system-design 3.3 其它分支、票 P2-02）。
// turn_finished 由 turns 的值守分支创建；turn_failed 与
// permission_prompt_seen 由 ingest 的提醒分支创建。三者共用同一套
// “提醒行 + notice.created 事件 + 通知出站行”的原子创建。
package notices

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// TurnFinishedInput 是创建一轮工作结束提醒的全部输入：标题取项目名
// （没有项目名用固定文案），正文取 Claude 的最后一条回复并截断。
// Session 是登记后的会话行（调用方手里已有，票 03）：notice.created
// 载荷的 session 块从它派生。NotBefore 是通知行的最早发出时刻；nil
// 表示立即（非值守路径）。
type TurnFinishedInput struct {
	UserID               string
	ClaudeSessionID      string
	Session              model.ClaudeSession
	ProjectName          string
	LastAssistantMessage string
	NotBefore            *time.Time
}

// CreateTurnFinished 创建一条 turn_finished 提醒（system-design 3.3）：
// 构造（标题按项目名、正文截断到 4000 字符）→ 提醒行与 notice.created
// 事件原子生效 → 提交后发布总线。纯创建，不做通知分发——出站行随创建
// 同事务写入（票 13 的分发器从这里拿到 notice 的 kind/ref_id）。
func (s *Service) CreateTurnFinished(ctx context.Context, in TurnFinishedInput) (*model.Notice, error) {
	now := s.clock.Now()
	row := model.BuildTurnFinishedNotice(newNoticeID(), in.UserID, in.ClaudeSessionID,
		in.ProjectName, in.LastAssistantMessage, now)
	created, err := s.create(ctx, row, in.Session, in.NotBefore)
	if err != nil {
		return nil, fmt.Errorf("failed to create turn-finished notice: %w", err)
	}
	return created, nil
}

// TurnFailedInput 是创建一轮异常结束提醒的全部输入（票 P2-02）：标题是
// 固定文案，正文取 StopFailure 载荷的 error 与最后一条回复（非空者，
// 超长由构造截断）。Session 是登记后的会话行（票 03）。通知立即发出
// （不做宽限、不做挂起——异常结束不能续做，也就没有等待的意义）。
type TurnFailedInput struct {
	UserID               string
	ClaudeSessionID      string
	Session              model.ClaudeSession
	Error                string
	LastAssistantMessage string
}

// CreateTurnFailed 创建一条 turn_failed 提醒（票 P2-02）：无论值守开关
// 如何都立即提醒——StopFailure 不能续做，不存在“挂起等指令”的分支。
func (s *Service) CreateTurnFailed(ctx context.Context, in TurnFailedInput) (*model.Notice, error) {
	now := s.clock.Now()
	row := model.BuildTurnFailedNotice(newNoticeID(), in.UserID, in.ClaudeSessionID,
		in.Error, in.LastAssistantMessage, now)
	created, err := s.create(ctx, row, in.Session, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create turn-failed notice: %w", err)
	}
	return created, nil
}

// PermissionPromptSeenInput 是创建本机确认提醒的全部输入（票 P2-02）：
// 标题与正文都是固定文案。Session 是登记后的会话行（票 03）。
type PermissionPromptSeenInput struct {
	UserID          string
	ClaudeSessionID string
	Session         model.ClaudeSession
}

// NotifyPermissionPromptSeen 在该会话没有 pending 请求时创建一条
// permission_prompt_seen 提醒并立即入队通知（票 P2-02）；已有 pending
// 请求就是 PermissionRequest 已经接住了这次确认，返回 nil, nil 不重复
// 提醒。去重查询不可用（依赖为 nil）或查询失败都按“没有 pending”处理
// （失败即退回：宁可多一条提醒，不漏一次本机等待）。入队失败让创建
// 失败，与 CreateTurnFinished 同一口径。
func (s *Service) NotifyPermissionPromptSeen(ctx context.Context, in PermissionPromptSeenInput) (*model.Notice, error) {
	if s.pending != nil {
		has, err := s.pending.HasPendingBySession(ctx, in.UserID, in.ClaudeSessionID)
		if err != nil {
			s.log.Warn("failed to check pending requests for permission prompt",
				"session_id", in.ClaudeSessionID, "err", err)
		} else if has {
			return nil, nil // 该会话已有 pending 请求：去重，不重复提醒
		}
	}
	now := s.clock.Now()
	row := model.BuildPermissionPromptSeenNotice(newNoticeID(), in.UserID, in.ClaudeSessionID, now)
	created, err := s.create(ctx, row, in.Session, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create permission-prompt-seen notice: %w", err)
	}
	return created, nil
}

// create 是三种提醒共用的原子创建：提醒行、notice.created 事件与通知
// 出站行同事务生效（services/userfeed 的协作契约），提交后发布总线。
// sess 是登记后的会话行（票 03）：notice.created 载荷的 session 块从它
// 派生；行缺失（ID 为空）时按“只带 id 的空块”处理。notBefore 是通知行
// 的最早发出时刻；nil 表示立即。
func (s *Service) create(ctx context.Context, row model.Notice, sess model.ClaudeSession, notBefore *time.Time) (*model.Notice, error) {
	block := noticeSessionBlockOf(row.ClaudeSessionID, sess)
	// 提醒行、created 事件与通知出站行原子生效；本方法开启事务时提交后
	// 发布总线。入队失败让创建失败：调用方按“降级放行”处理，宁可不提醒
	// 也不留下没有通知的提醒行。
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.store.CreateNotice(ctx, &row); err != nil {
			return err
		}
		if _, err := s.feed.Append(ctx, row.UserID, model.UserEventNoticeCreated, row.ID, noticeSummaryPayload(row, block)); err != nil {
			return err
		}
		if s.notifications != nil {
			at := s.clock.Now()
			if notBefore != nil {
				at = *notBefore
			}
			return s.notifications.EnqueueNoticeNotificationAt(ctx, row.UserID, row.ID, at)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ownsTx && s.bus != nil {
		s.bus.Publish(row.UserID, realtime.Event{Type: realtime.EventNoticeCreated, RefID: row.ID})
	}
	return &row, nil
}

// noticeSessionBlockOf 从登记后的会话行拼 notice.created 载荷的会话块
// （票 03）：行在场时带全部字段（exists=true），行缺失（零值或 ID 为空）
// 时只带会话 ID——块的形态与 REST 条目的 session 块同形。
func noticeSessionBlockOf(sessionID string, sess model.ClaudeSession) model.NoticeSession {
	if strings.TrimSpace(sess.ID) == "" {
		return model.NoticeSessionMissingOf(sessionID)
	}
	return model.NoticeSessionOf(model.SessionRefOf(sess))
}

// noticeSummaryPayload 拼提醒摘要视图载荷：与事件流契约一致（不含加密
// 字段），REST 列表不经过这里。block 与 REST 条目的 session 块同形
// （票 03：列表、详情与事件载荷三处一致）。
func noticeSummaryPayload(n model.Notice, block model.NoticeSession) map[string]any {
	raw, err := json.Marshal(model.NoticeSummaryOf(n, block))
	if err != nil {
		// 视图全是可序列化字段，编不出错；真发生了也退回最小载荷。
		return map[string]any{"id": n.ID, "kind": n.Kind}
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return map[string]any{"id": n.ID, "kind": n.Kind}
	}
	return payload
}

// SecurityAlertInput 是创建一条安全提醒的全部输入（票 24）：没有会话上
// 下文（帧级安全事件），会话块按“只带 id 的空块”处理（ID 为空）。
type SecurityAlertInput struct {
	UserID string
	Kind   string
	Body   string
}

// CreateSecurityAlert 创建一条 security_alert 提醒（票 24）：电脑上的助
// 手拒绝了一次未通过本机签名验证的远程指令/批准。通知立即发出（无宽限
// 无挂起——安全事件必须立刻被看见）。创建失败返回错误，调用方按“尽力
// 而为”记日志降级。
func (s *Service) CreateSecurityAlert(ctx context.Context, in SecurityAlertInput) (*model.Notice, error) {
	row := model.BuildSecurityAlertNotice(newNoticeID(), in.UserID, in.Body, s.clock.Now())
	created, err := s.create(ctx, row, model.ClaudeSession{}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create security alert notice: %w", err)
	}
	return created, nil
}
