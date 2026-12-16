// 列表分页与目录索引的代理侧用例（票 43，spec 决策 50 及增补）：扫描返回
// 上限内的全量，报告只回请求的那一页并带 total；subtree=false 只看恰好
// 等于 folder 的目录；folders.query 只读列举有会话的目录及其直接数。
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

// writePagedTranscript 在 projectsRoot 下为 cwd 写一条 transcript（时间戳
// 决定排序：越大越新，列表越靠前）。
func writePagedTranscript(t *testing.T, m *SessionManager, cwd, sid string, hour int) {
	t.Helper()
	dir := filepath.Join(m.projectsRoot, encodeProjectDir(cwd))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	content := fmt.Sprintf(`{"type":"user","timestamp":"2026-12-01T%02d:00:00Z","message":{"role":"user","content":"会话 %s"}}`, hour, sid) + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(content), 0o644))
}

// lastReport 等第 want 条 resumable.report 并从快照里取出来。
func lastReport(t *testing.T, up *fakeUpstream, want int) agentserver.Frame {
	t.Helper()
	var last agentserver.Frame
	require.Eventually(t, func() bool {
		n := 0
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameResumableReport {
				n++
				last = f
			}
		}
		return n >= want
	}, 5*time.Second, 5*time.Millisecond, "应收到 resumable.report")
	return last
}

// TestResumableQuery_PagesAndTotal ⑤：第一页、中页、最后一页（不足一页）与
// limit<=0=全部；报告回显 offset/limit 并带扫描总数。
func TestResumableQuery_PagesAndTotal(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	// 5 条，最新的 sid-05 排最前。
	for i := 1; i <= 5; i++ {
		writePagedTranscript(t, m, folder, fmt.Sprintf("sid-%02d", i), i)
	}
	pagesSent := 0
	query := func(offset, limit int) agentserver.Frame {
		pagesSent++
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameResumableQuery, RequestID: fmt.Sprintf("req-%d-%d", offset, limit),
			Folder: folder, Offset: offset, Limit: limit,
		})
		return lastReport(t, up, pagesSent)
	}
	ids := func(f agentserver.Frame) []string {
		out := make([]string, 0, len(f.Resumables))
		for _, r := range f.Resumables {
			out = append(out, r.SessionID)
		}
		return out
	}

	first := query(0, 2)
	assert.Equal(t, []string{"sid-05", "sid-04"}, ids(first), "第一页：最新在前")
	assert.Equal(t, 5, first.Total, "total 是扫描总数")
	assert.Equal(t, 0, first.Offset)
	assert.Equal(t, 2, first.Limit)
	require.NotNil(t, first.Subtree)
	assert.True(t, *first.Subtree, "缺省是子树扫描")

	middle := query(2, 2)
	assert.Equal(t, []string{"sid-03", "sid-02"}, ids(middle), "中页")

	last := query(4, 2)
	assert.Equal(t, []string{"sid-01"}, ids(last), "最后一页不足一页")
	assert.Equal(t, 5, last.Total)

	all := query(0, 0)
	assert.Len(t, all.Resumables, 5, "limit<=0 = 全部（上限内）")
	assert.Equal(t, 5, all.Total)
}

// TestResumableQuery_ExactDirectoryMode 增补：subtree=false 只看恰好等于
// folder 的目录；默认仍走子树。
func TestResumableQuery_ExactDirectoryMode(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	sub := filepath.Join(folder, "subproj")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	writePagedTranscript(t, m, folder, "sid-root", 1)
	writePagedTranscript(t, m, sub, "sid-sub", 2)

	exact := false
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameResumableQuery, RequestID: "req-exact",
		Folder: folder, Subtree: &exact,
	})
	f := lastReport(t, up, 1)
	require.Len(t, f.Resumables, 1, "精确目录模式不走进子树")
	assert.Equal(t, "sid-root", f.Resumables[0].SessionID)
	assert.Equal(t, 1, f.Total)
	require.NotNil(t, f.Subtree)
	assert.False(t, *f.Subtree, "报告回显 subtree")

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameResumableQuery, RequestID: "req-tree", Folder: folder,
	})
	f = lastReport(t, up, 2)
	assert.Len(t, f.Resumables, 2, "缺省仍走子树扫描")
	assert.Equal(t, 2, f.Total)
}

// TestResumableQuery_UnpagedFitsLegacyByteBudget 复核①（部署顺序防御）：旧
// 服务器按 32 KiB 默认读上限收帧——未分页（limit<=0）的报告仍按 24 KiB
// 字节预算截尾，顺序不变、total 照报扫描总数；分页查询不受影响。
func TestResumableQuery_UnpagedFitsLegacyByteBudget(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	longText := strings.Repeat("很长的首条提示", 30) // 摘要截到 120 字
	dir := filepath.Join(m.projectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	const n = 300
	for i := 0; i < n; i++ {
		content := fmt.Sprintf(`{"type":"user","timestamp":"2026-12-01T%02d:%02d:00Z","message":{"role":"user","content":%q}}`,
			i/60, i%60, longText)
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("sid-%03d.jsonl", i)), []byte(content+"\n"), 0o644))
	}

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameResumableQuery, RequestID: "req-legacy-budget", Folder: folder,
	})
	f := lastReport(t, up, 1)
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), maxLegacyReportBytes, "未分页报告的序列化应 ≤ 24 KiB（旧服务器读上限 32 KiB）")
	assert.Equal(t, n, f.Total, "total 照报扫描总数（新服务器据此知道还有更多）")
	require.Less(t, len(f.Resumables), n, "应截尾而不是整份发出")
	require.NotEmpty(t, f.Resumables)
	assert.Equal(t, fmt.Sprintf("sid-%03d", n-1), f.Resumables[0].SessionID, "顺序不变：最新在前")
	for i := 1; i < len(f.Resumables); i++ {
		assert.Less(t, f.Resumables[i].SessionID, f.Resumables[i-1].SessionID, "截尾保持原顺序")
	}

	// 分页查询不受字节预算影响：请求多少回多少（≤ 上限）。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameResumableQuery, RequestID: "req-paged-budget", Folder: folder, Limit: 200,
	})
	paged := lastReport(t, up, 2)
	assert.Len(t, paged.Resumables, 200, "分页查询照常回请求的一页（不按字节截尾）")
	assert.Equal(t, n, paged.Total)
}

// TestDirReport_UnpagedFitsLegacyByteBudget 复核①：dir.report 的旧形态同样
// 按字节预算截尾（total 照报全部直属子目录数，顺序不变）。
func TestDirReport_UnpagedFitsLegacyByteBudget(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	const n = 400
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("sub-%03d-%s", i, strings.Repeat("d", 60))
		require.NoError(t, os.MkdirAll(filepath.Join(folder, name), 0o755))
	}

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameDirList, RequestID: "req-dir-budget", Folder: folder})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameDirReport && f.RequestID == "req-dir-budget" {
				raw, err := json.Marshal(f)
				require.NoError(t, err)
				assert.LessOrEqual(t, len(raw), maxLegacyReportBytes, "未分页的 dir.report 应 ≤ 24 KiB")
				assert.Equal(t, n, f.Total, "total 照报全部直属子目录数")
				require.NotEmpty(t, f.Dirs)
				assert.Less(t, len(f.Dirs), n, "应截尾")
				for i := 1; i < len(f.Dirs); i++ {
					assert.Greater(t, f.Dirs[i].Name, f.Dirs[i-1].Name, "截尾保持目录名升序")
				}
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "应收到 dir.report")
}

// TestResumableCaps_AreRaised ⑤：分页后帧有界，扫描上限放宽到 500/1000
// （机制由既有用例钉住：TestScanResumables_CapsAtLimit 截到
// maxResumableSessions，TestSubtreeDirs 验证到量即停）。
func TestResumableCaps_AreRaised(t *testing.T) {
	assert.Equal(t, 500, maxResumableSessions)
	assert.Equal(t, 1000, maxResumableDirs)
	assert.Equal(t, 4, maxResumableDepth, "深度仍为 4")
}

// TestScanFolderIndex_ListsOnlyFoldersWithSessions 增补：只列有 transcript
// 的目录、计数正确、按路径排序、没有会话的目录不上报。
func TestScanFolderIndex_ListsOnlyFoldersWithSessions(t *testing.T) {
	projectsRoot := t.TempDir()
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	empty := filepath.Join(root, "empty")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	require.NoError(t, os.MkdirAll(empty, 0o755))

	write := func(cwd string, count int) {
		dir := filepath.Join(projectsRoot, encodeProjectDir(cwd))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		for i := 0; i < count; i++ {
			require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("sid-%d.jsonl", i)), []byte("{}\n"), 0o644))
		}
		// 非 jsonl 文件不计数。
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sessions-index.json"), []byte("{}"), 0o644))
	}
	write(root, 2)
	write(sub, 1)

	got := scanFolderIndex(projectsRoot, []string{root}, testLogger(t))
	require.Len(t, got, 2, "没有会话的目录不上报")
	assert.Equal(t, root, got[0].Folder)
	assert.Equal(t, 2, got[0].Count, "只数直属 *.jsonl")
	assert.Equal(t, sub, got[1].Folder)
	assert.Equal(t, 1, got[1].Count)
	assert.Less(t, got[0].Folder, got[1].Folder, "按路径排序")
}

// TestSessionManager_FoldersQueryReports 增补：folders.query → folders.report
// 全链路（request_id 原样带回，条目形态 {folder,count}）。
func TestSessionManager_FoldersQueryReports(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	writePagedTranscript(t, m, folder, "sid-1", 1)
	writePagedTranscript(t, m, folder, "sid-2", 2)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameFoldersQuery, RequestID: "req-folders"})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameFoldersReport {
				require.Equal(t, "req-folders", f.RequestID)
				require.Len(t, f.FolderInfos, 1)
				assert.Equal(t, folder, f.FolderInfos[0].Folder)
				assert.Equal(t, 2, f.FolderInfos[0].Count)
				return true
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "应收到 folders.report")
}
