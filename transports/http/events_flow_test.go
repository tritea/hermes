// 事件流接口的黑盒用例：真实路由、真实装配、临时库、假时钟。
// 覆盖 api.md 第 9 节的契约：鉴权、参数校验、增量与游标、超时回原游标、
// wait 上限 25 秒、每用户 3 个并发上限、新事件立即唤醒（双检）。
package http_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// startEvents 起一个黑盒用例：登录用户 + 属主 ID。
func startEvents(t *testing.T) (*testkit.Kit, string, string) {
	k := testkit.New(t)
	const email = "events@example.com"
	token := k.NewUser(email, "pw-12345678")
	return k, token, k.OwnerIDByEmail(email)
}

// withQuery 拼查询串。
func withQuery(cursor int64, wait string) string {
	q := "cursor=" + strconv.FormatInt(cursor, 10)
	if wait != "" {
		q += "&wait=" + wait
	}
	return q
}

// TestEvents_RequiresAccess_UnlessOwner: 没有凭证 401；hermes_ 凭证 403。
func TestEvents_RequiresAuth(t *testing.T) {
	k, _, _ := startEvents(t)

	status, env, _ := k.GetEvents("", "cursor=0&wait=0")
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "unauthorized", env.Error.Code)

	status, env, _ = k.GetEvents("hermes_notatoken", "cursor=0&wait=0")
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "forbidden", env.Error.Code)
}

// TestEvents_RejectsInvalidParams: cursor 与 wait 不合法回 400，
// details 列出字段（api.md 第 2 节 validation_failed）。
func TestEvents_RejectsInvalidParams(t *testing.T) {
	k, token, _ := startEvents(t)

	for _, tc := range []struct {
		name  string
		query string
		field string
	}{
		{"cursor_not_integer", "cursor=abc", "cursor"},
		{"cursor_negative", "cursor=-1", "cursor"},
		{"wait_not_integer", "cursor=0&wait=soon", "wait"},
		{"wait_negative", "cursor=0&wait=-2", "wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, env, _ := k.GetEvents(token, tc.query)
			require.Equal(t, http.StatusBadRequest, status)
			require.NotNil(t, env.Error)
			assert.Equal(t, "validation_failed", env.Error.Code)
			require.Len(t, env.Error.Details, 1)
			assert.Equal(t, tc.field, env.Error.Details[0].Field)
		})
	}
}

// TestEvents_ReturnsIncrementalEventsInOrder: 带游标查询返回增量，
// 按 seq 升序，cursor 前进到最后一条；断线续传拿到剩余全部。
func TestEvents_ReturnsIncrementalEventsInOrder(t *testing.T) {
	k, token, owner := startEvents(t)
	for range 5 {
		k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", map[string]any{"kind": "permission"})
	}

	// 首次全量；payload 原样回传（摘要视图，无敏感内容）。
	status, _, page := k.GetEvents(token, "cursor=0&wait=0")
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page.Events, 5)
	for i, ev := range page.Events {
		assert.Equal(t, int64(i+1), ev.Seq)
		assert.Equal(t, "request.created", ev.Type)
		assert.Equal(t, map[string]any{"kind": "permission"}, ev.Payload)
	}
	assert.Equal(t, int64(5), page.Cursor)

	// 断线续传：从中间游标继续拿到剩余全部。
	status, _, page = k.GetEvents(token, "cursor=2&wait=0")
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page.Events, 3)
	assert.Equal(t, []int64{3, 4, 5}, []int64{page.Events[0].Seq, page.Events[1].Seq, page.Events[2].Seq})
	assert.Equal(t, int64(5), page.Cursor)

	// 已追平：空列表 + 原游标。
	status, _, page = k.GetEvents(token, "cursor=5&wait=0")
	require.Equal(t, http.StatusOK, status)
	assert.Empty(t, page.Events)
	assert.Equal(t, int64(5), page.Cursor)

	// 属主隔离：别的用户看不到这些事件。
	other := k.NewUser("other-events@example.com", "pw-12345678")
	status, _, page = k.GetEvents(other, "cursor=0&wait=0")
	require.Equal(t, http.StatusOK, status)
	assert.Empty(t, page.Events)
	assert.Equal(t, int64(0), page.Cursor)
}

// TestEvents_TimesOutWithOriginalCursor: 没有新事件时挂到超时，返回空
// 列表和原游标（api.md 第 9 节）。
func TestEvents_TimesOutWithOriginalCursor(t *testing.T) {
	k, _, owner := startEvents(t)
	k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", nil)
	res := k.PollAsync("cursor=1")
	// 假时钟未推进时必须还挂着；这里只用真实时间确认它没有立即返回。
	select {
	case r := <-res:
		t.Fatalf("未推进时钟时轮询就返回了: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}
	r := k.DrainPoll(res)
	require.Equal(t, http.StatusOK, r.Status)
	assert.Empty(t, r.Page.Events)
	assert.Equal(t, int64(1), r.Page.Cursor)
}

// TestEvents_ClampsWaitToUpperBound: wait 超过 25 秒时收敛到 25 秒：
// 推进 24 秒仍未返回，26 秒必返回（api.md 第 9 节）。
func TestEvents_ClampsWaitToUpperBound(t *testing.T) {
	k, _, owner := startEvents(t)
	k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", nil)
	res := k.PollAsync("cursor=1&wait=60")
	for i := range 24 {
		select {
		case r := <-res:
			t.Fatalf("第 %d 秒就返回了，wait=60 没有收敛到 25 秒: %+v", i+1, r)
		case <-time.After(20 * time.Millisecond):
		}
		k.Clock.Advance(time.Second)
	}
	select {
	case r := <-res:
		t.Fatalf("第 24 秒就返回了: %+v", r)
	case <-time.After(20 * time.Millisecond):
	}
	k.Clock.Advance(time.Second)
	k.Clock.Advance(time.Second)
	select {
	case r := <-res:
		require.Equal(t, http.StatusOK, r.Status)
		assert.Empty(t, r.Page.Events)
		assert.Equal(t, int64(1), r.Page.Cursor)
	case <-time.After(time.Second):
		t.Fatal("推进到 26 秒后仍未返回")
	}
}

// TestEvents_FourthConcurrentPollReturnsImmediately: 并发超过 3 个时，
// 多出的长轮询立即返回空列表和原游标，恰好 3 个挂起（api.md 第 9 节）。
// 六个并发一起发起：到达顺序无关紧要，静止后必然是 3 个挂起、3 个
// 立即被闸门拒回——不靠睡眠猜“前三个已挂进闸门”（负载下会抖）。
func TestEvents_FourthConcurrentPollReturnsImmediately(t *testing.T) {
	k, _, owner := startEvents(t)
	k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", nil)

	const total = 6
	type poll struct {
		res       <-chan testkit.PollResult
		done      bool
		immediate testkit.PollResult
	}
	polls := make([]poll, total)
	for i := range polls {
		polls[i] = poll{res: k.PollAsync("cursor=1&wait=25")}
	}
	// 假时钟不推进，挂起的轮询不可能完成；等到的返回必然是闸门拒绝。
	// 静止状态恰好 3 返回 / 3 挂起。
	require.Eventually(t, func() bool {
		var hanging int
		for i := range polls {
			if polls[i].done {
				continue
			}
			select {
			case r := <-polls[i].res:
				polls[i].done = true
				polls[i].immediate = r
			default:
				hanging++
			}
		}
		return hanging == MaxPollsPerUserTest
	}, 5*time.Second, 10*time.Millisecond, "静止后必须恰好 3 个挂起、3 个立即返回")

	// 立即返回的都是 200、空列表、原游标（闸门拒绝路径）。
	for i := range polls {
		if !polls[i].done {
			continue
		}
		r := polls[i].immediate
		require.Equal(t, http.StatusOK, r.Status)
		assert.Empty(t, r.Page.Events)
		assert.Equal(t, int64(1), r.Page.Cursor)
	}

	// 挂起的 3 个在等待窗口内被假时钟带走，同样是空列表与原游标。
	for i := range polls {
		if polls[i].done {
			continue
		}
		drained := k.DrainPoll(polls[i].res)
		require.Equal(t, http.StatusOK, drained.Status)
		assert.Empty(t, drained.Page.Events)
		assert.Equal(t, int64(1), drained.Page.Cursor)
	}
}

// MaxPollsPerUserTest 与 transports/http 的并发上限一致（api.md 第 9 节）；
// 黑盒用例不 import 传输层内部常量，这里固定契约值。
const MaxPollsPerUserTest = 3

// TestEvents_NewEventWakesWaitingPoll: 新事件写入提交后立即唤醒等待中的
// 轮询（双检防漏，tech-patterns 4.11），不需要等超时。
func TestEvents_NewEventWakesWaitingPoll(t *testing.T) {
	k, _, owner := startEvents(t)
	k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", nil)

	res := k.PollAsync("cursor=1&wait=25")
	time.Sleep(150 * time.Millisecond) // 让轮询真正挂进等待
	k.AppendUserEvent(owner, model.UserEventRequestUpdated, "req-1", map[string]any{"status": "pending"})

	select {
	case r := <-res:
		require.Equal(t, http.StatusOK, r.Status)
		require.Len(t, r.Page.Events, 1)
		assert.Equal(t, int64(2), r.Page.Events[0].Seq)
		assert.Equal(t, "request.updated", r.Page.Events[0].Type)
		assert.Equal(t, int64(2), r.Page.Cursor)
	case <-time.After(2 * time.Second):
		t.Fatal("新事件提交后必须立即唤醒等待中的轮询")
	}
}

// TestEvents_ClientDisconnectReleasesSlot: 对端断开后闸门名额必须释放：
// 一个挂起中的轮询被取消后，还能再挂 3 个新的。
func TestEvents_ClientDisconnectReleasesSlot(t *testing.T) {
	k, token, owner := startEvents(t)
	k.InsertUserEvent(owner, model.UserEventRequestCreated, "req-1", nil)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		k.Base+"/api/v1/events?cursor=1&wait=25", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan error, 1)
	go func() {
		_, err := k.Client.Do(req)
		done <- err
	}()
	time.Sleep(150 * time.Millisecond) // 让轮询真正挂进闸门
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后客户端请求必须返回")
	}
	time.Sleep(150 * time.Millisecond) // 让服务端处理完取消

	// 名额已释放：还能再挂 3 个；第 4 个仍立即返回。
	hanging := []<-chan testkit.PollResult{
		k.PollAsync("cursor=1&wait=25"),
		k.PollAsync("cursor=1&wait=25"),
		k.PollAsync("cursor=1&wait=25"),
	}
	time.Sleep(150 * time.Millisecond)
	for i, res := range hanging {
		select {
		case r := <-res:
			t.Fatalf("新挂的第 %d 个轮询不该提前返回: %+v", i+1, r)
		default:
		}
	}
	fourth := k.PollAsync("cursor=1&wait=25")
	select {
	case r := <-fourth:
		require.Equal(t, http.StatusOK, r.Status)
		assert.Empty(t, r.Page.Events)
	case <-time.After(2 * time.Second):
		t.Fatal("第 4 个并发长轮询必须立即返回")
	}

	k.Clock.Advance(30 * time.Second)
	for i, res := range hanging {
		select {
		case r := <-res:
			assert.Empty(t, r.Page.Events)
		case <-time.After(2 * time.Second):
			t.Fatalf("推进时钟后第 %d 个挂起轮询必须返回", i+1)
		}
	}
}
