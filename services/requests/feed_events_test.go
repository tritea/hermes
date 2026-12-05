// feed_events_test.go：用户事件流的写入用例（api.md 第 9 节）。请求的
// 创建与创建后的状态变化各写一条 request.created / request.updated，
// 载荷是摘要视图，长轮询据此增量维护收件箱。
package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/repository/user"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// requestEventsOf 取全部请求类事件，按 seq 升序。
func requestEventsOf(t *testing.T, h *harness) []model.UserEvent {
	t.Helper()
	var rows []model.UserEvent
	require.NoError(t, h.DB.Where("type IN ?", []string{
		string(model.UserEventRequestCreated),
		string(model.UserEventRequestUpdated),
	}).Order("seq ASC").Find(&rows).Error)
	return rows
}

// TestAwaitPermissionAppendsRequestCreated 挂起时写 request.created：
// 载荷是摘要视图（会话与 Token 摘要在内，不含加密字段与工具输入）。
func TestAwaitPermissionAppendsRequestCreated(t *testing.T) {
	h := start(t)
	seedSessionRow(t, h.DB, "sess-1", h.UserID, h.Clock.Now())

	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")

	var evs []model.UserEvent
	require.Eventually(t, func() bool {
		evs = requestEventsOf(t, h)
		return len(evs) >= 1
	}, 2*time.Second, 5*time.Millisecond, "request.created 事件必须出现")

	created := evs[0]
	assert.Equal(t, string(model.UserEventRequestCreated), created.Type)
	assert.Equal(t, req.ID, created.RefID)
	assert.Equal(t, h.UserID, created.UserID)

	p := created.Payload
	assert.Equal(t, req.ID, p["id"])
	assert.Equal(t, model.RequestStatusPending, p["status"])
	assert.Equal(t, "Bash", p["tool_name"])

	sess, ok := p["session"].(map[string]any)
	require.True(t, ok, "session 必须是对象")
	assert.Equal(t, "sess-1", sess["id"])
	assert.Equal(t, "hermes", sess["project_name"])
	assert.Equal(t, "/x/hermes", sess["cwd"])
	assert.Equal(t, "waiting", sess["state"])
	tok, ok := p["token"].(map[string]any)
	require.True(t, ok, "token 必须是对象")
	assert.Equal(t, "工作笔记本", tok["name"])

	_, hasContent := p["content"]
	assert.False(t, hasContent, "事件载荷不放工具输入")
	_, hasRisk := p["risk_flags"]
	assert.False(t, hasRisk, "事件载荷不放风险旗标")

	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	res := <-done
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
	assert.Equal(t, req.ID, res.RequestID)
}

// TestDecisionAppendsRequestUpdated 决策落库后写 request.updated：载荷的
// status 已离开 pending，收件箱据此收走卡片。
func TestDecisionAppendsRequestUpdated(t *testing.T) {
	h := start(t)
	seedSessionRow(t, h.DB, "sess-1", h.UserID, h.Clock.Now())

	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	<-done

	evs := requestEventsOf(t, h)
	require.Len(t, evs, 2, "created 之后必有 updated")
	updated := evs[1]
	assert.Equal(t, string(model.UserEventRequestUpdated), updated.Type)
	assert.Equal(t, req.ID, updated.RefID)
	assert.Equal(t, model.RequestStatusApproved, updated.Payload["status"])
}

// TestHoldExpiryAppendsRequestUpdated 等待窗口到点（假时钟推进）写
// request.updated：卡片按非 pending 收走。
func TestHoldExpiryAppendsRequestUpdated(t *testing.T) {
	h := start(t)
	seedSessionRow(t, h.DB, "sess-1", h.UserID, h.Clock.Now())

	done, _ := h.awaitInBackground("sess-1")
	h.waitForPending(t, "sess-1")
	h.Clock.Advance(300 * time.Second)
	res := <-done
	assert.Equal(t, `{}`, requireAllow(t, res))

	evs := requestEventsOf(t, h)
	require.Len(t, evs, 2, "created 之后必有 updated")
	assert.Equal(t, string(model.UserEventRequestUpdated), evs[1].Type)
	assert.Equal(t, model.RequestStatusExpired, evs[1].Payload["status"])
}

// TestFeedNilIsGraceful 没有装配 Feed 时事件写入跳过：挂起与决策照常
// 工作，不因缺事件流失败（直接构造的 Config 允许 Feed 为 nil）。
func TestFeedNilIsGraceful(t *testing.T) {
	h := start(t)
	svc2 := servicesrequests.New(servicesrequests.Config{
		Clock:    h.Clock,
		Store:    h.Store,
		Settings: user.NewStore(h.DB),
		Bus:      h.Bus,
		Hooks: config.HooksConfig{
			GraceSeconds: 15, WaitSeconds: 300,
			MaxHoldsPerToken: 10, MaxHoldsPerUser: 30, MaxHoldsGlobal: 2000,
		},
	})
	ctx := context.Background()
	done := make(chan servicesrequests.AwaitResult, 1)
	go func() {
		res, err := svc2.AwaitPermission(ctx, servicesrequests.AwaitInput{
			UserID: h.UserID, APITokenID: "tok-nil-feed", ClaudeSessionID: "sess-1",
			Payload: bashPayload("npm test"),
		})
		if err != nil {
			close(done)
			return
		}
		done <- res
	}()
	req := h.waitForPending(t, "sess-1")
	require.Len(t, requestEventsOf(t, h), 0, "Feed 为 nil 不写事件")

	_, err := svc2.ApplyDecision(ctx, h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	<-done
	assert.Len(t, requestEventsOf(t, h), 0, "Feed 为 nil 决策也不写事件")
}
