// 跟随登记与单写者守卫的用例（票 64，§0 第 3/7 条）：session.follow 的校
// 验（cwd 白名单、规范 UUID）与幂等登记、读循环不被几百帧 follow 阻塞、
// localActivitySuspected 的精确规则表驱动。worker 不在测试管理器里自动启
// 动（main.go 接线），登记与入队在测试里同步可断言。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// followUUID 是校验用例里的规范 UUID；其余形态（非 36 字符、非 UUID）都不
// 登记。
const followUUID = "22222222-3333-4444-8555-666666666666"

// TestFollow_RegisterValidatesCwdAndUUID 表驱动：四种不合形态不登记、不回
// 错误帧；合规格式的帧登记一条目并入同步队列。
func TestFollow_RegisterValidatesCwdAndUUID(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	followFrame := func(rowID, sid, cwd string) agentserver.Frame {
		return agentserver.Frame{
			Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
			ClaudeSessionID: sid, Cwd: cwd,
		}
	}

	t.Run("invalid shapes are not registered", func(t *testing.T) {
		cases := []struct {
			name string
			row  string
			sid  string
			cwd  string
		}{
			{"missing row", "", followUUID, folder},
			{"missing sid", "row-1", "", folder},
			{"missing cwd", "row-1", followUUID, ""},
			{"cwd outside whitelist", "row-1", followUUID, filepath.Join(folder, "..", "elsewhere")},
			{"sid not uuid", "row-1", "watch-sid", folder},
			{"sid short", "row-1", "abc", folder},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				before := len(m.follow)
				m.HandleCommand(followFrame(tc.row, tc.sid, tc.cwd))
				assert.Len(t, m.follow, before, "不合形态的帧不得登记")
				assert.Empty(t, up.snapshot(), "不登记也不回错误帧")
			})
		}
	})

	t.Run("valid frame registers and enqueues", func(t *testing.T) {
		m.HandleCommand(followFrame("row-ok", followUUID, folder))
		entry, ok := m.follow["row-ok"]
		require.True(t, ok, "合规格式的帧应登记")
		assert.Equal(t, followUUID, entry.claudeSID)
		assert.Equal(t, folder, entry.cwd)
		require.Len(t, up.snapshot(), 0, "session.follow 不回帧")
		assert.Len(t, m.followSyncs, 1, "新建条目排进同步队列")
	})
}

// TestFollow_RepeatedFrameIdempotent 重复帧幂等：条目已存在就不重置、不再
// 入队（服务器按 uuid 去重兜底）。
func TestFollow_RepeatedFrameIdempotent(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	frame := agentserver.Frame{
		Type: agentserver.FrameSessionFollow, SessionRowID: "row-dup",
		ClaudeSessionID: followUUID, Cwd: folder,
	}
	m.HandleCommand(frame)
	entry, ok := m.follow["row-dup"]
	require.True(t, ok)
	entry.exitAt = time.Unix(1, 0) // 白盒标记：重复帧不得重置条目状态
	m.HandleCommand(frame)
	assert.Same(t, entry, m.follow["row-dup"], "重复帧不新建条目")
	m.mu.Lock()
	unchanged := entry.exitAt.Equal(time.Unix(1, 0))
	queueLen := len(m.followSyncs)
	m.mu.Unlock()
	assert.True(t, unchanged, "重复帧不得重置条目状态")
	assert.Equal(t, 1, queueLen, "重复帧不再入队同步")
}

// TestFollow_ManyRowsDoNotBlockReadLoop 连接时成百帧 follow：HandleCommand
// 只做校验与登记（同步排进单 worker 队列），读循环立即返回。
func TestFollow_ManyRowsDoNotBlockReadLoop(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	start := time.Now()
	for i := 0; i < 300; i++ {
		m.HandleCommand(agentserver.Frame{
			Type:            agentserver.FrameSessionFollow,
			SessionRowID:    fmt.Sprintf("row-%03d", i),
			ClaudeSessionID: followUUID, Cwd: folder,
		})
	}
	elapsed := time.Since(start)
	assert.Less(t, elapsed, time.Second, "300 帧的校验+登记应在读循环预算内，实际 %v", elapsed)
	assert.Len(t, m.follow, 300, "每帧各登记一条目")
	assert.Len(t, m.followSyncs, 300, "同步排进队列串行做，没有阻塞读循环")
}

// TestLocalActivitySuspected 守卫判定的纯函数表驱动（§0 第 7 条的七行）。
func TestLocalActivitySuspected(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	window := TakeoverActiveWindow
	recent := func(d time.Duration) time.Time { return now.Add(-d) }

	cases := []struct {
		name string
		in   localActivity
		want bool
	}{
		{
			// 条目缺失（监视被配置关闭）：退回票 22 的 mtime 规则。
			name: "no entry falls back to mtime",
			in:   localActivity{mtime: recent(10 * time.Second)},
			want: true,
		},
		{
			// 归因成立：条目在、见过本代理的进程退出、mtime 在退出+一个轮
			// 询间隔之内、没有本机窗口行、没有挂起观察 → 放行（结束之后
			// 60 秒内再发消息不被拒，GLOSSARY“结束”）。
			name: "attributable to own exited process allows",
			in: localActivity{
				entryKnown: true, exitAt: recent(5 * time.Second),
				mtime: recent(4 * time.Second), pollInterval: 5 * time.Second,
			},
			want: false,
		},
		{
			// exitAt 之后（一个轮询间隔之外）有写入：电脑上的窗口在写，拒。
			name: "write after exit window is foreign",
			in: localActivity{
				entryKnown: true, exitAt: recent(30 * time.Second),
				mtime: recent(20 * time.Second), pollInterval: 5 * time.Second,
			},
			want: true,
		},
		{
			// 60 秒内有本机窗口行：拒（无论归因）。
			name: "recent foreign write blocks",
			in: localActivity{
				entryKnown: true, exitAt: recent(5 * time.Second),
				mtime: recent(4 * time.Second), pollInterval: 5 * time.Second,
				lastForeignAt: recent(10 * time.Second),
			},
			want: true,
		},
		{
			// 有挂起观察中的行：拒。
			name: "pending observation blocks",
			in: localActivity{
				entryKnown: true, exitAt: recent(5 * time.Second),
				mtime: recent(4 * time.Second), pollInterval: 5 * time.Second,
				pending: 1,
			},
			want: true,
		},
		{
			// 守卫 (B)：有存活进程时只看本机窗口行与挂起观察——mtime 新鲜
			// 但归因明确（都是自己进程写的）不放行也不拒，照常直写。
			name: "live process only looks at foreign lines",
			in: localActivity{
				entryKnown: true, procAlive: true,
				mtime: recent(3 * time.Second),
			},
			want: false,
		},
		{
			// 守卫 (B) 命中：存活进程 + 60 秒内有本机窗口行。
			name: "live process with recent foreign write blocks",
			in: localActivity{
				entryKnown: true, procAlive: true,
				lastForeignAt: recent(20 * time.Second),
			},
			want: true,
		},
		{
			// mtime 出窗（60 秒外）：无进程路径不拒。
			name: "stale mtime allows",
			in:   localActivity{entryKnown: true, mtime: recent(window + time.Second)},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, localActivitySuspected(tc.in, now))
		})
	}
}

// TestAutoResumeBlocked_AllowBypasses `when_local_active: allow` 放行（守卫
// A 的调用方开关）。
func TestAutoResumeBlocked_AllowBypasses(t *testing.T) {
	folder := t.TempDir()
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Folders = []string{folder}
		c.Security.WhenLocalActive = SecurityLocalAllow
	})
	sid := followUUID
	// 刚写过的 transcript：mtime 在活跃窗口内。
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o644))
	assert.False(t, m.autoResumeBlocked(agentserver.Frame{
		SessionRowID: "row-allow", ClaudeSessionID: sid, Cwd: folder,
	}), "allow 时守卫 A 放行")
}
