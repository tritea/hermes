// 本地 transcript 扫描的纯函数用例（票 05b，TDD）：路径编码、jsonl 元数据
// 解析（首条 user 文本、时间回退、截断）与目录扫描（排序/上限/索引展示名）。
// 全程只在 t.TempDir 里读写，绝不碰真实 ~/.claude。
package main

import (
	"errors"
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

// EncodeProjectDir 与 research 的实测编码一致：目录路径里非字母数字一律换
// '-'（盘符的冒号与分隔符各换一个，所以 C:\ 变成 C--）。
func TestEncodeProjectDir(t *testing.T) {
	cases := []struct{ in, want string }{
		{`e:\Workspace\plugins\automail\hermes-spike`, `e--Workspace-plugins-automail-hermes-spike`},
		{`C:/work/demo`, `C--work-demo`},
		{`/home/alice/proj`, `-home-alice-proj`},
		{`C:\work\demo`, `C--work-demo`},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			assert.Equal(t, tc.want, encodeProjectDir(tc.in))
		})
	}
}

// 元数据解析：优先首行 timestamp，首行没有就用文件 mtime；summary 取首条
// user 文本（字符串或块数组两种形态都认），按 rune 截断约 120 字。
func TestParseTranscriptMeta(t *testing.T) {
	mtime := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)

	t.Run("首行时间戳与字符串 content", func(t *testing.T) {
		content := `{"type":"user","timestamp":"2026-12-02T10:00:00Z","message":{"role":"user","content":"你好，世界"}}` + "\n"
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.Equal(t, "你好，世界", got.Summary)
		assert.Equal(t, "2026-12-02T10:00:00Z", got.CreatedAt.UTC().Format(time.RFC3339))
	})

	t.Run("首行无时间戳回退 mtime 且跳过非 user 行", func(t *testing.T) {
		content := strings.Join([]string{
			`{"type":"queue-operation"}`,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"助手先说话"}]}}`,
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"第一条用户文本"}]}}`,
		}, "\n")
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.Equal(t, "第一条用户文本", got.Summary)
		assert.Equal(t, mtime, got.CreatedAt, "首行没有 timestamp → 回退文件 mtime")
	})

	t.Run("摘要按 rune 截断", func(t *testing.T) {
		long := strings.Repeat("长", 200)
		content := `{"type":"user","message":{"role":"user","content":"` + long + `"}}`
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.LessOrEqual(t, len([]rune(got.Summary)), 121, "截断后约 120 字（含省略号）")
		assert.True(t, strings.HasSuffix(got.Summary, "…"))
	})

	t.Run("读取错误保留已解析元数据并返回错误", func(t *testing.T) {
		// 首行是合法 JSON（带 timestamp）但不含 user 文本；下一次 Scan 从
		// reader 收到错误。已解析到的 created_at 必须保留。
		reader := &errorAfterReader{
			data: []byte(`{"type":"queue-operation","timestamp":"2026-12-02T10:00:00Z"}` + "\n"),
			err:  errors.New("boom"),
		}
		got, err := parseTranscriptMeta(reader, mtime)
		require.Error(t, err, "读错误不能静默吞掉")
		assert.Equal(t, "2026-12-02T10:00:00Z", got.CreatedAt.UTC().Format(time.RFC3339),
			"已解析到的 created_at 保留")
		assert.Empty(t, got.Summary)
	})
}

// errorAfterReader 先返回一段数据，之后的 Read 返回固定错误：模拟底层
// 读失败（bufio.Scanner 的 Err() 会把它带出来）。
type errorAfterReader struct {
	data []byte
	err  error
	done bool
}

func (r *errorAfterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), nil
}

// 扫描目录：只读 *.jsonl；按 created_at 倒序；sessions-index.json 的展示名
// 能用就用；读不了的文件跳过不整体失败。
func TestScanResumables(t *testing.T) {
	root := t.TempDir()
	folder := `C:/work/demo`
	dir := filepath.Join(root, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))

	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	write("sid-old.jsonl", `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"旧会话"}}`+"\n")
	write("sid-new.jsonl", `{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"新会话"}}`+"\n")
	write("notes.txt", "不是 transcript")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sessions-index.json"), []byte(
		`{"entries":[{"sessionId":"sid-old","summary":"索引展示名"}]}`), 0o644))

	got := scanResumables(root, folder, true, testLogger(t))
	require.Len(t, got, 2, "只扫描 *.jsonl，忽略 notes.txt")
	assert.Equal(t, "sid-new", got[0].SessionID, "按 created_at 倒序")
	assert.Equal(t, "sid-old", got[1].SessionID)
	assert.Equal(t, "新会话", got[0].Summary)
	assert.Equal(t, "索引展示名", got[1].DisplayName, "sessions-index.json 的低成本展示名")
	assert.Equal(t, folder, got[0].Folder)
	assert.Equal(t, "2026-12-03T10:00:00Z", got[0].CreatedAt)
}

// 子树枚举的纯函数用例（票 13，spec 增补 IV 决策 18）：folder 本身 + 深度
// 上限内的全部子目录，隐藏目录跳过、文件不算、到量即停；顺序确定（字典序
// 深度优先）。全程只在 t.TempDir 里读写。
func TestSubtreeDirs(t *testing.T) {
	t.Run("folder 本身恒在枚举里，深度 ≤4 的子目录全收", func(t *testing.T) {
		root := t.TempDir()
		l4 := filepath.Join(root, "l1", "l2", "l3", "l4")
		l5 := filepath.Join(l4, "l5")
		require.NoError(t, os.MkdirAll(l5, 0o755))
		got := subtreeDirs(root, 4, 200)
		assert.Equal(t, root, got[0], "folder 本身是子树根，排最前")
		assert.Contains(t, got, filepath.Join(root, "l1"))
		assert.Contains(t, got, filepath.Join(root, "l1", "l2", "l3", "l4"), "深度恰为上限的层级收进来")
		assert.NotContains(t, got, l5, "深度超上限的层级不再枚举")
	})

	t.Run("顺序确定：字典序深度优先", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "b-dir"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a-dir", "inner"), 0o755))
		got := subtreeDirs(root, 4, 200)
		assert.Equal(t, []string{
			root,
			filepath.Join(root, "a-dir"),
			filepath.Join(root, "a-dir", "inner"),
			filepath.Join(root, "b-dir"),
		}, got)
	})

	t.Run("隐藏目录跳过；普通文件不算目录", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, ".git", "objects"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "proj"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644))
		got := subtreeDirs(root, 4, 200)
		assert.Equal(t, []string{root, filepath.Join(root, "proj")}, got, ".git 整棵剪掉，文件不算")
	})

	t.Run("目录数上限：到量即停，不多不少", func(t *testing.T) {
		root := t.TempDir()
		for _, name := range []string{"a", "b", "c", "d"} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, name), 0o755))
		}
		got := subtreeDirs(root, 4, 3)
		require.Len(t, got, 3, "上限 3 = folder 本身 + 前两个子目录（字典序）")
		assert.Equal(t, []string{root, filepath.Join(root, "a"), filepath.Join(root, "b")}, got)
	})

	t.Run("folder 不存在：只返回 folder 本身，不报错", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "nope")
		assert.Equal(t, []string{missing}, subtreeDirs(missing, 4, 200),
			"folder 编码目录在 projectsRoot 下查不到自然空手而归，根扫描不受影响")
	})

	t.Run("符号链接目录不跟进（Windows 建链需要特权，建不了就跳过）", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "real"), 0o755))
		link := filepath.Join(root, "link")
		if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
			t.Skipf("跳过：本机建目录符号链接需要特权（%v）", err)
		}
		got := subtreeDirs(root, 4, 200)
		assert.Equal(t, []string{root, filepath.Join(root, "real")}, got, "符号链接目录整棵剪掉")
	})
}

// 展示名截断（票 43，spec 决策 50）：sessions-index 的展示名按与摘要一致的
// 120 字上限截断——首条提示很长时，一帧 resumable.report 曾因此涨到上百 KB。
func TestScanResumables_TruncatesDisplayNames(t *testing.T) {
	root := t.TempDir()
	folder := `C:/work/demo`
	dir := filepath.Join(root, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	longPrompt := strings.Repeat("很长的首条提示", 100)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sid-long.jsonl"), []byte(
		`{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"会话"}}`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sessions-index.json"), []byte(
		fmt.Sprintf(`{"entries":[{"sessionId":"sid-long","firstPrompt":%q}]}`, longPrompt)), 0o644))

	got := scanResumables(root, folder, true, testLogger(t))
	require.Len(t, got, 1)
	assert.LessOrEqual(t, len([]rune(got[0].DisplayName)), 121, "展示名按 120 字上限截断（含省略号）")
	assert.True(t, strings.HasSuffix(got[0].DisplayName, "…"), "超长展示名带省略号")
}

// 子树扫描（票 13）：folder 子树内每个子目录的编码目录存在才扫，每条带
// 归属子目录（folder=该 transcript 的 cwd 所在目录）；时间倒序。
func TestScanResumables_CoversSubtree(t *testing.T) {
	projectsRoot := t.TempDir()
	folder := filepath.Join(t.TempDir(), "ws")
	sub := filepath.Join(folder, "subproj")
	deep := filepath.Join(sub, "deep")
	require.NoError(t, os.MkdirAll(deep, 0o755))

	writeTranscript := func(cwd, name, ts, text string) {
		t.Helper()
		dir := filepath.Join(projectsRoot, encodeProjectDir(cwd))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		content := `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"` + text + `"}}` + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".jsonl"), []byte(content), 0o644))
	}
	writeTranscript(folder, "sid-root", "2026-12-01T10:00:00Z", "根目录会话")
	writeTranscript(sub, "sid-sub", "2026-12-02T10:00:00Z", "子目录会话")
	writeTranscript(deep, "sid-deep", "2026-12-03T10:00:00Z", "深层会话")

	got := scanResumables(projectsRoot, folder, true, testLogger(t))
	require.Len(t, got, 3, "子树三个层级的本地会话都在列表里")
	byID := map[string]agentserver.ResumableSession{}
	for _, item := range got {
		byID[item.SessionID] = item
	}
	assert.Equal(t, folder, byID["sid-root"].Folder)
	assert.Equal(t, sub, byID["sid-sub"].Folder, "folder 是 transcript 所在编码目录对应的子目录")
	assert.Equal(t, deep, byID["sid-deep"].Folder)
	assert.Equal(t, "深层会话", byID["sid-deep"].Summary)
	// 时间倒序：最新的在前。
	assert.Equal(t, "sid-deep", got[0].SessionID)
	assert.Equal(t, "sid-sub", got[1].SessionID)
	assert.Equal(t, "sid-root", got[2].SessionID)
}

// 同一 session_id 在父子两级编码目录都出现（防御：嵌套场景理论上不会重）
// 只报一条，保留最新的那条，folder 取其所在目录。
func TestScanResumables_DedupesSessionIDs(t *testing.T) {
	projectsRoot := t.TempDir()
	folder := filepath.Join(t.TempDir(), "ws")
	sub := filepath.Join(folder, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	writeTranscript := func(cwd, ts string) {
		t.Helper()
		dir := filepath.Join(projectsRoot, encodeProjectDir(cwd))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		content := `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"重复会话"}}` + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sid-dup.jsonl"), []byte(content), 0o644))
	}
	writeTranscript(folder, "2026-12-01T10:00:00Z")
	writeTranscript(sub, "2026-12-02T10:00:00Z")

	got := scanResumables(projectsRoot, folder, true, testLogger(t))
	require.Len(t, got, 1, "同一会话键只报一条")
	assert.Equal(t, "sid-dup", got[0].SessionID)
	assert.Equal(t, sub, got[0].Folder, "保留最新的那条，归属取其所在子目录")
}

// 总量上限（票 13：50 → 100）：超过上限按时间倒序截断到 100。
func TestScanResumables_CapsAtLimit(t *testing.T) {
	projectsRoot := t.TempDir()
	folder := t.TempDir()
	dir := filepath.Join(projectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for i := 0; i < maxResumableSessions+1; i++ {
		ts := fmt.Sprintf("2026-12-01T%02d:%02d:00Z", i/60, i%60)
		content := `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"会话"}}` + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("sid-%03d.jsonl", i)), []byte(content), 0o644))
	}

	got := scanResumables(projectsRoot, folder, true, testLogger(t))
	require.Len(t, got, maxResumableSessions, "总量截断到上限 500（票 43 放宽）")
	// 截断保最新的：最旧的 sid-000 不在列表里。
	assert.Equal(t, fmt.Sprintf("sid-%03d", maxResumableSessions), got[0].SessionID)
	assert.NotContains(t, sessionIDsOfScanned(got), "sid-000", "最旧的被截掉")
}

// sessionIDsOfScanned 取扫描结果的会话键（测试断言用）。
func sessionIDsOfScanned(list []agentserver.ResumableSession) []string {
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, item.SessionID)
	}
	return ids
}

// 指令通道：resumable.query 经会话管理器扫描后回报 resumable.report
// （request_id 原样带回；扫描根是注入的临时目录）。
func TestSessionManager_ResumableQueryReportsScannedTranscripts(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	dir := filepath.Join(m.projectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sid-1.jsonl"), []byte(
		`{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"本地会话"}}`+"\n"), 0o644))

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameResumableQuery, RequestID: "req-1", Folder: folder})
	frames := up.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameResumableReport, frames[0].Type)
	assert.Equal(t, "req-1", frames[0].RequestID)
	assert.Equal(t, folder, frames[0].Folder)
	require.Len(t, frames[0].Resumables, 1)
	assert.Equal(t, "sid-1", frames[0].Resumables[0].SessionID)
	assert.Equal(t, "本地会话", frames[0].Resumables[0].Summary)
}

// 白名单外目录：服务器本该已挡，本地再验一次——只记日志丢弃，不回报。
func TestSessionManager_ResumableQueryOutsideWhitelistDropped(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameResumableQuery, RequestID: "req-bad", Folder: `D:/nope`})
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, up.snapshot(), "白名单外目录不产生回报")
}
