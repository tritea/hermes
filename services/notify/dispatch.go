// dispatch.go：出站表的分发。一轮取一批 pending 且 not_before 到期的行，
// 逐行判定（渠道开关、宽限期、节流）后按渠道送出并写回结果
// （system-design 3.1 第 4 步、第 4 节通知节流）。
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/webpush"
)

// DispatchResult 是一轮分发的结果：各结局的行数（日志与测试断言用）。
type DispatchResult struct {
	Sent      int
	Failed    int
	Cancelled int
}

// Total 是本轮处理过的行数之和。
func (r DispatchResult) Total() int { return r.Sent + r.Failed + r.Cancelled }

// DispatchOnce 处理一批到期的出站行，返回本轮结果。单行的失败只进日志，
// 不停分发（失败即退回：下一轮还会再来）。
func (s *Service) DispatchOnce(ctx context.Context) (DispatchResult, error) {
	now := s.clock.Now()
	rows, err := s.outbox.ListDue(ctx, now, dispatchBatch)
	if err != nil {
		return DispatchResult{}, fmt.Errorf("failed to list due notifications: %w", err)
	}
	var result DispatchResult
	for i := range rows {
		s.dispatchRow(ctx, rows[i], now, &result)
	}
	if result.Total() > 0 {
		s.log.Info("notification dispatch", "sent", result.Sent,
			"failed", result.Failed, "cancelled", result.Cancelled)
	}
	return result, nil
}

// dispatchRow 处理一行：渠道判定 → 宽限判定 → 节流判定 → 发送。
// 读不到设置或源行的错误不动行：留在 pending 等下一轮（失败即退回）。
func (s *Service) dispatchRow(ctx context.Context, row model.NotificationOutbox, now time.Time, result *DispatchResult) {
	st, err := s.settings.GetSettingsByUserID(ctx, row.UserID)
	if err != nil {
		s.log.Warn("failed to read settings for dispatch", "outbox_id", row.ID, "err", err)
		return
	}
	// 渠道开关只管邮件（ADR-0012）：推送按设备订阅，行的存在就意味着
	// 有一台设备登记过，账号级开关不再参与。
	if row.Channel == model.OutboxChannelEmail && !channelEnabled(st, row.Channel) {
		s.cancel(ctx, row, result, "channel disabled in user settings")
		return
	}
	if !s.channelConfigured(row.Channel) {
		s.cancel(ctx, row, result, "channel not configured on server")
		return
	}
	if row.RefType == model.OutboxRefTypeRequest {
		meta, err := s.requests.GetRequestNotificationMeta(ctx, row.UserID, row.RefID)
		switch {
		case errors.Is(err, model.ErrNotFound):
			s.cancel(ctx, row, result, "request gone")
			return
		case err != nil:
			s.log.Warn("failed to read request for dispatch", "outbox_id", row.ID, "err", err)
			return
		}
		if meta.Status != model.RequestStatusPending {
			s.cancel(ctx, row, result, "request already resolved")
			return
		}
		if s.throttleCheck(ctx, row, now, result, st) {
			return
		}
		// 静默时段（票 P2-03）：高风险写法不受限——真正该把人叫醒的
		// 请求照发；其余取消并写 notification.suppressed。
		if len(meta.RiskFlags) == 0 && quietHoursActive(st, now) {
			s.cancelWithAudit(ctx, row, result, "quiet_hours")
			return
		}
		// 静音来源（票 P2-03）：来源命中的请求只进收件箱。
		if mutedSource(st, meta.TokenID) {
			s.cancelWithAudit(ctx, row, result, "muted_source")
			return
		}
		s.sendRow(ctx, row, meta, now, result)
		return
	}
	if s.throttleCheck(ctx, row, now, result, st) {
		return
	}
	if quietHoursActive(st, now) {
		s.cancelWithAudit(ctx, row, result, "quiet_hours")
		return
	}
	s.sendNoticeRow(ctx, row, now, result)
}

// channelConfigured 报告一个渠道在服务端是否可用。
func (s *Service) channelConfigured(channel string) bool {
	switch channel {
	case model.OutboxChannelEmail:
		return s.mail != nil
	case model.OutboxChannelPush:
		return s.pushEnabled && s.push != nil
	}
	return false
}

// throttleCheck 是节流闸（system-design 第 4 节；上限按用户设置
// notify_hourly_cap，默认 30）：超限的行取消并写审计
// notification.suppressed。返回 true 表示本轮到此为止（行留在 pending
// 或已写终态）。
func (s *Service) throttleCheck(ctx context.Context, row model.NotificationOutbox, now time.Time, result *DispatchResult, st *model.UserSettings) bool {
	cap := hourlyCapOf(st)
	sent, err := s.outbox.CountSentSince(ctx, row.UserID, row.Channel, now.Add(-time.Hour))
	if err != nil {
		s.log.Warn("failed to count sent notifications", "outbox_id", row.ID, "err", err)
		return true
	}
	if sent >= int64(cap) {
		s.cancelWithAudit(ctx, row, result,
			fmt.Sprintf("throttled: %d per user per channel per hour", cap))
		return true
	}
	return false
}

// hourlyCapOf 取用户的通知节流上限：缺省、0（旧设置行或测试假行）或越界
// 时回落到默认 30。写入口已按 10 到 200 校验，这里的回落只防坏数据。
func hourlyCapOf(st *model.UserSettings) int {
	if st == nil || st.NotifyHourlyCap < model.NotifyHourlyCapMin ||
		st.NotifyHourlyCap > model.NotifyHourlyCapMax {
		return model.NotificationThrottlePerHour
	}
	return st.NotifyHourlyCap
}

// sendRow 送出一行请求类通知（邮件或推送），按结果写回终态。
func (s *Service) sendRow(ctx context.Context, row model.NotificationOutbox, meta *model.RequestNotificationMeta, now time.Time, result *DispatchResult) {
	switch row.Channel {
	case model.OutboxChannelEmail:
		s.sendEmail(ctx, row, s.emailContentOf(row, meta), now, result)
	case model.OutboxChannelPush:
		s.sendPush(ctx, row, requestPushPayloadOf(meta.ToolName, meta.TokenName, meta.ProjectName, meta.ShortKey, row.RefID), now, result)
	default:
		s.cancel(ctx, row, result, "unknown channel")
	}
}

// sendNoticeRow 送出一行提醒类通知。
func (s *Service) sendNoticeRow(ctx context.Context, row model.NotificationOutbox, now time.Time, result *DispatchResult) {
	meta, err := s.notices.GetNoticeNotificationMeta(ctx, row.UserID, row.RefID)
	switch {
	case errors.Is(err, model.ErrNotFound):
		s.cancel(ctx, row, result, "notice gone")
		return
	case err != nil:
		s.log.Warn("failed to read notice push meta", "outbox_id", row.ID, "err", err)
		return
	}
	switch row.Channel {
	case model.OutboxChannelEmail:
		s.sendEmail(ctx, row, noticeEmailContentOf(noticeSubjectOf(meta.Kind), meta, row.RefID, s.publicURL), now, result)
	case model.OutboxChannelPush:
		s.sendPush(ctx, row, noticePushPayloadOf(meta, row.RefID), now, result)
	default:
		s.cancel(ctx, row, result, "unknown channel")
	}
}

// noticeSubjectOf 按提醒类型挑邮件主题（票 P2-02）：异常结束与本机确认
// 不再套“一轮工作结束”的主题；未知类型用中性主题（标题在正文里）。
func noticeSubjectOf(kind string) string {
	switch kind {
	case model.NoticeKindTurnFinished:
		return mail.SubjectNoticeFinished
	case model.NoticeKindTurnFailed:
		return mail.SubjectNoticeTurnFailed
	case model.NoticeKindPermissionPromptSeen:
		return mail.SubjectNoticePermissionSeen
	}
	return mail.SubjectNoticeGeneric
}

// emailContent 是一封通知邮件的主题与模板数据。
type emailContent struct {
	Subject string
	Data    any
}

// emailContentOf 拼请求类邮件内容：摘要之外不带任何工具输入；来源行
// “项目 · 短标识”（票 07）缺项时整行不渲染（模板按空值省略）。
func (s *Service) emailContentOf(row model.NotificationOutbox, meta *model.RequestNotificationMeta) emailContent {
	return emailContent{
		Subject: mail.SubjectRequestPending,
		Data: mail.RequestPendingData{
			TokenName: meta.TokenName,
			ToolName:  meta.ToolName,
			Summary:   meta.Summary,
			Source:    sourceLineOf(meta.ProjectName, meta.ShortKey),
			Link:      requestLink(s.publicURL, row.RefID),
		},
	}
}

// noticeEmailContentOf 拼提醒类邮件内容：按类型分派的主题（票 P2-02）、
// 标题、来源行（票 07）与提醒详情链接（票 07：不再落收件箱根路径，
// inboxLink 随之删除）。
func noticeEmailContentOf(subject string, meta *model.NoticeNotificationMeta, noticeID, publicURL string) emailContent {
	return emailContent{
		Subject: subject,
		Data: mail.NoticeFinishedData{
			Title:  meta.Title,
			Source: sourceLineOf(meta.ProjectName, meta.ShortKey),
			Link:   noticeLink(publicURL, noticeID),
		},
	}
}

// requestLink 是请求详情的深链（前端路由 /requests/:id）。
func requestLink(publicURL, requestID string) string {
	return trimSlash(publicURL) + "/requests/" + requestID
}

// noticeLink 是提醒详情的深链（票 07，前端路由 /notices/:id）。
func noticeLink(publicURL, noticeID string) string {
	return trimSlash(publicURL) + "/notices/" + noticeID
}

// trimSlash 去掉结尾的斜杠：public_url 配置带不带斜杠都能拼出合法链接。
func trimSlash(url string) string {
	if len(url) > 0 && url[len(url)-1] == '/' {
		return url[:len(url)-1]
	}
	return url
}

// sendEmail 发一封通知邮件并写回结果。渲染失败按发送失败处理
// （渲染缺字段的邮件绝不发出去）。
func (s *Service) sendEmail(ctx context.Context, row model.NotificationOutbox, content emailContent, now time.Time, result *DispatchResult) {
	user, err := s.users.GetUserByID(ctx, row.UserID)
	if err != nil {
		s.log.Warn("failed to read recipient", "outbox_id", row.ID, "err", err)
		return
	}
	body, err := renderEmailBody(content.Data)
	if err != nil {
		s.fail(ctx, row, err.Error(), now, result)
		return
	}
	err = s.mail.Send(ctx, mail.Message{To: user.Email, Subject: content.Subject, Body: body})
	s.settle(ctx, row, err, now, result)
}

// renderEmailBody 按模板数据的类型渲染正文。
func renderEmailBody(data any) (string, error) {
	switch d := data.(type) {
	case mail.RequestPendingData:
		return mail.RenderRequestPending(d)
	case mail.NoticeFinishedData:
		return mail.RenderNoticeFinished(d)
	default:
		return "", fmt.Errorf("notify: unknown mail template data %T", data)
	}
}

// pushPayload 是浏览器推送的载荷：只有标题、正文与深链（票 07，spec 4.6：
// 只含标题与来源元数据——请求类标题是工具名、正文是“接入 · 项目 · 短标识”；
// 提醒类标题用类型文案、正文同格式；绝没有摘要、命令与最后一条回复）。
type pushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

// requestPushPayloadOf 拼请求类推送载荷：标题是工具名，正文是来源三元组
// “接入 · 项目 · 短标识”（票 07，spec 4.6 拍板 4），深链是请求详情。
func requestPushPayloadOf(toolName, tokenName, projectName, shortKey, requestID string) pushPayload {
	return pushPayload{Title: toolName, Body: joinNonEmptyOf(tokenName, projectName, shortKey), URL: "/requests/" + requestID}
}

// noticePushPayloadOf 拼提醒类推送载荷：标题按类型取固定文案（票 07），
// 正文是同一来源三元组，深链一律直达提醒详情 /notices/{id}——不再依赖
// 会话行拼 /sessions/{id}（票 P2-04 的会话深链随之作废）。
func noticePushPayloadOf(meta *model.NoticeNotificationMeta, noticeID string) pushPayload {
	return pushPayload{
		Title: noticePushTitleOf(meta.Kind, meta.Title),
		Body:  joinNonEmptyOf(meta.TokenName, meta.ProjectName, meta.ShortKey),
		URL:   "/notices/" + noticeID,
	}
}

// noticePushTitleOf 按提醒类型取推送标题的固定文案（spec 4.6）：一轮
// 工作结束、一轮工作异常结束、本机有确认在等（常量在 model）。未知类型
// 退回提醒标题。
func noticePushTitleOf(kind, fallback string) string {
	switch kind {
	case model.NoticeKindTurnFinished:
		return model.NoticeTitleFallback
	case model.NoticeKindTurnFailed:
		return model.NoticeTitleTurnFailed
	case model.NoticeKindPermissionPromptSeen:
		return model.NoticeTitlePermissionPromptSeen
	}
	return fallback
}

// joinNonEmptyOf 用“ · ”连接非空段：缺项省略段，分隔符不打头不打尾
// （spec 4.6）。纯函数。
func joinNonEmptyOf(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " · ")
}

// sourceLineOf 拼邮件“来源”行的内容：“项目 · 短标识”（票 07）；都缺
// 时返回空串，模板整行不渲染。
func sourceLineOf(projectName, shortKey string) string {
	return joinNonEmptyOf(projectName, shortKey)
}

// marshalPushPayload 编码推送载荷：字段是封闭的三键集合，
// 编不出错也要有兜底。
func marshalPushPayload(p pushPayload) ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal push payload: %w", err)
	}
	return raw, nil
}

// sendPush 把载荷发给属主的全部可用订阅并写回结果：任一订阅成功就算
// sent；全部失败按一次失败记（重试时订阅名单重新取）。404/410 的订阅
// 标为禁用（tech-patterns 4.14）。
func (s *Service) sendPush(ctx context.Context, row model.NotificationOutbox, payload pushPayload, now time.Time, result *DispatchResult) {
	subs, err := s.pushSubs.ListActiveSubscriptions(ctx, row.UserID)
	if err != nil {
		s.log.Warn("failed to list push subscriptions", "outbox_id", row.ID, "err", err)
		return
	}
	if len(subs) == 0 {
		s.cancel(ctx, row, result, "no active push subscription")
		return
	}
	raw, err := marshalPushPayload(payload)
	if err != nil {
		s.fail(ctx, row, err.Error(), now, result)
		return
	}
	delivered := false
	for _, sub := range subs {
		err := s.push.Send(ctx, webpush.Subscription{
			Endpoint: sub.Endpoint, P256DH: sub.P256DH, Auth: sub.Auth,
		}, raw)
		if errors.Is(err, webpush.ErrSubscriptionGone) {
			if derr := s.pushSubs.DisableSubscription(ctx, sub.Endpoint, now); derr != nil {
				s.log.Warn("failed to disable push subscription", "endpoint", sub.Endpoint, "err", derr)
			}
			continue
		}
		if err != nil {
			s.log.Warn("failed to send push", "outbox_id", row.ID, "err", err)
			continue
		}
		delivered = true
	}
	if delivered {
		s.markSent(ctx, row, now, result)
		return
	}
	s.fail(ctx, row, "all push subscriptions failed", now, result)
}

// settle 按发送错误写回终态：成功标 sent；失败按尝试次数决定重试还是终态。
func (s *Service) settle(ctx context.Context, row model.NotificationOutbox, err error, now time.Time, result *DispatchResult) {
	if err == nil {
		s.markSent(ctx, row, now, result)
		return
	}
	s.fail(ctx, row, err.Error(), now, result)
}

// markSent 写回 sent 并计数。
func (s *Service) markSent(ctx context.Context, row model.NotificationOutbox, now time.Time, result *DispatchResult) {
	ok, err := s.outbox.MarkSent(ctx, row.ID, now)
	if err != nil {
		s.log.Warn("failed to mark notification sent", "outbox_id", row.ID, "err", err)
		return
	}
	if ok {
		result.Sent++
	}
}

// fail 记一次发送失败：未到尝试上限时行保持 pending（not_before 推到
// 下一次重试时刻，第 n 次失败等 n 分钟），到上限标 failed。
func (s *Service) fail(ctx context.Context, row model.NotificationOutbox, errMsg string, now time.Time, result *DispatchResult) {
	err := s.outbox.MarkSendFailed(ctx, row.ID, errMsg, maxSendAttempts,
		now.Add(time.Duration(row.Attempts+1)*retryBaseDelay))
	if err != nil {
		s.log.Warn("failed to mark notification failed", "outbox_id", row.ID, "err", err)
		return
	}
	if row.Attempts+1 >= maxSendAttempts {
		result.Failed++
	}
}

// cancel 把一行标为取消并计数（渠道关、请求已解决、被节流、源已消失）。
func (s *Service) cancel(ctx context.Context, row model.NotificationOutbox, result *DispatchResult, reason string) {
	ok, err := s.outbox.MarkCancelled(ctx, row.ID, reason)
	if err != nil {
		s.log.Warn("failed to cancel notification", "outbox_id", row.ID, "err", err)
		return
	}
	if ok {
		result.Cancelled++
	}
}

// cancelWithAudit 取消并写一条 notification.suppressed 审计
// （system-design 第 4 节审计动作表）。
func (s *Service) cancelWithAudit(ctx context.Context, row model.NotificationOutbox, result *DispatchResult, reason string) {
	s.cancel(ctx, row, result, reason)
	if s.audit == nil {
		return
	}
	entry := model.AuditEntry{
		ID:         newOutboxID(),
		UserID:     row.UserID,
		Action:     model.AuditNotificationSuppressed,
		TargetType: row.RefType,
		TargetID:   row.RefID,
		Meta: map[string]any{
			"channel": row.Channel,
			"kind":    row.Kind,
			"reason":  reason,
		},
		CreatedAt: s.clock.Now(),
	}
	if err := s.audit.Record(ctx, entry); err != nil {
		s.log.Warn("failed to record suppression audit", "outbox_id", row.ID, "err", err)
	}
}
