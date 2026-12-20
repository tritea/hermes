// 接管的 transcript 活跃守卫（票 22，spec 决策 34，BDD）：接管路径
// （fork=false 的原地 resume：有行 hook 源、无行+folder 单线）在 spawn 前
// 检查目标 transcript 文件的 mtime——60 秒内有写入即拒绝（错误帧
// session_active_locally，不 spawn，不给并发写损坏记录的机会）；分叉
// （fork=true）写新文件无并发风险，不检查；transcript 缺失（本机没有该
// 会话的记录）不拦——守卫只挡“确实活跃”，不锁死正常续开。
// 阈值两侧的用例用注入时钟钉住，绝不真实等待。
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// writeTranscript 在测试管理器的 ProjectsRoot 下按 cwd/会话键摆一份
// transcript（与回填、守卫同一编码定位），并用 os.Chtimes 把 mtime 钉到
// at——守卫读的就是这个文件的修改时刻。
func writeTranscript(t *testing.T, m *SessionManager, cwd, sid string, at time.Time) string {
	t.Helper()
	dir := filepath.Join(m.projectsRoot, encodeProjectDir(cwd))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, sid+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"user\",\"timestamp\":\"2026-01-01T00:00:00Z\",\"message\":{\"role\":\"user\",\"content\":\"历史\"}}\n"), 0o644))
	require.NoError(t, os.Chtimes(path, at, at))
	return path
}

// takeoverFrame 构造一条接管路径的 resume 指令（fork=false 即原地接管；
// fork=true 即分叉续开）。
func takeoverFrame(rowID, sid, cwd string, fork bool) agentserver.Frame {
	return agentserver.Frame{
		Type:            agentserver.FrameSessionResume,
		SessionRowID:    rowID,
		ClaudeSessionID: sid,
		Cwd:             cwd,
		Fork:            fork,
	}
}

// 接管被拒：transcript 60 秒内有写入 → 回 session_active_locally 错误帧，
// 不 spawn（无 spawning 状态帧、不占会话名额）。
func TestSessionResume_TakeoverRejectsWhileTranscriptActive(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	writeTranscript(t, m, folder, "hot-sid", time.Now().Add(-10*time.Second))

	m.HandleCommand(takeoverFrame("row-hot", "hot-sid", folder, false))

	frames := up.awaitFrames(t, 1)
	require.Len(t, frames, 1, "拒绝路径只有错误帧，不 spawn")
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "session_active_locally", frames[0].Error, "错误码进封闭词汇（api.md 代理通道）")
	assert.Contains(t, frames[0].Message, "确认停止后重试", "错误帧带面向用户的中文原因")
	assert.Equal(t, 0, m.Count(), "被拒接管不占会话名额")
}

// transcript 缺失（本机没有该会话的记录）：接管照常放行 spawn。
func TestSessionResume_TakeoverAllowsMissingTranscript(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)

	m.HandleCommand(takeoverFrame("row-miss", "ghost-sid", folder, false))

	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "无 transcript 不拦，照常 spawning")
	assert.Equal(t, agentserver.SessionStateSpawning, frames[0].State)
	assert.Equal(t, 1, m.Count())
}

// 分叉（fork=true）不查 mtime：5 秒前刚写过的 transcript 也放行——分叉写
// 新文件，与原 transcript 无并发写风险。
func TestSessionResume_ForkSkipsTranscriptGuard(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	writeTranscript(t, m, folder, "fork-sid", time.Now().Add(-5*time.Second))

	m.HandleCommand(takeoverFrame("row-fork", "fork-sid", folder, true))

	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "分叉不受守卫影响，照常 spawning")
	assert.Equal(t, 1, m.Count())
}

// 注入时钟钉住 60 秒窗口的两侧（票 22 验收）：59 秒前仍在窗内（拒绝），
// 60 秒整与 61 秒前已出窗（放行）——阈值语义是“严格小于窗口”，行为由
// 注入时钟决定，用例不真实等待。分叉一侧同样注入时钟验证不受守卫影响。
func TestSessionResume_TakeoverGuardThresholdWithInjectedClock(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		mtimeAgo  time.Duration
		fork      bool
		wantAllow bool
	}{
		{name: "10秒前写入-接管-拒绝", mtimeAgo: 10 * time.Second, fork: false, wantAllow: false},
		{name: "59秒前写入-接管-拒绝", mtimeAgo: 59 * time.Second, fork: false, wantAllow: false},
		{name: "60秒整-接管-放行", mtimeAgo: 60 * time.Second, fork: false, wantAllow: true},
		{name: "61秒前写入-接管-放行", mtimeAgo: 61 * time.Second, fork: false, wantAllow: true},
		{name: "5秒前写入-分叉-放行", mtimeAgo: 5 * time.Second, fork: true, wantAllow: true},
		{name: "5秒前写入-接管-拒绝", mtimeAgo: 5 * time.Second, fork: false, wantAllow: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, up := newTestManager(t, func(c *SessionConfig) {
				c.Now = func() time.Time { return now }
			})
			folder := startOf(m)
			writeTranscript(t, m, folder, "sid-clock", now.Add(-tc.mtimeAgo))

			m.HandleCommand(takeoverFrame("row-clock", "sid-clock", folder, tc.fork))

			frames := up.awaitFrames(t, 1)
			if tc.wantAllow {
				assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "窗口外/分叉应放行 spawning")
				assert.Equal(t, 1, m.Count())
				return
			}
			assert.Equal(t, agentserver.FrameError, frames[0].Type, "窗口内接管应被拒")
			assert.Equal(t, "session_active_locally", frames[0].Error)
			assert.Equal(t, 0, m.Count(), "被拒接管不 spawn、不占名额")
		})
	}
}

// TestMessageSend_ViewOnlyFollowRowAutoResumesWithGuard 票 68 §3 A 第 1 步：
// 对只有跟随条目（无进程）的行发 message.send——“在网页上继续”依赖的代理
// 行为。mtime 在 60 秒内 → session_active_locally、不起进程；mtime 61 秒前
// → 自动续开（spawnAndRun，claudefake 桩）起进程并上报 spawning。
func TestMessageSend_ViewOnlyFollowRowAutoResumesWithGuard(t *testing.T) {
	const rowID = "row-view-continue"
	cases := []struct {
		name        string
		mtimeAgo    time.Duration
		wantBlocked bool
	}{
		{name: "mtime 10 秒前-守卫命中-拒绝", mtimeAgo: 10 * time.Second, wantBlocked: true},
		{name: "mtime 59 秒前-守卫命中-拒绝", mtimeAgo: 59 * time.Second, wantBlocked: true},
		{name: "mtime 61 秒前-放行-自动续开", mtimeAgo: 61 * time.Second, wantBlocked: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)
			m, up := newTestManager(t, func(c *SessionConfig) {
				c.Now = func() time.Time { return now }
			})
			folder := startOf(m)
			sid := uuid.NewString()

			// 只登记跟随条目（只读跟随行，没有进程、不跑同步）。
			m.HandleCommand(agentserver.Frame{
				Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
				ClaudeSessionID: sid, Cwd: folder, ImportHistory: true, Unspawned: true,
			})
			require.Contains(t, m.follow, rowID, "session.follow 登记跟随条目")
			require.Equal(t, 0, m.Count(), "登记跟随条目不起进程")

			writeTranscript(t, m, folder, sid, now.Add(-tc.mtimeAgo))
			m.HandleCommand(agentserver.Frame{
				Type: agentserver.FrameMessageSend, SessionRowID: rowID,
				ClaudeSessionID: sid, Cwd: folder, Text: "在网页上继续",
			})

			frames := up.awaitFrames(t, 1)
			if tc.wantBlocked {
				assert.Equal(t, agentserver.FrameError, frames[0].Type, "60 秒内只回拒绝错误帧")
				assert.Equal(t, "session_active_locally", frames[0].Error)
				assert.Equal(t, rowID, frames[0].SessionRowID)
				assert.Equal(t, 0, m.Count(), "被守卫拒绝不 spawn、不占名额")
				return
			}
			assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "窗口外放行自动续开，先报 spawning")
			assert.Equal(t, agentserver.SessionStateSpawning, frames[0].State)
			assert.Equal(t, rowID, frames[0].SessionRowID)
			require.Eventually(t, func() bool { return m.Count() == 1 }, 2*time.Second, 5*time.Millisecond,
				"放行后起进程（claudefake 桩）")
		})
	}
}

// transcriptRecentlyActive 纯判定的边界表（票 22）：窗口语义“严格小于
// 60 秒”——恰好 60 秒整出窗；未来时刻（负差）视为刚写过，在窗内。
func TestTranscriptRecentlyActive_Boundary(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		delta    time.Duration
		expected bool
	}{
		{name: "刚写过", delta: 0, expected: true},
		{name: "10秒前", delta: 10 * time.Second, expected: true},
		{name: "59.999秒前", delta: 59*time.Second + 999*time.Millisecond, expected: true},
		{name: "恰好60秒-出窗", delta: 60 * time.Second, expected: false},
		{name: "61秒前", delta: 61 * time.Second, expected: false},
		{name: "mtime在未来", delta: -5 * time.Second, expected: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, transcriptRecentlyActive(now.Add(-tc.delta), now))
		})
	}
}
