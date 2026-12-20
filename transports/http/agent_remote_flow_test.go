// 远程代理 REST 入口的黑盒用例（票 05b）：代理面板、新建会话、可续开查询与
// 续开（原地/分叉）。全部复用 agent_ws_helpers_test.go 的假代理 WS 手法：
// 真实路由、真实装配、临时数据库，帧按线上 JSON 形态对拍。
package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// remoteFolder 是白名单里的目录（与 whitelistAnnounceOf 对齐）。
const remoteFolder = `C:/work/demo`

// rawResult 是异步请求的结果（goroutine 里不能调 require，主 goroutine 断言）。
type rawResult struct {
	status int
	body   []byte
	err    error
}

// doRawJSON 发一个 JSON 请求但不在失败时 Fatal：可安全用于 goroutine。
func doRawJSON(k *testkit.Kit, method, path, token string, body any) rawResult {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return rawResult{err: err}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, k.Base+path, reader)
	if err != nil {
		return rawResult{err: err}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := k.Client.Do(req)
	if err != nil {
		return rawResult{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return rawResult{status: resp.StatusCode, body: raw, err: err}
}

// decodeEnvelope 把原始回应解成包络。
func decodeEnvelope(t *testing.T, res rawResult) testkit.Envelope {
	t.Helper()
	require.NoError(t, res.err)
	var env testkit.Envelope
	require.NoError(t, json.Unmarshal(res.body, &env), "回应必须是包络 JSON：%s", string(res.body))
	return env
}

// waitAnnounced 等到服务端登记了该 Token 的白名单。
func waitAnnounced(t *testing.T, k *testkit.Kit, tokenID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, ok := k.Agents.Announced(tokenID)
		return ok
	}, 2*time.Second, 10*time.Millisecond, "白名单上报应已登记")
}

// 代理面板：有效 agent Token 一行，在线/白名单/运行中会话数来自注册表与
// 聚合查询；无代理的属主得到 [] 而不是 null（前端数组契约）。
func TestAgentProxies_ListsOnlineStateFoldersAndRunningCount(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "proxies@example.com")

	// running_sessions 口径（票 16，spec 决策 24）：只数 state=running——
	// idle（轮次结束、会话还活着）不算“运行中”，ended 更不算。
	seedAgentTokenSession(t, k, userID, "row-p1", "sid-p1", tokenID)
	seedAgentTokenSession(t, k, userID, "row-p2", "sid-p2", tokenID)
	seedAgentTokenSession(t, k, userID, "row-p3", "sid-p3", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-p3").
		Updates(map[string]any{"state": model.ClaudeSessionStateEnded, "ended_at": time.Now().UTC()}).Error)
	// row-p2 轮次跑完落 idle：还在面板计数之外（旧实现会把三条未结束全算上）。
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-p2").
		Update("state", model.ClaudeSessionStateIdle).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodGet, "/api/v1/agent/proxies", access, nil)
	require.Equal(t, http.StatusOK, st)
	var items []struct {
		AgentID         string   `json:"agent_id"`
		Name            string   `json:"name"`
		Online          bool     `json:"online"`
		Folders         []string `json:"folders"`
		RunningSessions int64    `json:"running_sessions"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, publicID, items[0].AgentID, "agent_id 是 Token 的 public_id（与 auth_ok 一致）")
	assert.Equal(t, "远程代理", items[0].Name)
	assert.True(t, items[0].Online)
	assert.Equal(t, []string{`C:/work/demo`, `C:/work/other`}, items[0].Folders)
	assert.Equal(t, int64(1), items[0].RunningSessions, "只数 state=running：idle 与 ended 都不在计数里")

	// 另一个没有代理的用户：空数组（不是 null）。
	otherAccess := k.NewUser("proxies-empty@example.com", "pw-12345678")
	st, env = k.DoJSON(http.MethodGet, "/api/v1/agent/proxies", otherAccess, nil)
	require.Equal(t, http.StatusOK, st)
	assert.JSONEq(t, `[]`, string(env.Data))
}

// 票 36：代理离线后快照保留最后上报的指纹与签名档位——离线条目 fp 非空、
// online=false（白名单与档位同源保留）；从未上报过的 Token（如探活代理）
// 保持空值。网页签名态据此跨断线稳定：重启代理后窗口期的第一条消息带签名
// 发出，不再被 require_signed=all 拒绝（票 32 E2E 实测的误导性拒绝）。
func TestAgentProxies_OfflineEntryKeepsLastAnnouncedSnapshot(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "offline-fp@example.com")
	// 对照行：从未连接上报过的代理 Token（另一个属主，走它自己的面板）。
	ghostAccess, _, ghostPublicID, _, _ := newAgentUser(t, k, "offline-ghost@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "whitelist.announce", Seq: 1,
		Folders:       []string{`C:/work/demo`, `C:/work/other`},
		ClaudeVersion: "2.1.91", ProxyFP: "fp-machine-a", RequireSigned: "all", Paused: true})
	waitAnnounced(t, k, tokenID)

	type proxyRow struct {
		AgentID       string   `json:"agent_id"`
		Online        bool     `json:"online"`
		Folders       []string `json:"folders"`
		ProxyFP       string   `json:"proxy_fp"`
		RequireSigned string   `json:"require_signed"`
		Paused        bool     `json:"paused"`
	}
	readProxies := func(access string) []proxyRow {
		t.Helper()
		st, env := k.DoJSON(http.MethodGet, "/api/v1/agent/proxies", access, nil)
		require.Equal(t, http.StatusOK, st)
		var items []proxyRow
		require.NoError(t, json.Unmarshal(env.Data, &items))
		return items
	}

	// 在线：fp/require_signed/paused 照常展示。
	online := readProxies(access)
	require.Len(t, online, 1)
	assert.Equal(t, publicID, online[0].AgentID)
	assert.True(t, online[0].Online)
	assert.Equal(t, "fp-machine-a", online[0].ProxyFP)
	assert.Equal(t, "all", online[0].RequireSigned)
	assert.True(t, online[0].Paused, "在线条目带最后上报的急停状态（票 27）")

	// 代理下线：online=false，最后上报的快照保留。
	_ = ws.Close(websocket.StatusNormalClosure, "agent quit")
	require.Eventually(t, func() bool {
		return !k.Agents.Online(tokenID)
	}, 3*time.Second, 20*time.Millisecond, "代理连接应已下线")

	offline := readProxies(access)
	require.Len(t, offline, 1)
	assert.False(t, offline[0].Online, "离线条目 online=false（语义不变）")
	assert.Equal(t, "fp-machine-a", offline[0].ProxyFP, "离线条目保留最后上报的指纹（票 36）")
	assert.Equal(t, "all", offline[0].RequireSigned, "离线条目保留最后的签名档位（票 36）")
	assert.True(t, offline[0].Paused, "离线条目保留最后的急停状态（票 36 快照保留）")
	assert.Equal(t, []string{`C:/work/demo`, `C:/work/other`}, offline[0].Folders, "离线条目保留最后上报的白名单（票 36）")

	// 从未上报过的 Token：快照空值（fp 空 → 网页按未配对待，不能凭空出现）。
	ghost := readProxies(ghostAccess)
	require.Len(t, ghost, 1)
	assert.Equal(t, ghostPublicID, ghost[0].AgentID)
	assert.False(t, ghost[0].Online)
	assert.Empty(t, ghost[0].ProxyFP, "从未上报的 Token 没有指纹")
	assert.Empty(t, ghost[0].RequireSigned, "从未上报的 Token 没有档位")
	assert.Empty(t, ghost[0].Folders, "从未上报的 Token 没有白名单")
}

// 新建远程会话：服务端预分配 UUID 会话键，落行后经代理通道下发 session.start，
// 回应 claude_session_id 是会话行 ID（前端拿它拼 /sessions/{id}）。
func TestAgentCreateSession_StartsAndReturnsRowID(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "create@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID, "folder": remoteFolder, "text": "第一条远程消息",
	})
	require.Equal(t, http.StatusOK, st, "创建应 200：%+v", env.Error)
	var created struct {
		ClaudeSessionID string `json:"claude_session_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.NotEmpty(t, created.ClaudeSessionID)

	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.start", f.Type)
	assert.Equal(t, remoteFolder, f.Cwd)
	assert.Equal(t, "第一条远程消息", f.Text)
	assert.Equal(t, created.ClaudeSessionID, f.SessionRowID, "回应的键是会话行 ID")
	_, err = uuid.Parse(f.ClaudeSessionID)
	require.NoError(t, err, "claude 会话键必须是 UUID（--session-id 要求）")

	var row model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&row).Error)
	assert.Equal(t, userID, row.UserID)
	assert.Equal(t, tokenID, row.APITokenID)
	assert.Equal(t, f.ClaudeSessionID, row.SessionKey)
	assert.Equal(t, remoteFolder, row.CWD)
	assert.Equal(t, "demo", row.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateRunning, row.State)
	assert.Empty(t, row.AgentID, "代理托管行不记 agent_id（票 02 惯例）")
}

// 新建的拒绝矩阵：白名单外目录 409、代理离线 409、空白文本 400、别人的
// 代理 404。
func TestAgentCreateSession_Rejects(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "create-reject@example.com")

	// 代理离线：即使白名单之前上报过，当前没有连接也 409。
	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID, "folder": remoteFolder, "text": "离线消息",
	})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 白名单外目录 409。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID, "folder": `C:/work/not-listed`, "text": "越界",
	})
	require.Equal(t, http.StatusConflict, st)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 空白文本 400。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID, "folder": remoteFolder, "text": "   ",
	})
	require.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 别人的代理（不属于当前用户）404。
	otherAccess := k.NewUser("create-reject-other@example.com", "pw-12345678")
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", otherAccess, map[string]any{
		"agent_id": publicID, "folder": remoteFolder, "text": "偷用",
	})
	require.Equal(t, http.StatusNotFound, st)
	assert.Equal(t, "not_found", env.Error.Code)

	var count int64
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("api_token_id = ?", tokenID).Count(&count).Error)
	assert.Zero(t, count, "被拒绝的创建不得留下孤儿行")
}

// 原地续开（fork=false）：按 (属主, 代理 Token, session_key) 找行，不经代理
// 重写会话键；running 行拒绝（两个进程不能写同一 transcript）。
func TestAgentResumeSession_OpaqueResumeAndConflict(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "resume@example.com")
	seedAgentTokenSession(t, k, userID, "row-resume", "orig-sid", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-resume").
		Update("state", model.ClaudeSessionStateIdle).Error)
	seedAgentTokenSession(t, k, userID, "row-busy", "busy-sid", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "orig-sid", "fork": false,
	})
	require.Equal(t, http.StatusOK, st, "原地续开应 200：%+v", env.Error)
	var created struct {
		ClaudeSessionID string `json:"claude_session_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	assert.Equal(t, "row-resume", created.ClaudeSessionID, "原地续开回原行 ID")

	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "orig-sid", f.ClaudeSessionID)
	assert.False(t, f.Fork)
	assert.Equal(t, "row-resume", f.SessionRowID)

	// running 行 409 conflict（避免并发写同一 transcript）。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "busy-sid", "fork": false,
	})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "conflict", env.Error.Code)

	// 未记录的会话 404。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "ghost-sid", "fork": false,
	})
	require.Equal(t, http.StatusNotFound, st)
	assert.Equal(t, "not_found", env.Error.Code)
}

// 分叉续开（fork=true）：源行可以是 hook 记录的终端交互会话（不属于代理
// Token），新建代理托管的目标行，代理 --fork-session 出新键落回目标行。
func TestAgentResumeSession_ForkCreatesTargetRow(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "fork@example.com")
	hookPlain := k.CreateAPIToken("本机 hook")
	hookTokenID := agentTokenRowID(t, k, hookPlain[len("hermes_"):][:12])
	seedAgentTokenSession(t, k, userID, "row-term", "term-sid", hookTokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-term").
		Update("state", model.ClaudeSessionStateEnded).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "term-sid", "fork": true,
	})
	require.Equal(t, http.StatusOK, st, "分叉续开应 200：%+v", env.Error)
	var created struct {
		ClaudeSessionID string `json:"claude_session_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.NotEmpty(t, created.ClaudeSessionID)
	assert.NotEqual(t, "row-term", created.ClaudeSessionID, "分叉续开新建目标行")

	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "term-sid", f.ClaudeSessionID, "源会话键来自 hook 记录的行")
	assert.True(t, f.Fork)
	assert.Equal(t, created.ClaudeSessionID, f.SessionRowID)

	var target model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&target).Error)
	assert.Equal(t, tokenID, target.APITokenID)
	assert.Equal(t, remoteFolder, target.CWD, "目标行沿用源行 cwd（跨目录 resume 失败）")
	assert.NotEqual(t, "term-sid", target.SessionKey, "目标行先占一个临时 UUID，分叉新键由 session.state 落回")
	_, err = uuid.Parse(target.SessionKey)
	require.NoError(t, err)
	assert.Equal(t, model.ClaudeSessionStateRunning, target.State)

	// 未被 Hermes 记录的终端会话无法分叉（不知道 cwd）→ 404。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "unrecorded-sid", "fork": true,
	})
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
}

// 票 19：无 Hermes 行的终端 transcript 会话（可续开列表的常客）必须真的能
// 续——fork=true 且请求带 folder（可续开扫描结果的归属目录）时，服务器以
// 请求里的 session_id 为源 claude 会话键、folder 为 cwd 建目标行并下发
// session.resume，不再要求源行存在。folder 不在白名单子树 409；缺 folder
// 维持既有 404 文案；有源行的分叉续开行为不变（回归在上方 Fork 用例）。
func TestAgentResumeSession_ForkWithoutRecordResumesFromFolder(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "fork-folder@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 无行 + folder：直接续开成功，代理拿到源 sid 与 folder。
	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "unrecorded-sid", "fork": true, "folder": remoteFolder,
	})
	require.Equal(t, http.StatusOK, st, "无行+folder 应分叉成功：%+v", env.Error)
	var created struct {
		ClaudeSessionID string `json:"claude_session_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.NotEmpty(t, created.ClaudeSessionID)

	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "unrecorded-sid", f.ClaudeSessionID, "源会话键就是请求里的 session_id")
	assert.True(t, f.Fork)
	assert.Equal(t, remoteFolder, f.Cwd, "源目录就是请求里的 folder")
	assert.Equal(t, created.ClaudeSessionID, f.SessionRowID)

	var target model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&target).Error)
	assert.Equal(t, userID, target.UserID)
	assert.Equal(t, tokenID, target.APITokenID)
	assert.Equal(t, remoteFolder, target.CWD, "目标行 cwd=folder（跨目录 resume 失败）")
	assert.Equal(t, "demo", target.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateRunning, target.State)
	assert.NotEqual(t, "unrecorded-sid", target.SessionKey, "目标行先占临时 UUID，分叉新键由 session.state 落回")
	_, err = uuid.Parse(target.SessionKey)
	require.NoError(t, err)

	// folder 不在白名单子树：409，不下发帧。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "unrecorded-sid", "fork": true, "folder": `C:/elsewhere`,
	})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 缺 folder：无行路径没有 cwd 可用 → 404 既有文案（not_found）。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "unrecorded-sid", "fork": true,
	})
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	// 拒绝路径不得留下任何行：成功用例的目标行之外一条都没有。
	var count int64
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("api_token_id = ?", tokenID).Count(&count).Error)
	assert.Equal(t, int64(1), count, "只有成功用例的目标行")
}

// 票 19 方案 C：接管模式（mode=takeover）全链路——代理托管行原地续开（回
// 原行 ID）；hook 终端行接管建 session_key=源键的新行；无行+folder+takeover
// 建单线行；mode 显式给值时覆盖旧 fork 布尔；未知值 400；缺省（只发 fork
// 布尔）行为不变（上方两用例即缺省路径）。
func TestAgentResumeSession_TakeoverModes(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "takeover@example.com")
	// 代理托管行（已结束，可原地接管）与 hook 记录的终端行。
	seedAgentTokenSession(t, k, userID, "row-owned", "owned-sid", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-owned").
		Update("state", model.ClaudeSessionStateEnded).Error)
	hookPlain := k.CreateAPIToken("本机 hook")
	hookTokenID := agentTokenRowID(t, k, hookPlain[len("hermes_"):][:12])
	seedAgentTokenSession(t, k, userID, "row-hook", "hook-sid", hookTokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-hook").
		Update("state", model.ClaudeSessionStateEnded).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 有行+takeover（代理托管行）：原地续开回原行 ID，帧 fork=false。
	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "owned-sid", "mode": "takeover",
	})
	require.Equal(t, http.StatusOK, st, "代理托管行接管应 200：%+v", env.Error)
	var created struct {
		ClaudeSessionID string `json:"claude_session_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	assert.Equal(t, "row-owned", created.ClaudeSessionID, "原地接管回原行 ID")

	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "owned-sid", f.ClaudeSessionID)
	assert.False(t, f.Fork, "接管帧不带 fork")
	assert.Equal(t, "row-owned", f.SessionRowID)
	assert.Equal(t, remoteFolder, f.Cwd)

	// 有行+takeover（hook 终端行）：建 session_key=源键的新目标行，帧 fork=false。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "hook-sid", "mode": "takeover",
	})
	require.Equal(t, http.StatusOK, st, "hook 终端行接管应 200：%+v", env.Error)
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.NotEqual(t, "row-hook", created.ClaudeSessionID, "终端接管新建代理托管的目标行")

	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "hook-sid", f.ClaudeSessionID)
	assert.False(t, f.Fork, "接管帧不带 fork")
	assert.Equal(t, created.ClaudeSessionID, f.SessionRowID)

	var target model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&target).Error)
	assert.Equal(t, tokenID, target.APITokenID)
	assert.Equal(t, "hook-sid", target.SessionKey, "接管单线：目标行 session_key=源键")
	assert.Equal(t, remoteFolder, target.CWD, "cwd 沿用源行（跨目录 resume 失败）")

	// 无行+folder+takeover：目标行 session_key=源键，cwd=folder，帧 fork=false。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "ghost-sid", "mode": "takeover", "folder": remoteFolder,
	})
	require.Equal(t, http.StatusOK, st, "无行+folder+takeover 应 200：%+v", env.Error)
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.NotEmpty(t, created.ClaudeSessionID)

	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.resume", f.Type)
	assert.Equal(t, "ghost-sid", f.ClaudeSessionID, "源会话键就是请求里的 session_id")
	assert.False(t, f.Fork, "接管帧不带 fork")
	assert.Equal(t, created.ClaudeSessionID, f.SessionRowID)
	assert.Equal(t, remoteFolder, f.Cwd, "源目录就是请求里的 folder")

	var ghost model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", created.ClaudeSessionID).First(&ghost).Error)
	assert.Equal(t, "ghost-sid", ghost.SessionKey, "接管单线：无行路径目标行 session_key=源键")
	assert.Equal(t, remoteFolder, ghost.CWD)

	// mode 显式给值时覆盖旧 fork 布尔：fork=true + mode=takeover 仍原地接管
	// （用另一条无行 sid，上一条 ghost-sid 已被接管成 running 行 → 409 冲突，
	// 这本身就是接管的并发写保护在起作用）。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "ghost2-sid", "fork": true, "mode": "takeover", "folder": remoteFolder,
	})
	require.Equal(t, http.StatusOK, st, "mode 优先用例应 200：%+v", env.Error)
	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.False(t, f.Fork, "mode 优先于旧 fork 布尔")

	// mode 未知值 400 validation_failed。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "ghost3-sid", "mode": "wat",
	})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
}

// 票 20：resume 帧的历史回填标记——目标行当前没有任何 agent 消息时带
// import_history: true（代理据此回填本机 transcript 历史）；行上已有消息
// （回填过或有真实对话）不带，agent 重启重复 resume 不产生重复回填。
func TestAgentResumeSession_ImportHistoryFlag(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "import-history@example.com")
	seedAgentTokenSession(t, k, userID, "row-fresh", "fresh-sid", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-fresh").
		Update("state", model.ClaudeSessionStateEnded).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 无消息的行：resume 帧带 import_history（回填触发）。
	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "fresh-sid", "mode": "takeover",
	})
	require.Equal(t, http.StatusOK, st, "接管应 200：%+v", env.Error)
	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.True(t, f.ImportHistory, "目标行无消息 → resume 帧带 import_history")

	// 代理回填（模拟）：按线上 messages.append 形态上传一条历史消息。
	writeAgentFrame(t, ws, agentFrame{
		Type: "messages.append", Seq: 2, ClaudeSessionID: "row-fresh",
		Messages: []agentIncomingMsg{{Role: "user", ContentType: "text", Text: "历史消息", CreatedAt: "2026-12-13T00:00:00Z"}},
	})
	// append 经代理读循环异步落库：等消息真的进了库再断言后续 resume 的
	// 标记（HTTP resume 与读循环没有顺序保证，直接跟上会竞态）。
	require.Eventually(t, func() bool {
		var count int64
		require.NoError(t, k.DB.Model(&model.AgentMessage{}).
			Where("claude_session_id = ?", "row-fresh").Count(&count).Error)
		return count > 0
	}, 3*time.Second, 20*time.Millisecond, "上传的历史消息应已落库")

	// 同一行重复 resume：行上已有消息，帧不再带 import_history——幂等，
	// agent 重启后的重复 resume 不产生重复回填。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/resume", access, map[string]any{
		"agent_id": publicID, "session_id": "fresh-sid", "mode": "takeover",
	})
	require.Equal(t, http.StatusOK, st)
	f, err = readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	assert.False(t, f.ImportHistory, "目标行已有消息 → 不再触发回填")
	assert.Equal(t, "fresh-sid", f.ClaudeSessionID)
}

// 可续开查询：HTTP 等待 WS 往返；interactive 由服务端按“是否存在 purpose=agent
// Token 名下的同键会话行”计算，不采信代理上报。票 68：不再剔除 hook 归属的
// 条目，每条标注 conversation_id（有跟随行/本机行=规范行 ID，没有为 null）。
func TestAgentResumable_QueryReportAndInteractive(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "resumable@example.com")
	// 代理托管的会话行 → interactive=false（原地续开），conversation_id 是它。
	seedAgentTokenSession(t, k, userID, "row-agent-owned", "agent-sid", tokenID)
	// hook 记录的终端会话行 → interactive=true（必须分叉）；无跟随行但目录
	// 被该助手覆盖 → conversation_id 是本机行。
	hookPlain := k.CreateAPIToken("本机 hook")
	hookTokenID := agentTokenRowID(t, k, hookPlain[len("hermes_"):][:12])
	seedAgentTokenSession(t, k, userID, "row-hook-owned", "hook-sid", hookTokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	done := make(chan rawResult, 1)
	path := "/api/v1/agent/resumable?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(remoteFolder)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()

	f, err := readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err, "服务端应下发 resumable.query")
	assert.Equal(t, "resumable.query", f.Type)
	assert.NotEmpty(t, f.RequestID, "request_id 是查询与报告的关联键")
	assert.Equal(t, remoteFolder, f.Folder)

	writeAgentFrame(t, ws, agentFrame{
		Type: "resumable.report", Seq: 2, RequestID: f.RequestID, Folder: remoteFolder,
		Resumables: []agentResumable{
			{SessionID: "agent-sid", Folder: remoteFolder, DisplayName: "代理会话", Summary: "第一段", CreatedAt: "2026-12-09T10:00:00Z"},
			{SessionID: "hook-sid", Folder: remoteFolder, DisplayName: "终端会话", Summary: "第二段", CreatedAt: "2026-12-08T10:00:00Z"},
			{SessionID: "ghost-sid", Folder: remoteFolder, DisplayName: "未记录", Summary: "第三段", CreatedAt: "2026-12-07T10:00:00Z"},
		},
	})

	env := decodeEnvelope(t, <-done)
	require.True(t, env.Success)
	var items []struct {
		SessionID      string  `json:"session_id"`
		DisplayName    string  `json:"display_name"`
		Summary        string  `json:"summary"`
		CreatedAt      string  `json:"created_at"`
		Interactive    bool    `json:"interactive"`
		Folder         string  `json:"folder"`
		ConversationID *string `json:"conversation_id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 3, "票 68：hook 归属的条目不再剔除")
	assert.Equal(t, "agent-sid", items[0].SessionID)
	assert.False(t, items[0].Interactive, "代理托管的会话原地续开")
	assert.Equal(t, "代理会话", items[0].DisplayName)
	assert.Equal(t, "2026-12-09T10:00:00Z", items[0].CreatedAt)
	assert.Equal(t, remoteFolder, items[0].Folder, "folder 按报告逐条透传（票 13）")
	require.NotNil(t, items[0].ConversationID)
	assert.Equal(t, "row-agent-owned", *items[0].ConversationID)
	assert.True(t, items[1].Interactive, "hook 终端会话必须分叉")
	require.NotNil(t, items[1].ConversationID)
	assert.Equal(t, "row-hook-owned", *items[1].ConversationID, "只有本机行时规范行是本机行")
	assert.True(t, items[2].Interactive, "未记录的会话按终端交互会话处理")
	assert.Nil(t, items[2].ConversationID, "没有任何行的条目 conversation_id 为 null")
}

// 可续开查询的拒绝：白名单外目录 409，不下发查询帧。
func TestAgentResumable_RejectsFolderOutsideWhitelist(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "resumable-reject@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	path := "/api/v1/agent/resumable?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(`C:/nope`)
	st, env := k.DoJSON(http.MethodGet, path, access, nil)
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)
}

// 报告超时 → 504 agent_offline；迟到报告按 request_id 丢弃且不卡住后续查询
// （pending 表项在超时与投递两条路径都要清理）。
func TestAgentResumable_TimeoutAndLateReportCleanup(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.ResumableTimeout = 200 * time.Millisecond
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "resumable-timeout@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	path := "/api/v1/agent/resumable?agent_id=" + url.QueryEscape(publicID) + "&folder=" + url.QueryEscape(remoteFolder)
	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "resumable.query", f.Type)

	// 不回应：HTTP 按超时 504 返回。
	res := <-done
	env := decodeEnvelope(t, res)
	require.False(t, env.Success)
	require.NotNil(t, env.Error)
	assert.Equal(t, http.StatusGatewayTimeout, res.status, "等待代理报告超时按 504")
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 迟到报告：request_id 已不在表里，只记日志丢弃；seq 正常推进。
	writeAgentFrame(t, ws, agentFrame{
		Type: "resumable.report", Seq: 2, RequestID: f.RequestID, Folder: remoteFolder,
		Resumables: []agentResumable{{SessionID: "late-sid", Folder: remoteFolder}},
	})

	// 后续查询仍能正常完成（迟到帧没有破坏水位/留下卡住的表项）。
	done2 := make(chan rawResult, 1)
	go func() { done2 <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f2, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "resumable.query", f2.Type)
	assert.NotEqual(t, f.RequestID, f2.RequestID, "每次查询独立的 request_id")
	writeAgentFrame(t, ws, agentFrame{
		Type: "resumable.report", Seq: 3, RequestID: f2.RequestID, Folder: remoteFolder,
		Resumables: []agentResumable{{SessionID: "ok-sid", Folder: remoteFolder}},
	})
	res = <-done2
	require.Equal(t, http.StatusOK, res.status, "后续查询应成功：%s", string(res.body))
}

// TestAgentFollow_Flow 票 65 “看进展”的 HTTP 全链路：门槛（未通过邮箱安全
// 验证 403）、本机行与电脑条目两种定位都能 200 并下发 session.follow（不起
// 进程）、离线照建行回 online:false、详情字段与列表排除、二选一不成立 400。
func TestAgentFollow_Flow(t *testing.T) {
	k := stepUpKit(t)
	const email = "agent-follow@example.com"
	k.NewUser(email, "pw-12345678")

	// 建 purpose=agent 的接入码是高危操作：先通过邮箱安全验证。
	code := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	status, env = k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain := created.Token
	require.NotEmpty(t, plain)
	publicID := plain[len("hermes_"):][:12]
	tokenID := agentTokenRowID(t, k, publicID)
	userID := userIDByEmail(t, k, email)

	// 本机 hook 接入码与一条本机对话行。
	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])
	localKey := uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "local-follow-1", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: localKey, CWD: remoteFolder, ProjectName: "demo", Title: "本机标题",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)
	// 票 68 审查第 3、5 条：announce 触发一轮按助手的补齐，它会为已播种的
	// 本机行建跟随行并下发 session.follow。消费补齐帧后，后续的
	// readAgentFrame 只会读到显式 follow 的帧。
	var backfillFrame agentFrame
	require.Eventually(t, func() bool {
		f, err := readAgentFrame(t, ws)
		if err != nil {
			return false
		}
		backfillFrame = f
		return f.Type == "session.follow"
	}, 3*time.Second, 10*time.Millisecond, "补齐协程应下发 session.follow")
	_ = backfillFrame

	type followResult struct {
		FollowSessionID string `json:"follow_session_id"`
		Online          bool   `json:"online"`
	}
	postFollow := func(body map[string]any) (int, testkit.Envelope, followResult) {
		t.Helper()
		st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/follow", k.Token, body)
		var res followResult
		if st == http.StatusOK {
			require.NoError(t, json.Unmarshal(env.Data, &res))
		}
		return st, env, res
	}

	// 本机行模式：200、走 session.follow 帧（不起进程）、回跟随行 ID。
	st, env, local := postFollow(map[string]any{"agent_id": publicID, "local_session_id": "local-follow-1"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	assert.True(t, local.Online)
	require.NotEmpty(t, local.FollowSessionID)
	assert.NotEqual(t, "local-follow-1", local.FollowSessionID)

	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.follow", f.Type)
	assert.Equal(t, local.FollowSessionID, f.SessionRowID)
	assert.Equal(t, localKey, f.ClaudeSessionID)
	assert.Equal(t, remoteFolder, f.Cwd)
	assert.True(t, f.ImportHistory)

	// 详情字段：跟随行 view_only=true、follow_session_id=null；本机行带跟随行 ID。
	followDetail := sessionDetail(t, k, k.Token, local.FollowSessionID)
	assert.Equal(t, true, followDetail["view_only"])
	assert.Nil(t, followDetail["follow_session_id"])
	localDetail := sessionDetail(t, k, k.Token, "local-follow-1")
	assert.Equal(t, false, localDetail["view_only"])
	assert.Equal(t, local.FollowSessionID, localDetail["follow_session_id"])

	// 列表（任何 state）不含只读跟随行。
	items, meta := sessionsList(t, k, k.Token, "")
	require.Len(t, items, 1)
	assert.Equal(t, "local-follow-1", items[0]["id"])
	assert.Equal(t, float64(1), meta["total"])
	endedItems, _ := sessionsList(t, k, k.Token, "?state=ended")
	assert.Empty(t, endedItems)

	// 电脑条目模式：session_key + cwd。
	entryKey := uuid.NewString()
	st, env, entry := postFollow(map[string]any{
		"agent_id": publicID, "session_key": entryKey, "cwd": `C:/work/other`,
	})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	assert.True(t, entry.Online)
	require.NotEmpty(t, entry.FollowSessionID)

	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.follow", f.Type)
	assert.Equal(t, entry.FollowSessionID, f.SessionRowID)
	assert.Equal(t, entryKey, f.ClaudeSessionID)
	assert.Equal(t, `C:/work/other`, f.Cwd)
	assert.True(t, f.ImportHistory)

	entryDetail := sessionDetail(t, k, k.Token, entry.FollowSessionID)
	assert.Equal(t, true, entryDetail["view_only"])
	assert.Nil(t, entryDetail["follow_session_id"])
	assert.Equal(t, "other", entryDetail["project_name"])

	// 离线：照建行、不发帧、回 online:false。
	_ = ws.Close(websocket.StatusNormalClosure, "agent quit")
	require.Eventually(t, func() bool {
		return !k.Agents.Online(tokenID)
	}, 3*time.Second, 20*time.Millisecond, "代理连接应已下线")
	offlineKey := uuid.NewString()
	st, env, offline := postFollow(map[string]any{
		"agent_id": publicID, "session_key": offlineKey, "cwd": remoteFolder,
	})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	assert.False(t, offline.Online)
	require.NotEmpty(t, offline.FollowSessionID)
	offlineDetail := sessionDetail(t, k, k.Token, offline.FollowSessionID)
	assert.Equal(t, true, offlineDetail["view_only"])

	// 二选一不成立：400 validation_failed。
	st, env, _ = postFollow(map[string]any{"agent_id": publicID})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	st, env, _ = postFollow(map[string]any{
		"agent_id": publicID, "local_session_id": "local-follow-1",
		"session_key": uuid.NewString(), "cwd": remoteFolder,
	})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 邮箱安全验证未通过（主动上锁）：403 step_up_required。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	st, env, _ = postFollow(map[string]any{"agent_id": publicID, "local_session_id": "local-follow-1"})
	require.Equal(t, http.StatusForbidden, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
}
