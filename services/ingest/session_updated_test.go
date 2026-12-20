// session.updated 用户事件的用例（票 68 审查第 14 条）：会话新建或对外
// 状态/last_event_at 变化时，ingest 发一条 session.updated；Feed 缺省不发。
package ingest_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	hookeventrepo "git.podcode.net/podcode/hermes/repository/hookevent"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// startWithFeed 在 start 的基础上装配 Feed+Bus（session.updated 用例用）。
func startWithFeed(t *testing.T) (*harness, *realtime.Bus) {
	t.Helper()
	h := start(t)
	tx := repository.NewTxRunner(h.DB)
	bus := realtime.NewBus()
	feed := servicesuserfeed.New(servicesuserfeed.Config{
		Clock:  h.Clock,
		Tx:     tx,
		Events: userfeedrepo.NewStore(h.DB),
		Bus:    bus,
	})
	h.Svc = servicesingest.New(servicesingest.Config{
		Clock:    h.Clock,
		Sessions: sessionrepo.NewStore(h.DB),
		Events:   hookeventrepo.NewStore(h.DB),
		Feed:     feed,
		Bus:      bus,
	})
	return h, bus
}

// sessionEvents 取全部 session.updated 事件行（按 seq 升序）。
func sessionEvents(t *testing.T, h *harness) []model.UserEvent {
	t.Helper()
	var rows []model.UserEvent
	require.NoError(t, h.DB.Where("user_id = ? AND type = ?",
		h.Token.UserID, string(model.UserEventSessionUpdated)).
		Order("seq ASC").Find(&rows).Error)
	return rows
}

// TestSessionUpdated_NewSessionFires 新会话的 user-prompt-submit 应产生
// 一条 session.updated 事件（payload 是摘要视图）。
func TestSessionUpdated_NewSessionFires(t *testing.T) {
	h, _ := startWithFeed(t)
	body := `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","cwd":"/x/demo"}`
	_, _, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(body)))
	require.NoError(t, err)

	events := sessionEvents(t, h)
	require.Len(t, events, 1, "新会话应产生一条 session.updated")

	ev := events[0]
	assert.Equal(t, string(model.UserEventSessionUpdated), ev.Type)
	assert.NotEmpty(t, ev.RefID, "ref_id 是会话行 ID")
	assert.NotNil(t, ev.Payload["id"], "payload 带 id")
	assert.NotNil(t, ev.Payload["state"], "payload 带 state")
	assert.Equal(t, "running", ev.Payload["state"], "新建会话 state=running")
	assert.NotNil(t, ev.Payload["session_key"])
	assert.NotNil(t, ev.Payload["created_at"])
}

// TestSessionUpdated_StateAndLastEventTransitions 状态与 last_event_at 变化
// 都触发 session.updated：新建（running）→ 重发同状态（last_event_at 变了
// 也发）→ Stop（running→idle，状态变了也发）。
func TestSessionUpdated_StateAndLastEventTransitions(t *testing.T) {
	h, _ := startWithFeed(t)
	const sid = "s1-upd"

	// 新建：running。
	_, _, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit",
		[]byte(`{"session_id":"`+sid+`","cwd":"/x/demo"}`)))
	require.NoError(t, err)
	events := sessionEvents(t, h)
	require.Len(t, events, 1, "新建发一条")
	assert.Equal(t, "running", events[0].Payload["state"])

	// 重发同状态：running→running，但 last_event_at 变了也发。
	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit",
		[]byte(`{"session_id":"`+sid+`","cwd":"/x/demo"}`)))
	require.NoError(t, err)
	events = sessionEvents(t, h)
	require.Len(t, events, 2, "last_event_at 变了也发")
	assert.Equal(t, "running", events[1].Payload["state"])

	// Stop：running → idle。
	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("stop",
		[]byte(`{"session_id":"`+sid+`","stop_hook_active":false}`)))
	require.NoError(t, err)
	events = sessionEvents(t, h)
	require.Len(t, events, 3, "Stop 改状态发一条")
	assert.Equal(t, "idle", events[2].Payload["state"], "Stop 后 state=idle")
}

// TestSessionUpdated_FeedAbsentNoEvent Feed 缺省（最小装配）不发任何用户事件。
func TestSessionUpdated_FeedAbsentNoEvent(t *testing.T) {
	h := start(t)
	body := `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","cwd":"/x/demo"}`
	_, _, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(body)))
	require.NoError(t, err)

	var n int64
	require.NoError(t, h.DB.Model(&model.UserEvent{}).
		Where("user_id = ?", h.Token.UserID).Count(&n).Error)
	assert.Zero(t, n, "Feed 缺省不发任何用户事件")
}
