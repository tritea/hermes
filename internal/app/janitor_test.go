// 到期清理循环的用例：假时钟驱动真实循环（hourly 与每分钟的计时器都由
// Fake.Advance 触发），retention 与 abandoned 两个清理各表按时长执行。
package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
)

// fakeRetention 记录每次调用的截止时间与调用次数，返回预设行数与错误。
// 循环在别的 goroutine 里调用它，全部字段经 mu 保护。
type fakeRetention struct {
	mu     sync.Mutex
	onErr  error
	calls  []string
	before map[string]time.Time
	counts map[string]int64
}

// record 登记一次调用（调用方 goroutine）。
func (f *fakeRetention) record(name string, before time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.before[name] = before
}

// snapshot 返回已登记调用的副本（测试 goroutine）。
func (f *fakeRetention) snapshot() ([]string, map[string]time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := append([]string(nil), f.calls...)
	before := make(map[string]time.Time, len(f.before))
	for k, v := range f.before {
		before[k] = v
	}
	return calls, before
}

func (f *fakeRetention) NullExpiredRequestContent(ctx context.Context, before time.Time) (int64, error) {
	f.record("requests.content", before)
	return f.counts["requests.content"], f.onErr
}

func (f *fakeRetention) NullExpiredNoticeBodies(ctx context.Context, before time.Time) (int64, error) {
	f.record("notices.body", before)
	return f.counts["notices.body"], f.onErr
}

func (f *fakeRetention) DeleteHookEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	f.record("hook_events", before)
	return f.counts["hook_events"], f.onErr
}

func (f *fakeRetention) DeleteUserEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	f.record("user_events", before)
	return f.counts["user_events"], f.onErr
}

func (f *fakeRetention) DeleteEndedSessionsBefore(ctx context.Context, before time.Time) (int64, error) {
	f.record("claude_sessions", before)
	return f.counts["claude_sessions"], f.onErr
}

func (f *fakeRetention) DeleteAuditBefore(ctx context.Context, before time.Time) (int64, error) {
	f.record("audit_log", before)
	return f.counts["audit_log"], f.onErr
}

func (f *fakeRetention) DeleteFinishedNotificationsBefore(ctx context.Context, before time.Time) (int64, error) {
	f.record("notification_outbox", before)
	return f.counts["notification_outbox"], f.onErr
}

// fakeAbandon 记录 olderThan 参数与调用次数。
type fakeAbandon struct {
	mu    sync.Mutex
	calls int
	last  time.Duration
}

func (f *fakeAbandon) AbandonStaleRequests(ctx context.Context, olderThan time.Duration) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.last = olderThan
	return 0, nil
}

// status 返回调用次数与最近参数（测试 goroutine）。
func (f *fakeAbandon) status() (int, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.last
}

// mustCalls 读 abandoned 假实现的调用次数。
func mustCalls(fa *fakeAbandon) int {
	n, _ := fa.status()
	return n
}

// newJanitorForTest 构造被测循环：静默日志。
func newJanitorForTest(clk clock.Clock, r RetentionStore, a AbandonStore) *Janitor {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	return newJanitor(clk, r, a, config.RetentionConfig{}, quiet)
}

// TestSweepRetention_CutoffsPerTable 各表按配置的保留期算截止时间：
// 内容与事件流 7 天、会话 30 天、审计 180 天（system-design 1.4）。
func TestSweepRetention_CutoffsPerTable(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	fr := &fakeRetention{before: map[string]time.Time{}, counts: map[string]int64{
		"requests.content": 3, "hook_events": 5,
	}}
	jan := newJanitorForTest(clk, fr, &fakeAbandon{})

	sum := jan.SweepRetention(context.Background(), clk.Now())
	assert.Equal(t, int64(3), sum.NullRequestContent)
	assert.Equal(t, int64(5), sum.DeletedHookEvents)
	assert.Equal(t, int64(8), sum.Total())

	calls, before := fr.snapshot()
	want := clk.Now()
	require.Len(t, calls, 7, "七张表各一次")
	assert.Equal(t, want.Add(-config.DefaultRetentionContent), before["requests.content"])
	assert.Equal(t, want.Add(-config.DefaultRetentionContent), before["notices.body"])
	assert.Equal(t, want.Add(-config.DefaultRetentionEvents), before["hook_events"])
	assert.Equal(t, want.Add(-config.DefaultRetentionEvents), before["user_events"])
	assert.Equal(t, want.Add(-config.DefaultRetentionSessions), before["claude_sessions"])
	assert.Equal(t, want.Add(-config.DefaultRetentionAudit), before["audit_log"])
}

// TestSweepRetention_ConfigOverrides 配置的保留期覆盖部署默认值。
func TestSweepRetention_ConfigOverrides(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	fr := &fakeRetention{before: map[string]time.Time{}}
	jan := newJanitor(clk, fr, &fakeAbandon{}, config.RetentionConfig{
		Content: 48 * time.Hour, Events: 24 * time.Hour,
		Sessions: 90 * 24 * time.Hour, Audit: 10 * 24 * time.Hour,
	}, nil)

	jan.SweepRetention(context.Background(), clk.Now())
	_, before := fr.snapshot()
	want := clk.Now()
	assert.Equal(t, want.Add(-48*time.Hour), before["requests.content"])
	assert.Equal(t, want.Add(-24*time.Hour), before["hook_events"])
	assert.Equal(t, want.Add(-90*24*time.Hour), before["claude_sessions"])
	assert.Equal(t, want.Add(-10*24*time.Hour), before["audit_log"])
}

// TestSweepRetention_OneTableFailingDoesNotStopOthers 单表失败不停整轮：
// 其余表照常清理（失败即退回）。
func TestSweepRetention_OneTableFailingDoesNotStopOthers(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	fr := &fakeRetention{onErr: errors.New("boom"), before: map[string]time.Time{}}
	jan := newJanitorForTest(clk, fr, &fakeAbandon{})

	sum := jan.SweepRetention(context.Background(), clk.Now())
	assert.Equal(t, int64(0), sum.Total(), "失败的表不计数")
	calls, _ := fr.snapshot()
	require.Len(t, calls, 7, "七张表都被尝试")
}

// TestRun_FakeClockDrivesBothTimers 假时钟推进驱动两个周期：
// 1 小时触发保留期清理，每分钟触发 abandoned 兜底。
func TestRun_FakeClockDrivesBothTimers(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	fr := &fakeRetention{before: map[string]time.Time{}}
	fa := &fakeAbandon{}
	jan := newJanitorForTest(clk, fr, fa)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		jan.Run(ctx)
	}()

	// 启动即有一轮：retention 1 次（6 表）、abandoned 1 次。
	require.Eventually(t, func() bool {
		calls, _ := fr.snapshot()
		return len(calls) >= 6
	}, time.Second, 5*time.Millisecond, "启动清理覆盖六张表")
	calls, _ := fr.snapshot()
	assert.Less(t, len(calls), 12, "启动只有一轮")
	assert.Equal(t, 1, mustCalls(fa), "启动兜底一次")

	// 推进 1 小时：retention 再来一整轮（6 表）。假时钟一次推进只触发
	// “已注册”的计时器：minute 计时器要在循环处理完上一跳后才重挂，
	// 所以一次 Advance(hour) 恰好多触发一次 abandoned 兜底（真实时钟下
	// 是每分钟一次）；断言按假时钟的语义来。
	clk.Advance(cleanupInterval)
	require.Eventually(t, func() bool {
		calls, _ := fr.snapshot()
		return len(calls) >= 12
	}, time.Second, 5*time.Millisecond, "retention 又跑了一整轮")
	abandonCalls, lastGrace := fa.status()
	assert.GreaterOrEqual(t, abandonCalls, 2, "启动 1 次 + 推进后至少再 1 次")
	assert.Equal(t, abandonGrace, lastGrace, "兜底宽限来自常量")

	cancel()
	<-done
}
