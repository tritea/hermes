// 事件流的测试缝：直接插行（黑盒断言缝，testing.md 第 2 节）、经生产
// 服务写事件（验证长轮询被唤醒）、GET /events 的请求与回应解析，
// 以及配合假时钟的长轮询等待辅助。
package testkit

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// StreamEventView 是 GET /events 回应里单条事件的黑盒视图（api.md 第 9 节）。
type StreamEventView struct {
	Seq       int64          `json:"seq"`
	Type      string         `json:"type"`
	RefID     string         `json:"ref_id"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
}

// EventsPage 是 GET /events 回应 data 的黑盒视图。
type EventsPage struct {
	Events []StreamEventView `json:"events"`
	Cursor int64             `json:"cursor"`
}

// InsertUserEvent 直接往 user_events 插一行（绕过服务，黑盒断言缝）：
// 序号按该用户当前 MAX(seq)+1 分配，返回落库的行。
func (k *Kit) InsertUserEvent(userID string, typ model.UserEventType, refID string, payload map[string]any) model.UserEvent {
	k.T.Helper()
	ev := model.UserEvent{
		UserID:    userID,
		Type:      string(typ),
		RefID:     refID,
		Payload:   payload,
		CreatedAt: k.Clock.Now(),
	}
	var maxSeq *int64
	require.NoError(k.T, k.DB.Model(&model.UserEvent{}).
		Select("MAX(seq)").
		Where("user_id = ?", userID).
		Scan(&maxSeq).Error)
	ev.Seq = int64(1)
	if maxSeq != nil {
		ev.Seq = *maxSeq + 1
	}
	require.NoError(k.T, k.DB.Create(&ev).Error)
	return ev
}

// AppendUserEvent 经生产服务写一条事件（与生产方同一条业务路径），
// 会唤醒等待中的长轮询。
func (k *Kit) AppendUserEvent(userID string, typ model.UserEventType, refID string, payload map[string]any) model.UserEvent {
	k.T.Helper()
	ev, err := k.UserFeed.Append(context.Background(), userID, typ, refID, payload)
	require.NoError(k.T, err)
	return ev
}

// GetEvents 发 GET /events（wait=0 立即返回）并解析包络里的 data。
// token 为空时用 k.Token。
func (k *Kit) GetEvents(token, query string) (int, Envelope, EventsPage) {
	k.T.Helper()
	path := "/api/v1/events"
	if query != "" {
		path = path + "?" + query
	}
	status, env := k.DoJSON(http.MethodGet, path, token, nil)
	var page EventsPage
	require.NoError(k.T, json.Unmarshal(env.Data, &page), "回应 data 必须是事件页")
	return status, env, page
}

// PollAsync 在后台发一个长轮询（query 形如 "cursor=2&wait=25"），
// 结果写回通道；用例主流程随后用 k.Clock.Advance 驱动超时或断言挂起。
func (k *Kit) PollAsync(query string) <-chan PollResult {
	out := make(chan PollResult, 1)
	go func() {
		status, env := k.DoJSON(http.MethodGet, "/api/v1/events?"+query, k.Token, nil)
		var page EventsPage
		err := json.Unmarshal(env.Data, &page)
		out <- PollResult{Status: status, Page: page, Env: env, ParseErr: err}
	}()
	return out
}

// PollResult 是一次后台长轮询的黑盒结果。
type PollResult struct {
	Status   int
	Page     EventsPage
	Env      Envelope
	ParseErr error
}

// DrainPoll 驱动假时钟直到后台轮询返回：每次推进 1 秒并让出调度，
// 最多推进 40 个整秒（40 > 25 秒上限），确保计时器在注册之后才到期。
func (k *Kit) DrainPoll(res <-chan PollResult) PollResult {
	k.T.Helper()
	for range 40 {
		select {
		case r := <-res:
			return r
		default:
		}
		time.Sleep(20 * time.Millisecond)
		k.Clock.Advance(time.Second)
	}
	k.T.Fatalf("长轮询在推进 40 秒后仍未返回")
	return PollResult{}
}

// OwnerIDByEmail 按邮箱查属主 ID：黑盒用例手里只有 Access Token，
// 插行与断言需要属主 ID。
func (k *Kit) OwnerIDByEmail(email string) string {
	k.T.Helper()
	var row model.User
	require.NoError(k.T, k.DB.Where("email = ?", email).First(&row).Error)
	return row.ID
}
