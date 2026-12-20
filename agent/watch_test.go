// transcript 监视的用例（票 33，spec 决策 41，BDD）：接管后旧的本机窗口若
// 再写同一 transcript，代理轮询发现“不属于自己子进程的外部追加”，按票 20
// 的解析规则上传（role 随行、origin=local_window），一次会话只插一条分叉提
// 示；自己子进程产出的行绝不误报。合成 transcript 表驱动：测试直接向注入
// 的 projectsRoot 里的 jsonl 追加行，跑真实轮询协程（间隔缩短），假 claude
// 依 FAKE_CLAUDE_UUID 在 stdout 事件带 uuid（research §2：公共字段），走
// handleEvent 的真实注册路径。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// watchSID 是监视用例的固定会话键；ownUUID 是“自己子进程”的固定行 uuid
// （真实 CLI 里 transcript 行与 stdout 事件共用同一 uuid，2026-12-14 实测）。
const (
	watchSID = "watch-sid"
	ownUUID  = "11111111-1111-4111-8111-111111111111"
)

// watchInterval/watchGrace 是用例的轮询参数：真实默认（5s/300ms）在测试里
// 等不起，经 SessionConfig 测试缝收窄。
const (
	watchInterval = 15 * time.Millisecond
	watchGrace    = 5 * time.Millisecond
)

// newWatchManager 构造带监视的会话管理器：轮询间隔与竞态宽限收窄到测试量
// 级，行为开关交给各用例的 t.Setenv。
func newWatchManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream) {
	t.Helper()
	return newTestManager(t, func(c *SessionConfig) {
		c.Security.TranscriptWatchInterval = watchInterval
		c.WatchForeignGrace = watchGrace
		if mutate != nil {
			mutate(c)
		}
	})
}

// transcriptLineOf 把一行合成 transcript 折成可断言的键值视图。
type transcriptLineOf map[string]any

// userLine 构造一条外部 user 文本行（content 为字符串形态，transcript 两种
// 形态之一）。
func userLine(sid, uuid, ts, text string) string {
	return fmt.Sprintf(`{"type":"user","sessionId":%q,"uuid":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`,
		sid, uuid, ts, text)
}

// assistantLine 构造一条外部 assistant 行：content 是块数组，随块参数决定
// 带 thinking（不上传）与 text（上传）。
func assistantLine(sid, uuid, ts, thinking, text string) string {
	blocks := []map[string]any{}
	if thinking != "" {
		blocks = append(blocks, map[string]any{"type": "thinking", "thinking": thinking})
	}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	raw, err := json.Marshal(map[string]any{
		"type": "assistant", "sessionId": sid, "uuid": uuid, "timestamp": ts,
		"message": map[string]any{"role": "assistant", "content": blocks},
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

// appendLines 向会话的 transcript 追加若干整行（模拟另一个进程的追加写：
// O_APPEND 打开、写完即关，不碰代理的状态）。目录与文件不存在就创建（真实
// 场景里旧窗口的写入也可能早于代理对文件的首次可见）。
func appendLines(t *testing.T, m *SessionManager, folder, sid string, lines ...string) {
	t.Helper()
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	for _, line := range lines {
		_, err = fmt.Fprintln(f, line)
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())
}

// foreignUploads 取快照里带 origin=local_window 的上传消息。
func foreignUploads(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Origin == agentserver.MessageOriginLocalWindow {
				out = append(out, msg)
			}
		}
	}
	return out
}

// readAuditEntries 读审计文件里的完整条目（测试辅助；watch.foreign_write 断
// 言用）。
func readAuditEntries(t *testing.T, path string) []AuditEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []AuditEntry
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "审计文件必须一直是合法 JSONL")
		out = append(out, e)
	}
	return out
}

// systemNotes 取快照里的分叉提示（role=system 且是监视器的文案——轮边界的
// result 摘要也是 role=system，按文本区分，避免把正常轮次提示算进来）。
func systemNotes(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			// 票 64：提示按固定 uuid 识别（文案改中性说法，文本不再稳定）。
			if msg.Role == "system" && msg.UUID == watchNoteUUID {
				out = append(out, msg)
			}
		}
	}
	return out
}

// waitRoundFinished 等一轮跑完（assistant 的 PONG 上传）：此后自己子进程的
// 行 uuid 都已经过 handleEvent 注册。
func waitRoundFinished(t *testing.T, up *fakeUpstream) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, msg := range appendsOf(up.snapshot()) {
			if msg.Role == "assistant" && msg.Text == "PONG" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
}

// newWatchedSession 白盒构造一个带跟随条目的托管会话与其监视器（票 64：
// 监视器归条目所有）。条目登记进 m.follow、会话登记进 m.sessions（已发提
// 示认领按 m.sessions[rowID] 查找）、会话的 known 指向条目的集合。监视器
// 不跑轮询协程（测试直连 pollOnce）。
func newWatchedSession(t *testing.T, m *SessionManager, rowID, sid string) (*managedSession, *transcriptWatcher) {
	t.Helper()
	folder := startOf(m)
	entry, _ := m.registerFollow(rowID, sid, folder)
	sess := &managedSession{rowID: rowID, claudeSID: sid, cwd: folder, known: entry.known}
	m.mu.Lock()
	m.sessions[rowID] = sess
	m.mu.Unlock()
	return sess, m.newWatcher(entry)
}

// TestWatch_ForeignWritesUploadedWithOrigin 主链路（票 33 验收 1）：接管后
// 旧窗口追加 2 条 user 文本 + 1 条 assistant 文本 → 全部上传、role 随行、
// 带 origin=local_window、原 timestamp；thinking 不上传；分叉提示只出现一
// 次；每批次落一条 watch.foreign_write 审计；会话开始前的历史不上传。
func TestWatch_ForeignWritesUploadedWithOrigin(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, up := newWatchManager(t, func(c *SessionConfig) { c.Audit = audit })
	folder := startOf(m)
	// 种一份“会话开始前就存在”的历史：监视从当前文件大小起读，历史不是外
	// 部写入（接管路径的回填语义已在票 20 覆盖）。结尾留换行：后续追加从
	// 整行边界开始（真实 transcript 每行都以换行收尾）。
	seedTranscript(t, m, folder, watchSID,
		userLine(watchSID, "hist-uuid-1", "2026-12-13T01:00:00Z", "接管前的历史")+"\n")
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-w",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 旧窗口追加：2 条 user 文本 + 1 条 assistant（thinking+text，thinking 不
	// 上传）。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-u1", "2026-12-14T10:00:00Z", "外来问题一"),
		userLine(watchSID, "foreign-u2", "2026-12-14T10:00:05Z", "外来问题二"),
		assistantLine(watchSID, "foreign-a1", "2026-12-14T10:00:10Z", "内部推理不上传", "外来回答"),
	)
	// 票 64：同步的历史行先在（1 条），加上三条外部行共 4 条。
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 4
	}, 5*time.Second, 10*time.Millisecond, "外部行应在轮询间隔内上传")

	foreign := foreignUploads(up.snapshot())
	// 票 64：spawn 路径的尾部同步把行上已有消息的记录尾部补齐上传（带
	// origin 与幂等键）——种下的历史行经同步浮出；监视器从同步偏移起，不
	// 会把它当外部写入再传一次。批内共 4 条：同步的历史 1 条 + 外部 3 条。
	require.Len(t, foreign, 4)
	assert.Equal(t, "接管前的历史", foreign[0].Text, "行已有消息的续开先做一次尾部同步")
	assert.Equal(t, "hist-uuid-1#0", foreign[0].UUID, "同步消息带 <行uuid>#N 幂等键")
	assert.Equal(t, "2026-12-13T01:00:00Z", foreign[0].CreatedAt)
	assert.Equal(t, "user", foreign[1].Role)
	assert.Equal(t, "外来问题一", foreign[1].Text)
	assert.Equal(t, "2026-12-14T10:00:00Z", foreign[1].CreatedAt, "时间戳用 transcript 原值")
	assert.Equal(t, "foreign-u1#0", foreign[1].UUID, "幂等键取行 uuid")
	assert.Equal(t, "user", foreign[2].Role)
	assert.Equal(t, "外来问题二", foreign[2].Text)
	assert.Equal(t, "assistant", foreign[3].Role)
	assert.Equal(t, "外来回答", foreign[3].Text, "thinking 跳过，只上传文本")
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[1].Origin)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[3].Origin)

	// 提示恰好一条（首个外部批次插入一次），文案是中性说法、固定 uuid。
	notes := systemNotes(up.snapshot())
	var forkNotes []string
	for _, n := range notes {
		forkNotes = append(forkNotes, n.Text)
	}
	require.Len(t, forkNotes, 1, "提示只插一条，实际：%v", forkNotes)
	assert.Contains(t, forkNotes[0], "电脑上的窗口")
	for _, msg := range appendsOf(up.snapshot()) {
		assert.NotContains(t, msg.Text, "内部推理", "thinking 不上传")
	}

	// 本地审计：每个外部批次一条 watch.foreign_write（行数 + 首行时间）。
	// 三行可能被轮询撞成多个批次（追加与轮询并发的如实结果），断言按“批次
	// 之和”计：条数合计 3、行 ID 正确、FirstAt 都落在三条时间戳之内。
	// watchAuditEntries 收集审计（字段断言只对已存在的条目做——条目只增
	// 不改，Eventually 的中间态不会误报；条数合计在稳定后再断言）。
	watchAuditEntries := func() []AuditEntry {
		t.Helper()
		var entries []AuditEntry
		for _, e := range readAuditEntries(t, auditPath) {
			if e.Action == "watch.foreign_write" {
				assert.Equal(t, "row-w", e.SessionRowID)
				assert.NotEmpty(t, e.FirstAt, "首行时间应落审计")
				switch e.FirstAt {
				case "2026-12-14T10:00:00Z", "2026-12-14T10:00:05Z", "2026-12-14T10:00:10Z", "2026-12-14T10:01:00Z":
				default:
					t.Errorf("FirstAt 应取批内 transcript 时间戳，得到 %q", e.FirstAt)
				}
				entries = append(entries, e)
			}
		}
		return entries
	}
	watchAuditEntries()

	// 后续外部批次只上传行，不重复提示；审计按批次续记。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-u3", "2026-12-14T10:01:00Z", "外来问题三"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 5
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, systemNotes(up.snapshot()), 1, "提示只插一次")
	require.Eventually(t, func() bool {
		return len(watchAuditEntries()) >= 2 // 第二个批次再落一条
	}, 5*time.Second, 10*time.Millisecond, "第二个外部批次应再落一条审计")
	// 稳定后的合计：watch.foreign_write 只计监视批次（3+1），同步的那条
	// 计在 follow.sync 里。
	sum := 0
	for _, e := range watchAuditEntries() {
		sum += e.Count
	}
	assert.Zero(t, sum-4, "审计行数合计应等于外部行数 4，实际 %+v", watchAuditEntries())
	// 票 64：同步与外部批次的审计分开——follow.sync 恰一条（条数 1）。
	var syncs []AuditEntry
	for _, e := range readAuditEntries(t, auditPath) {
		if e.Action == "follow.sync" {
			syncs = append(syncs, e)
		}
	}
	require.Len(t, syncs, 1, "spawn 的尾部同步落一条 follow.sync")
	assert.Equal(t, "row-w", syncs[0].SessionRowID)
	assert.Equal(t, 1, syncs[0].Count)
}

// TestWatch_OwnProcessLinesNeverForeign 自己子进程的行绝不误报（验收 2，
// 合成 transcript 与事件流混合）：行 uuid 已经由 handleEvent 注册（stdout
// 事件与 transcript 行同 uuid，2026-12-14 实测），追加后不被判为外部行。
func TestWatch_OwnProcessLinesNeverForeign(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-own",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 用自己子进程的 uuid 追加 user/assistant 行（等价于“我们的 claude 写的
	// 行被排在监视器读到之后”的极端时序）。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, ownUUID, "2026-12-14T11:00:00Z", "自己产出的用户行"),
		assistantLine(watchSID, ownUUID, "2026-12-14T11:00:05Z", "", "自己产出的回答"),
	)
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "已知 uuid 的行不得判为外部行")

	// 监视器仍健康：随后到达的外部行照常上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-late", "2026-12-14T11:01:00Z", "后来的外部行"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
}

// TestWatch_PartialLineWaitsForCompletion 半行验收：追加不完整行不出错、
// 不上传半条；补全后的下一轮轮询整行上传恰好一次。
func TestWatch_PartialLineWaitsForCompletion(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-p",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 半行：无换行符的残缺 JSON。
	half := userLine(watchSID, "foreign-half", "2026-12-14T12:00:00Z", "半行消息")
	appendLinesRaw(t, m, folder, watchSID, half[:len(half)/2])
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "半行不得上传")

	// 补全（写出另一半和换行符）：整行在下一轮上传，恰好一次。
	appendLinesRaw(t, m, folder, watchSID, half[len(half)/2:]+"\n")
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, foreignUploads(up.snapshot()), 1, "半行+补全只上传整行一次")
	assert.Equal(t, "半行消息", foreignUploads(up.snapshot())[0].Text)
}

// appendLinesRaw 追加任意字节（不补换行）：半行用例的写法。
func appendLinesRaw(t *testing.T, m *SessionManager, folder, sid, raw string) {
	t.Helper()
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	_, err = f.WriteString(raw)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

// TestWatch_SkipsCorruptAndForeignSessionLines 表驱动边界：损坏行跳过并计
// 数（不拖垮轮询）、sessionId 不匹配的行忽略、thinking-only 行不上传、
// 非 user/assistant 行（queue-operation 等）不上传。
func TestWatch_SkipsCorruptAndForeignSessionLines(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-skip",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 外部进程一次性追加：损坏行 + 别的会话的行 + thinking-only + 内部行。
	appendLines(t, m, folder, watchSID,
		"{broken json", // 损坏行：跳过记日志
		userLine("other-session", "other-sess", "2026-12-14T13:00:00Z", "别的会话的行"), // sessionId 不匹配
		assistantLine(watchSID, "think-only", "2026-12-14T13:00:05Z", "只有内部推理", ""),
		`{"type":"queue-operation","sessionId":"`+watchSID+`","timestamp":"2026-12-14T13:00:06Z"}`,
	)
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "以上行都不该上传")

	// 轮询未被坏行拖垮：有效外部行照常上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "valid-after-bad", "2026-12-14T13:01:00Z", "坏行之后的有效行"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "坏行之后的有效行", foreignUploads(up.snapshot())[0].Text)
}

// TestWatch_DisabledWhenIntervalNonPositive 轮询间隔可配、0/负数关闭（测试
// 逃生门）：不启动监视，外部行不上传。
func TestWatch_DisabledWhenIntervalNonPositive(t *testing.T) {
	for name, interval := range map[string]time.Duration{"zero": 0, "negative": -time.Second} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
			m, up := newTestManager(t, func(c *SessionConfig) {
				c.Security.TranscriptWatchInterval = interval
			})
			folder := startOf(m)
			m.HandleCommand(agentserver.Frame{
				Type: agentserver.FrameSessionResume, SessionRowID: "row-off",
				ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
			})
			waitRoundFinished(t, up)
			appendLines(t, m, folder, watchSID,
				userLine(watchSID, "foreign-off", "2026-12-14T14:00:00Z", "关闭后不该上传"))
			time.Sleep(20 * watchInterval)
			assert.Empty(t, foreignUploads(up.snapshot()), "interval=%v 时监视应关闭", interval)
		})
	}
}

// TestWatch_ContinuesAfterExit 跟随不跟进程走（票 64 验收 1，反转票 33 的
// 旧行为）：进程退出后宽限期内尾部写入仍按“自己行/外部行”判定上传；宽限
// 期过后监视器不停止——追加的行进直传模式，跳过复核与观察期直接上传，带
// 幂等键与 origin=local_window。
func TestWatch_ContinuesAfterExit(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	t.Setenv("FAKE_CLAUDE_CRASH_MS", "80")
	const exitGrace = 600 * time.Millisecond
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchExitGrace = exitGrace })
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-exit",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	// 进程崩溃退出（行被删）：条目记下退出时刻，监视器进入宽限。
	require.Eventually(t, func() bool { return m.Count() == 0 }, 5*time.Second, 10*time.Millisecond)
	exitAt := time.Now()

	// 宽限期内追加：尾部写入仍上传（普通判定路径）。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "tail-in-grace", "2026-12-14T15:00:00Z", "退出后的尾部写入"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond, "宽限期内应继续上传")

	// 宽限期过后追加：不再停止——直传模式照常上传，带 uuid 与 origin。
	time.Sleep(time.Until(exitAt.Add(exitGrace + 300*time.Millisecond)))
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "tail-after-grace", "2026-12-14T15:01:00Z", "宽限后的写入"))
	require.Eventually(t, func() bool {
		for _, msg := range foreignUploads(up.snapshot()) {
			if msg.Text == "宽限后的写入" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "宽限期后跟随继续（直传模式）")
	for _, msg := range foreignUploads(up.snapshot()) {
		if msg.Text == "宽限后的写入" {
			assert.Equal(t, "tail-after-grace#0", msg.UUID, "直传消息带 <行uuid>#N 幂等键")
			assert.Equal(t, agentserver.MessageOriginLocalWindow, msg.Origin)
		}
	}
}

// TestWatch_ForkSwitchesTranscriptAndSkipsExisting 分叉续开（白盒直连轮询，
// 不跑子进程）：会话键在 init 换新 → 监视器随之下一次轮询切到新 transcript，
// 首次见到新文件时把偏移重置到当前大小——分叉时点前的拷贝历史不是外部写
// 入；新文件里此后的外部行照常上传。
func TestWatch_ForkSwitchesTranscriptAndSkipsExisting(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	// 源 transcript（当前监视目标）与新 transcript（分叉产物）：新文件带着
	// 拷贝历史落盘——真实 CLI 在 init 前就完成拷贝，监视器首见时重置偏移。
	seedTranscript(t, m, folder, "fork-src",
		userLine("fork-src", "src-hist", "2026-12-13T02:00:00Z", "分叉源历史")+"\n")
	sess, w := newWatchedSession(t, m, "row-fk", "fork-src")
	w.pollOnce()
	// 分叉：init 发现新键（这里直接改会话键模拟 init 之后的会话状态；票 64
	// 起跟随条目随 init 一并换键——监视器每拍重读条目键）。
	seedTranscript(t, m, folder, "fork-new",
		userLine("fork-new", "src-hist", "2026-12-13T02:00:00Z", "分叉源历史")+"\n")
	m.mu.Lock()
	sess.claudeSID = "fork-new"
	if entry := m.follow[sess.rowID]; entry != nil {
		entry.claudeSID = "fork-new"
	}
	m.mu.Unlock()
	w.pollOnce() // 切换路径：重置偏移，存量不读
	assert.Empty(t, foreignUploads(up.snapshot()), "首次见到新文件时的存量不是外部写入")

	// 新文件此后追加的外部行：切换后的增量照常上传。
	appendLines(t, m, folder, "fork-new",
		userLine("fork-new", "fk-foreign", "2026-12-14T16:00:00Z", "分叉文件的外部行"))
	w.pollOnce()
	require.Len(t, foreignUploads(up.snapshot()), 1)
	assert.Equal(t, "分叉文件的外部行", foreignUploads(up.snapshot())[0].Text)
}

// TestWatch_LinesBeforeFirstPollStillClassified 盲窗补口（票 33）：创建监
// 视器与首轮轮询之间写入的行（生产里默认一个 5s 轮询间隔）仍要判定——自己
// 的滞后行按内容认领不上传，外部行照常上传带分叉提示。回归背景：首轮
// pollOnce 曾把“首次见到路径”当成目标切换再重置一次偏移，盲窗内的行被当
// 存量跳过、永不判定。
func TestWatch_LinesBeforeFirstPollStillClassified(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-blind", watchSID)
	m.registerSentPrompt(sess, "网页发出的提示")
	// 创建与首轮轮询之间落盘：一行是自己的提示（滞后窗形态，uuid 未注册），
	// 一行是真正的外部写入。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "own-blind", "2026-12-14T22:00:00Z", "网页发出的提示"),
		userLine(watchSID, "foreign-blind", "2026-12-14T22:00:05Z", "从未发过的外部行"))
	w.pollOnce()

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "创建与首轮轮询之间的外部行应照常上传（盲窗不得吞行）")
	assert.Equal(t, "从未发过的外部行", foreign[0].Text)
	require.Len(t, systemNotes(up.snapshot()), 1, "外部行仍插分叉提示")
	m.mu.Lock()
	_, ownRegistered := sess.known["own-blind"]
	n := len(sess.sentPrompts)
	m.mu.Unlock()
	assert.True(t, ownRegistered, "自己的滞后行应按内容认领（身份入集合）")
	assert.Equal(t, 0, n, "命中的已发提示条目应被消费")
}

// —— 票 40（spec 决策 48）：外部行判定的观察期 ——

// watchProbation 是观察期用例的时长：生产默认 15s 在测试里等不起，经
// SessionConfig.WatchForeignProbation 收窄到毫秒级。
const watchProbation = 60 * time.Millisecond

// TestWatch_ProbationOwnSyntheticLineNeverForeign 验收①：续开后 CLI 自己写
// 的合成行（`No response requested.` 之类，stdout 事件滞后于 transcript 写
// 入）在观察期内 uuid 注册 → 从不上传、无分叉提示。票 38 的按文本认领只
// 覆盖 stdin 用户提示，这类合成行靠观察期兜底。
func TestWatch_ProbationOwnSyntheticLineNeverForeign(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchForeignProbation = watchProbation })
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-prob-own", watchSID)

	// transcript 行先落盘（续开 CLI 的合成助手行；此刻无人注册它的 uuid）。
	appendLines(t, m, folder, watchSID,
		assistantLine(watchSID, "own-synth", "2026-12-16T00:00:00Z", "", "No response requested."))
	w.pollOnce() // 未知行：进入 pending 观察（不当场判外部）
	assert.Empty(t, foreignUploads(up.snapshot()), "观察期内不得当场判外部")

	// stdout 事件在观察期内到达：handleEvent 注册行 uuid（合成行是自己的）。
	m.handleEvent(sess, claudeEvent{Type: "assistant", UUID: "own-synth", SessionID: watchSID})
	w.pollOnce() // 复核：uuid 已注册 → 静默丢弃
	time.Sleep(2 * watchProbation)
	w.pollOnce() // 观察期已过：已丢弃的行不得再浮出
	assert.Empty(t, foreignUploads(up.snapshot()), "自己的合成行从不上传（含滞后注册）")
	assert.Empty(t, systemNotes(up.snapshot()), "不得插分叉提示")
}

// TestWatch_ProbationExpiredStillForeign 验收②③：未知行超过观察期仍未注册
// → 照旧上传并带分叉提示；复核发生在没有新增字节的轮询上（两次 pollOnce
// 之间没有任何追加）。
func TestWatch_ProbationExpiredStillForeign(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchForeignProbation = watchProbation })
	folder := startOf(m)
	_, w := newWatchedSession(t, m, "row-prob-f", watchSID)

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-40", "2026-12-16T01:00:00Z", "从未发过的外部行"))
	w.pollOnce() // 进入 pending（未到期，不上传）
	assert.Empty(t, foreignUploads(up.snapshot()), "观察期内不得上传")

	time.Sleep(2 * watchProbation)
	w.pollOnce() // 到期浮出——本次轮询没有新增字节（上面未追加任何行）
	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "观察期已过仍未注册的行照旧判外部")
	assert.Equal(t, "从未发过的外部行", foreign[0].Text)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[0].Origin)
	require.Len(t, systemNotes(up.snapshot()), 1, "外部行仍插分叉提示")
}

// TestWatch_ProbationBatchOrderSingleNote 验收④：多条外部行按 transcript/
// firstSeen 顺序成批上传，分叉提示恰好一条。
func TestWatch_ProbationBatchOrderSingleNote(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchForeignProbation = watchProbation })
	folder := startOf(m)
	_, w := newWatchedSession(t, m, "row-prob-b", watchSID)

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "fb-1", "2026-12-16T02:00:00Z", "外部行一"))
	w.pollOnce()
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "fb-2", "2026-12-16T02:00:05Z", "外部行二"),
		userLine(watchSID, "fb-3", "2026-12-16T02:00:10Z", "外部行三"))
	w.pollOnce()
	time.Sleep(2 * watchProbation)
	w.pollOnce()

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 3, "三条外部行都应浮出")
	assert.Equal(t, []string{"外部行一", "外部行二", "外部行三"},
		[]string{foreign[0].Text, foreign[1].Text, foreign[2].Text}, "上传顺序 = transcript/firstSeen 顺序")
	require.Len(t, systemNotes(up.snapshot()), 1, "分叉提示只插一条")
}

// TestWatch_ZeroProbationKeepsImmediateJudgment 验收⑤：零值观察期 = 原行为
// ——未知行在第一次轮询就判外部（票 33/38 的既有外部行用例不感知本票）。
func TestWatch_ZeroProbationKeepsImmediateJudgment(t *testing.T) {
	m, up := newWatchManager(t, nil) // 测试直连：两处观察期均为零 = 不设观察期
	folder := startOf(m)
	_, w := newWatchedSession(t, m, "row-prob-0", watchSID)
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-now", "2026-12-16T03:00:00Z", "立即判外部"))
	w.pollOnce()
	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "零值观察期保持当场判定")
	assert.Equal(t, "立即判外部", foreign[0].Text)
	w.pollOnce() // 无残留 pending：不重复上传
	assert.Len(t, foreignUploads(up.snapshot()), 1, "已判定行不得重复上传")
}

// TestWatch_ProductionProbationFromSecurityConfig 生产取值路径：观察期也可
// 以经 SecurityConfig（loadConfig 落默认 15s 走的就是这条路）到达监视器，
// 不只测试缝。
func TestWatch_ProductionProbationFromSecurityConfig(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) {
		c.Security.TranscriptWatchProbation = watchProbation // 生产路径（非测试缝）
	})
	folder := startOf(m)
	_, w := newWatchedSession(t, m, "row-prod-p", watchSID)
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-prod", "2026-12-16T04:00:00Z", "生产观察期"))
	w.pollOnce()
	assert.Empty(t, foreignUploads(up.snapshot()), "生产观察期生效：观察期内不上传")
	time.Sleep(2 * watchProbation)
	w.pollOnce()
	require.Len(t, foreignUploads(up.snapshot()), 1, "观察期已过照旧浮出")
}

// TestWatch_ExitGraceDrainsPendingToVerdict 观察期 × 退出宽限的边界（票 40
// 复核）：宽限的最后一个观察期里首次见到的外部行，不再随宽限到点被丢弃——
// 到点后继续轮询到 pending 判定完毕（settle 受观察期约束，多等有时界）。
func TestWatch_ExitGraceDrainsPendingToVerdict(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	t.Setenv("FAKE_CLAUDE_CRASH_MS", "80")
	const (
		exitGrace = 600 * time.Millisecond
		probation = 150 * time.Millisecond
	)
	m, up := newWatchManager(t, func(c *SessionConfig) {
		c.WatchExitGrace = exitGrace
		c.WatchForeignProbation = probation
	})
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-tail40",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	// 进程崩溃退出：监视器进入退出宽限。
	require.Eventually(t, func() bool { return m.Count() == 0 }, 5*time.Second, 10*time.Millisecond)
	exitAt := time.Now()

	// 首次见到落在宽限的最后一个观察期里：firstSeen ≈ 宽限结束前 80ms，
	// 观察期到点（+150ms）晚于宽限结束——旧行为在这里直接停、行被丢弃。
	time.Sleep(time.Until(exitAt.Add(exitGrace - 80*time.Millisecond)))
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "tail-pending", "2026-12-16T05:00:00Z", "宽限尾部的外部行"))

	// 到点后继续观察到判定完毕，行照常浮出（随后 pending 清空，监视器停）。
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 20*time.Millisecond, "宽限尾部的 pending 应被观察到判定为止")
	assert.Equal(t, "宽限尾部的外部行", foreignUploads(up.snapshot())[0].Text)
}

// TestWatch_TranscriptOnlySyntheticLineSkipped 票 40 复核（2026-12-16 实测
// 三例）：续开末轮被打断的会话时，CLI 写一行自己的合成助手行
// “No response requested.”（isApiErrorMessage）收尾悬挂轮，但 stdout 永远
// 没有对应事件——观察期救不了它（没有 uuid 会注册），到点即误判外部。该行
// 跳过全部判定：不上传、无额外分叉提示、不占 pending、身份不登记；相邻的
// 普通未注册助手行照常判定（本用例不会因“关闭判定”而假绿）。
func TestWatch_TranscriptOnlySyntheticLineSkipped(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchForeignProbation = watchProbation })
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-tonly", watchSID)

	appendLines(t, m, folder, watchSID,
		assistantLine(watchSID, "tonly-synth", "2026-12-16T06:00:00Z", "", "No response requested."),
		assistantLine(watchSID, "tonly-normal", "2026-12-16T06:00:05Z", "", "普通未注册助手行"))
	w.pollOnce() // 合成行跳过全部判定；普通行挂起观察
	time.Sleep(2 * watchProbation)
	w.pollOnce() // 普通行到点浮出为外部行；合成行始终不出现

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "只有普通未注册助手行被判外部，实际：%v", foreign)
	assert.Equal(t, "普通未注册助手行", foreign[0].Text)
	require.Len(t, systemNotes(up.snapshot()), 1, "分叉提示只随普通外部行插一条")

	// 多拍之后：合成行无残留（不浮出、不留 pending、身份不登记）。
	time.Sleep(2 * watchProbation)
	w.pollOnce()
	assert.Len(t, foreignUploads(up.snapshot()), 1, "合成行永远不上传")
	m.mu.Lock()
	_, synthRegistered := sess.known["tonly-synth"]
	pendingCount := len(w.pending)
	m.mu.Unlock()
	assert.False(t, synthRegistered, "合成行身份不得登记（永远没有事件来注册它）")
	assert.Equal(t, 0, pendingCount, "合成行不留 pending")
}

// TestWatch_Table_LineIdentityAndSplit 纯函数表驱动：行身份（uuid 优先、缺
// uuid 用行哈希且跨轮询稳定）与整行/半行切分。
func TestWatch_Table_LineIdentityAndSplit(t *testing.T) {
	t.Run("identity prefers uuid", func(t *testing.T) {
		line := []byte(`{"type":"user","uuid":"u-1"}`)
		assert.Equal(t, "u-1", watchLineIdentity(line, "u-1"))
	})
	t.Run("hash fallback is stable", func(t *testing.T) {
		line := []byte(`{"type":"user","sessionId":"s"}`)
		assert.Equal(t, watchLineIdentity(line, ""), watchLineIdentity(line, ""))
		assert.NotEqual(t, watchLineIdentity(line, ""), watchLineIdentity(append(line, ' '), ""), "")
		assert.NotEqual(t, watchLineIdentity(line, ""), string(line), "哈希身份不得与原文相同")
	})
	t.Run("split complete and partial", func(t *testing.T) {
		cases := []struct {
			name      string
			chunk     string
			wantLines []string
			wantRest  string
		}{
			{"empty", "", nil, ""},
			{"one complete", "{\"a\":1}\n", []string{"{\"a\":1}"}, ""},
			{"two complete", "{\"a\":1}\n{\"b\":2}\n", []string{"{\"a\":1}", "{\"b\":2}"}, ""},
			{"partial tail", "{\"a\":1}\n{\"b", []string{"{\"a\":1}"}, "{\"b"},
			{"no newline yet", "{\"a\"", nil, "{\"a\""},
			{"blank lines skipped", "\n\n{\"a\":1}\n\n", []string{"{\"a\":1}"}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				lines, rest := splitTranscriptChunk([]byte(tc.chunk))
				var gotLines []string
				if lines != nil {
					gotLines = make([]string, len(lines))
					for i, line := range lines {
						gotLines[i] = string(line)
					}
				}
				assert.Equal(t, tc.wantLines, gotLines)
				assert.Equal(t, tc.wantRest, string(rest))
			})
		}
	})
}

// —— 票 38（spec 决策 46）：本代理亲手发出的提示按内容预登记 ——

// sentPromptTextsOf 取会话当前已发提示条目的文本快照（白盒断言用，票 38）。
func sentPromptTextsOf(t *testing.T, m *SessionManager, sess *managedSession) []string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(sess.sentPrompts))
	for _, sp := range sess.sentPrompts {
		out = append(out, sp.text)
	}
	return out
}

// TestWatch_OwnPromptMatchedByTextBeforeReplay 主链路 + 实测时序复现（验收
// ①⑦，spec 决策 46）：CLI 写 transcript 用户行的时刻早于 stdout 回放
// （2026-12-15 实测滞后 3.5~12.3s）。行先落盘、uuid 尚未注册的滞后窗里，
// 轮询按“文本等于未消费的已发提示”认领自己的行：不上传、不插分叉提示、
// 身份入集合、条目消费掉；随后到达的 stdout 回放照常以普通回显上传。
func TestWatch_OwnPromptMatchedByTextBeforeReplay(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "900") // 拉长 spawning 窗：回放未到
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-38",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "网页发出的提示",
	})
	// 首条提示已写给 claude（spawn 的会话协程与测试并发，条目登记先行）。
	m.mu.Lock()
	sess := m.sessions["row-38"]
	m.mu.Unlock()
	require.NotNil(t, sess)
	require.Eventually(t, func() bool {
		return len(sentPromptTextsOf(t, m, sess)) > 0
	}, 5*time.Second, 5*time.Millisecond, "spawn 的首条提示应登记为已发提示")

	// 实测时序：transcript 行先于 stdout 回放落盘（真实 CLI 每行一个新
	// uuid——此处用测试里无人注册的 uuid 复现“滞后窗内的行”）。盲窗修复后
	// 首轮轮询不再重置偏移，提示行不必等首轮定位。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "race-uuid-1", "2026-12-14T17:00:00Z", "网页发出的提示"))

	time.Sleep(30 * watchInterval) // 几轮轮询都落在滞后窗内
	assert.Empty(t, foreignUploads(up.snapshot()), "自己的提示行不得判为外部行（滞后窗内按文本认领）")
	assert.Empty(t, systemNotes(up.snapshot()), "不得插分叉提示")
	m.mu.Lock()
	_, registered := sess.known["race-uuid-1"]
	n := len(sess.sentPrompts)
	m.mu.Unlock()
	assert.True(t, registered, "按文本认领的行身份应入集合（消费一次语义）")
	assert.Equal(t, 0, n, "命中的已发提示条目应被消费")

	// 回放随后到达（INIT_DELAY 到点）：照常以普通回显上传（origin 为空）。
	require.Eventually(t, func() bool {
		for _, msg := range appendsOf(up.snapshot()) {
			if msg.Role == "user" && msg.Text == "网页发出的提示" &&
				msg.Origin != agentserver.MessageOriginLocalWindow {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "stdout 回放应照常上传（普通回显）")
}

// TestWatch_ReplayRemovesEntryThenSameTextIsForeign 验收③：stdout 回放事
// 件把条目移除后（监视器没有机会按文本消费），同文本的外部行照旧判外部——
// 条目不 linger，白盒直连轮询（不跑子进程）。
func TestWatch_ReplayRemovesEntryThenSameTextIsForeign(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-38b", watchSID)
	w.pollOnce()
	m.registerSentPrompt(sess, "同文本提示")
	// 回放先到：handleEvent 的 user 文本事件移除条目。
	m.handleEvent(sess, claudeEvent{
		Type: "user", UUID: "replay-direct", IsReplay: true,
		Blocks: []claudeBlock{{Kind: "text", Text: "同文本提示"}},
	})
	require.Empty(t, sentPromptTextsOf(t, m, sess), "回放到达应移除对应条目")

	// 此后同文本的外部行（旧窗口恰好敲了同样的话）：uuid 未知且无条目可
	// 消费 → 照旧判外部上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-same-text", "2026-12-14T18:00:00Z", "同文本提示"))
	w.pollOnce()
	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "条目移除后同文本的外部行照旧判外部")
	assert.Equal(t, "同文本提示", foreign[0].Text)
}

// TestWatch_UnmatchedTextStillForeign 验收② + 安全边界：文本对不上任何已
// 发提示的未知行照旧判外部（上传 + 分叉提示，票 33 不弱化）；未命中的条
// 目原样保留。
func TestWatch_UnmatchedTextStillForeign(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-38c", watchSID)
	w.pollOnce()
	m.registerSentPrompt(sess, "已发提示甲")
	require.Len(t, sentPromptTextsOf(t, m, sess), 1, "登记应生效")

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-38c", "2026-12-14T19:00:00Z", "从未发过的外部行"))
	w.pollOnce()
	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "对不上条目的行照旧判外部")
	assert.Equal(t, "从未发过的外部行", foreign[0].Text)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[0].Origin)
	require.Len(t, systemNotes(up.snapshot()), 1, "外部行仍插分叉提示")
	assert.Len(t, sentPromptTextsOf(t, m, sess), 1, "未命中的条目不得被误消费")
}

// TestWatch_SameTextSentTwiceMatchesTwice 验收⑤：同一文本连发两次各有条
// 目，两行各消费一条；条目耗尽后同文本行照旧判外部（不过度认领）。
func TestWatch_SameTextSentTwiceMatchesTwice(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-38e", watchSID)
	w.pollOnce()
	m.registerSentPrompt(sess, "重复提示")
	m.registerSentPrompt(sess, "重复提示")
	require.Len(t, sentPromptTextsOf(t, m, sess), 2, "两次发送应各有条目")

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "dup-1", "2026-12-14T21:00:00Z", "重复提示"),
		userLine(watchSID, "dup-2", "2026-12-14T21:00:05Z", "重复提示"))
	w.pollOnce()
	assert.Empty(t, foreignUploads(up.snapshot()), "两行都应按文本认领（各消费一条）")
	assert.Empty(t, systemNotes(up.snapshot()))

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "dup-3", "2026-12-14T21:01:00Z", "重复提示"))
	w.pollOnce()
	require.Len(t, foreignUploads(up.snapshot()), 1, "条目耗尽后同文本行照旧判外部")
	assert.Empty(t, sentPromptTextsOf(t, m, sess), "条目应恰好耗尽")
}

// TestWatch_SentPromptTTLExpires 验收④：条目超过 TTL 剔除——过期后同文本
// 的行不再被认领（照旧判外部）；测试缝 SessionConfig.SentPromptTTL 收窄。
func TestWatch_SentPromptTTLExpires(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.SentPromptTTL = 20 * time.Millisecond })
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-38d", watchSID)
	w.pollOnce()
	m.registerSentPrompt(sess, "过期提示")
	require.Len(t, sentPromptTextsOf(t, m, sess), 1, "登记应生效")
	time.Sleep(60 * time.Millisecond) // 超过 TTL

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-38d", "2026-12-14T20:00:00Z", "过期提示"))
	w.pollOnce()
	require.Len(t, foreignUploads(up.snapshot()), 1, "过期条目不再认领同文本行")
	assert.Empty(t, sentPromptTextsOf(t, m, sess), "过期条目应被剔除")
}

// TestSentPrompt_TrimmedMatch 补充（票 38）：比对两侧都 TrimSpace——
// transcript 行的文本形态与 stdin 文本可能有首尾空白差异。
func TestSentPrompt_TrimmedMatch(t *testing.T) {
	m, _ := newTestManager(t, nil)
	sess := &managedSession{known: map[string]bool{}}
	m.registerSentPrompt(sess, "带首尾空白的提示  ")
	m.mu.Lock()
	hit := m.takeSentPromptLocked(sess, []string{"带首尾空白的提示"})
	m.mu.Unlock()
	assert.True(t, hit, "TrimSpace 后应命中")
	m.mu.Lock()
	n := len(sess.sentPrompts)
	m.mu.Unlock()
	assert.Equal(t, 0, n, "命中条目应移除")
}

// TestSentPrompt_RegisteredAtWriteSites 验收⑥：本代理亲手交给 claude 的每
// 处写入都在成功时登记条目——spawn 首条提示、无首条消息 resume 的首轮直写
// （awaitingFirstInput 分支）、idle 直写、spawning 队列的 result 放行。
func TestSentPrompt_RegisteredAtWriteSites(t *testing.T) {
	assertRegistered := func(t *testing.T, m *SessionManager, rowID, text string) {
		t.Helper()
		require.Eventually(t, func() bool {
			m.mu.Lock()
			sess := m.sessions[rowID]
			m.mu.Unlock()
			if sess == nil {
				return false
			}
			for _, s := range sentPromptTextsOf(t, m, sess) {
				if s == text {
					return true
				}
			}
			return false
		}, 5*time.Second, 5*time.Millisecond, "写入成功的提示 %q 应登记为已发提示", text)
	}

	t.Run("spawn first message", func(t *testing.T) {
		// 拉长首条 init/回显的延迟：条目在回放到达即被移除（票 38 语义），
		// 断言必须在 idle 之前（等 idle 就是等回放把条目消费掉）。
		t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "500")
		m, up := newTestManager(t, nil)
		startSession(t, m, startOf(m), "row-reg", "sid-1", "首条提示")
		assertRegistered(t, m, "row-reg", "首条提示")
		waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	})

	t.Run("awaiting first input direct write", func(t *testing.T) {
		t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "500")
		m, _ := newTestManager(t, nil)
		folder := startOf(m)
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameSessionResume, SessionRowID: "row-reg",
			ClaudeSessionID: "sid-1", Cwd: folder, // 不带 Text：awaitingFirstInput
		})
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameMessageSend, SessionRowID: "row-reg", Text: "首轮直写",
		})
		assertRegistered(t, m, "row-reg", "首轮直写")
	})

	t.Run("idle direct write", func(t *testing.T) {
		t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "500")
		m, up := newTestManager(t, nil)
		folder := startOf(m)
		startSession(t, m, folder, "row-reg", "sid-1", "第一条")
		waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameMessageSend, SessionRowID: "row-reg", Text: "idle 直写",
		})
		assertRegistered(t, m, "row-reg", "idle 直写")
	})

	t.Run("queue released at result", func(t *testing.T) {
		t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "600")
		m, _ := newTestManager(t, nil)
		folder := startOf(m)
		startSession(t, m, folder, "row-reg", "sid-1", "首条")
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameMessageSend, SessionRowID: "row-reg", Text: "排队消息",
		})
		assertRegistered(t, m, "row-reg", "排队消息")
	})
}
