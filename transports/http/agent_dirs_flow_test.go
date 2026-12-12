// 白名单子树语义与子目录列举的端到端用例（票 12，spec 增补 III 决策 17）：
// 子树内创建会话成功（session.start 带子目录 cwd）、子树外 409（含分隔符
// 边界）、Windows 大小写不敏感；GET /agent/dirs 的校验链（归属/在线/根
// 判定上界）与 dir.list→dir.report 全链路、超时清理。帧按线上 JSON 形态
// 对拍，复用 agent_ws_helpers_test.go 的假代理 WS 手法。
package http_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// TestAgentCreateSession_AllowsSubtreeFolders 子树内目录创建成功（票 12）：
// 白名单根放行其全部子树——根的直接子目录与更深层次都行；Windows 上盘符
// 与大小写漂移同样放行（SameDir/UnderWhitelist 的平台语义）。
func TestAgentCreateSession_AllowsSubtreeFolders(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "subtree@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 根的直接子目录与孙目录都在子树内（另一棵根 C:/work/other 的子树同理）。
	for _, folder := range []string{`C:/work/demo/subproj`, `C:/work/demo/subproj/deeper`, `C:/work/other/anything`} {
		st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
			"agent_id": publicID, "folder": folder, "text": "子树内第一条",
		})
		require.Equal(t, http.StatusOK, st, "子树内目录应放行：%s → %+v", folder, env.Error)
		var created struct {
			ClaudeSessionID string `json:"claude_session_id"`
		}
		require.NoError(t, json.Unmarshal(env.Data, &created))
		require.NotEmpty(t, created.ClaudeSessionID)

		f, err := readAgentFrame(t, ws)
		require.NoError(t, err, "服务端应下发 session.start")
		assert.Equal(t, "session.start", f.Type)
		assert.Equal(t, folder, f.Cwd, "cwd 原样下发给代理（子目录本身）")

		var row model.ClaudeSession
		require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&row).Error)
		assert.Equal(t, userID, row.UserID)
		assert.Equal(t, folder, row.CWD, "会话行的 cwd 是所选子目录")
	}

	// Windows 文件系统大小写不敏感（票 12 验收）：同一子树换大小写仍放行；
	// 其余平台大小写敏感，跳过。
	if runtime.GOOS != "windows" {
		t.Log("大小写不敏感是 Windows 语义，跳过")
		return
	}
	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID, "folder": `C:/WORK/DEMO/SUBPROJ`, "text": "大小写漂移",
	})
	require.Equal(t, http.StatusOK, st, "Windows 大小写不敏感应放行：%+v", env.Error)
}

// 子树外拒绝（票 12）：包括分隔符边界——C:/work/demoX 与根 C:/work/demo
// 只有公共前缀、边界不是分隔符，不在子树内；另一块盘的同形路径同样拒绝。
func TestAgentCreateSession_RejectsOutsideSubtree(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "subtree-reject@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	for _, folder := range []string{`C:/work/demoX`, `C:/workX/demo`, `C:/nope/deep`} {
		st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
			"agent_id": publicID, "folder": folder, "text": "越界",
		})
		require.Equal(t, http.StatusConflict, st, "子树外目录应拒绝：%s", folder)
		require.NotNil(t, env.Error)
		assert.Equal(t, "agent_offline", env.Error.Code)
	}

	// 全程没有 session.start 下发：拒绝在服务器侧完成，不惊动代理。
	_, err := readAgentFrameWithin(t, ws, 300*time.Millisecond)
	require.Error(t, err, "拒绝路径不应下发任何指令帧")
}

// dir.list → dir.report 全链路（票 12）：GET /agent/dirs 经 WS 下发
// dir.list，代理回报 dir.report，HTTP 返回 [{name, path}]（顺序由代理
// 保证——目录名排序）。
func TestAgentDirs_QueryReportRoundTrip(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "dirs@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	done := make(chan rawResult, 1)
	path := "/api/v1/agent/dirs?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(remoteFolder)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()

	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err, "服务端应下发 dir.list")
	assert.Equal(t, "dir.list", f.Type)
	assert.NotEmpty(t, f.RequestID, "request_id 是查询与报告的关联键")
	assert.Equal(t, remoteFolder, f.Folder)

	writeAgentFrame(t, ws, agentFrame{
		Type: "dir.report", Seq: 2, RequestID: f.RequestID, Folder: remoteFolder,
		Dirs: []agentDir{
			{Name: "subproj", Path: `C:/work/demo/subproj`},
			{Name: "tools", Path: `C:/work/demo/tools`},
		},
	})

	env := decodeEnvelope(t, <-done)
	require.True(t, env.Success)
	var items []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 2)
	assert.Equal(t, "subproj", items[0].Name)
	assert.Equal(t, `C:/work/demo/subproj`, items[0].Path)
	assert.Equal(t, "tools", items[1].Name)
}

// 根判定上界（票 12）：folder 必须恰好是上报根之一——子树内但不是根的
// 目录照拒（列举的语义就是“根下第一层”），且不下发查询帧。
func TestAgentDirs_RejectsFolderInsideSubtree(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "dirs-root@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	for _, folder := range []string{`C:/work/demo/subproj`, `C:/work/demoX`} {
		path := "/api/v1/agent/dirs?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(folder)
		st, env := k.DoJSON(http.MethodGet, path, access, nil)
		require.Equal(t, http.StatusConflict, st, "非根目录应拒绝：%s → %+v", folder, env.Error)
		require.NotNil(t, env.Error)
		assert.Equal(t, "agent_offline", env.Error.Code)
	}

	_, err := readAgentFrameWithin(t, ws, 300*time.Millisecond)
	require.Error(t, err, "拒绝路径不应下发任何指令帧")
}

// 代理离线 409（即使白名单之前上报过）：与 resumable 同口径。
func TestAgentDirs_OfflineConflict(t *testing.T) {
	k := testkit.New(t)
	access, _, publicID, _, _ := newAgentUser(t, k, "dirs-offline@example.com")

	st, env := k.DoJSON(http.MethodGet,
		"/api/v1/agent/dirs?agent_id="+url.QueryEscape(publicID)+"&folder="+url.QueryEscape(remoteFolder),
		access, nil)
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)
}

// 报告超时 → 504 agent_offline；迟到报告按 request_id 丢弃且不卡住后续
// 查询（等待表项在超时与投递两条路径都要清理，不给 map 留泄漏）。
func TestAgentDirs_TimeoutAndLateReportCleanup(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.ResumableTimeout = 200 * time.Millisecond
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "dirs-timeout@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	path := "/api/v1/agent/dirs?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(remoteFolder)
	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "dir.list", f.Type)

	// 不回应：HTTP 按超时 504 返回。
	res := <-done
	env := decodeEnvelope(t, res)
	require.False(t, env.Success)
	require.NotNil(t, env.Error)
	assert.Equal(t, http.StatusGatewayTimeout, res.status, "等待代理报告超时按 504")
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 迟到报告：request_id 已不在表里，只记日志丢弃；seq 正常推进。
	writeAgentFrame(t, ws, agentFrame{
		Type: "dir.report", Seq: 2, RequestID: f.RequestID, Folder: remoteFolder,
		Dirs: []agentDir{{Name: "late", Path: `C:/work/demo/late`}},
	})

	// 后续查询仍能正常完成（迟到帧没有破坏水位/留下卡住的表项）。
	done2 := make(chan rawResult, 1)
	go func() { done2 <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f2, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "dir.list", f2.Type)
	assert.NotEqual(t, f.RequestID, f2.RequestID, "每次查询独立的 request_id")
	writeAgentFrame(t, ws, agentFrame{
		Type: "dir.report", Seq: 3, RequestID: f2.RequestID, Folder: remoteFolder,
		Dirs: []agentDir{{Name: "ok", Path: `C:/work/demo/ok`}},
	})
	res = <-done2
	require.Equal(t, http.StatusOK, res.status, "后续查询应成功：%s", string(res.body))
}
