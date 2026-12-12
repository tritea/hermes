// 子目录列举的用例（票 12，spec 增补 III 决策 17）：listSubdirs 纯函数
// （只列直属一层、跳过隐藏目录与文件、按名排序）与 dir.list 指令的全链路
// （request_id 原样带回、folder 必须恰好是本地白名单根之一）。全程只在
// t.TempDir 里读写。
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// listSubdirs：只列直属一层子目录；隐藏目录（. 开头）与普通文件跳过；
// 按目录名排序（前端下拉稳定）。Path 是 folder 平台原生分隔符的完整路径。
func TestListSubdirs(t *testing.T) {
	folder := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "z-tools"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "a-subproj"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(folder, ".hidden"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("x"), 0o644))

	got := listSubdirs(folder, testLogger(t))
	require.Len(t, got, 2, "隐藏目录与文件都跳过")
	assert.Equal(t, "a-subproj", got[0].Name, "按目录名排序")
	assert.Equal(t, filepath.Join(folder, "a-subproj"), got[0].Path, "path 是完整路径（前端直接用作 cwd）")
	assert.Equal(t, "z-tools", got[1].Name)

	// 目录读不了/不存在：返回空列表（记日志），不 panic。
	assert.Empty(t, listSubdirs(filepath.Join(folder, "missing"), testLogger(t)))
}

// dir.list 全链路：folder 是本地白名单根 → 扫描后回报 dir.report
// （request_id 原样带回，扫描在独立 goroutine）。
func TestSessionManager_DirListReportsSubdirs(t *testing.T) {
	m, up := newTestManager(t, nil)
	root := startOf(m)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "b-dir"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "a-dir"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644))

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameDirList, RequestID: "req-1", Folder: root})
	frames := up.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameDirReport, frames[0].Type)
	assert.Equal(t, "req-1", frames[0].RequestID, "request_id 原样带回")
	assert.Equal(t, root, frames[0].Folder)
	require.Len(t, frames[0].Dirs, 2, ".git 与文件跳过")
	assert.Equal(t, "a-dir", frames[0].Dirs[0].Name, "按目录名排序")
	assert.Equal(t, "b-dir", frames[0].Dirs[1].Name)
}

// folder 不是本地白名单根（根的子目录/白名单外目录）：只记日志丢弃，不
// 回报——列举的语义就是“根下第一层”，服务器本该已挡非根目录。
func TestSessionManager_DirListDropsNonRootFolders(t *testing.T) {
	m, up := newTestManager(t, nil)
	root := startOf(m)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameDirList, RequestID: "req-deep", Folder: filepath.Join(root, "sub")})
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameDirList, RequestID: "req-out", Folder: `D:/nope`})
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, up.snapshot(), "非根目录不产生回报")
}

// 缺 request_id 回 invalid_frame（与 resumable.query 同一口径）。
func TestSessionManager_DirListRequiresRequestID(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameDirList, Folder: startOf(m)})
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "invalid_frame", frames[0].Error)
}
