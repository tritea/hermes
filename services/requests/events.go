// events.go：用户事件流的写入（api.md 第 9 节）。请求的创建与状态变化
// 各写一条 request.created / request.updated：载荷是摘要视图（与
// GET /requests 的列表条目同形，不含加密字段与任何工具输入），长轮询
// 据此增量维护收件箱。写入失败只进日志：一条事件不值得让挂起或决策
// 失败（失败即退回）。
package requests

import (
	"context"
	"errors"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// requestEventPayload 取请求并拼摘要视图载荷：会话与 Token 摘要尽量经
// 视图取（GetRequestViewByID 连带会话行与上报 Token）；行、会话或 Token
// 已不在时按请求行兜底，名字留空——载荷形态不变，前端解析不失败。
func (s *Service) requestEventPayload(ctx context.Context, userID, requestID string) map[string]any {
	view, err := s.store.GetRequestViewByID(ctx, userID, requestID)
	if err == nil {
		return requestEventPayloadOf(view, s.clock.Now())
	}
	if !errors.Is(err, model.ErrNotFound) {
		s.log.Warn("failed to read request view for event", "request_id", requestID, "err", err)
	}
	row, err := s.store.GetRequestByID(ctx, userID, requestID)
	if err != nil {
		s.log.Warn("failed to read request for event", "request_id", requestID, "err", err)
		return nil
	}
	return requestEventPayloadOf(&model.RequestView{Request: *row, SessionID: row.ClaudeSessionID}, s.clock.Now())
}

// appendRequestEvent 写一条请求事件：type 在封闭词汇内（model 校验），
// ref_id 是请求 ID。Feed 未装配时是空操作。
func (s *Service) appendRequestEvent(ctx context.Context, userID string, typ model.UserEventType, requestID string) {
	if s.feed == nil {
		return
	}
	payload := s.requestEventPayload(ctx, userID, requestID)
	if payload == nil {
		return
	}
	if _, err := s.feed.Append(ctx, userID, typ, requestID, payload); err != nil {
		s.log.Warn("failed to append request event", "request_id", requestID, "type", string(typ), "err", err)
	}
}

// requestEventPayloadOf 拼事件载荷：与 transports 的列表条目同形
// （api.md 第 7 节摘要视图），时间一律 RFC3339 UTC。
// session 块与 transports/http 的 requestSummaryView / historyItemView
// 两处各拼一份、必须保持同形（票 02：键集合与取值一致，transports 侧
// 有对应注释互相指向）；黑盒用例在 transports/http 断言键集合一致。
func requestEventPayloadOf(v *model.RequestView, now time.Time) map[string]any {
	req := &v.Request
	var waitUntil any
	if req.WaitUntil != nil {
		waitUntil = req.WaitUntil.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"id":         req.ID,
		"kind":       req.Kind,
		"status":     req.Status,
		"tool_name":  req.ToolName,
		"summary":    req.Summary,
		"created_at": req.CreatedAt.UTC().Format(time.RFC3339),
		"session": map[string]any{
			"id":           v.SessionID,
			"project_name": v.ProjectName,
			"cwd":          v.SessionCWD,
			"state":        v.SessionState,
			"title":        v.SessionTitle,
			"short_key":    v.SessionShortKey,
			"sub_agent":    v.SessionSubAgent,
		},
		// token 块与 REST 摘要视图同形（票 28：purpose 供网页判定远程会话）。
		"token":        map[string]any{"id": req.UserID, "name": v.TokenName, "purpose": v.TokenPurpose},
		"wait_until":   waitUntil,
		"seconds_left": secondsLeftOf(req.WaitUntil, now),
	}
}

// secondsLeftOf 计算等待窗口剩余秒数：wait_until 未过才给正值，其余 0
// （与 transports 的 secondsLeftOf 同一口径）。
func secondsLeftOf(waitUntil *time.Time, now time.Time) int {
	if waitUntil == nil {
		return 0
	}
	left := int(waitUntil.Sub(now) / time.Second)
	if left < 0 {
		return 0
	}
	return left
}
