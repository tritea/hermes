// 列表分页与目录索引的 HTTP 契约用例（票 43，spec 决策 50 及增补）：
// 两个参数都不给 = 旧数组；给任一参数 = {items,total,offset,limit}
// （offset 默认 0，limit 默认 50、夹在 1..200）；total 在旧代理不带时回退
// 为本页条数；folders 端点走同一校验链与等待/超时模式。
package http_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// resumablePath 拼可续开查询路径。
func resumablePath(publicID, extra string) string {
	return "/api/v1/agent/resumable?agent_id=" + url.QueryEscape(publicID) +
		"&folder=" + url.QueryEscape(remoteFolder) + extra
}

// TestAgentResumable_LegacyArrayWithoutParams ⑥：不带 offset/limit 时保持
// 旧数组形态（未刷新的旧前端照常工作），查询帧也不带分页参数。
func TestAgentResumable_LegacyArrayWithoutParams(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "paging-legacy@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, resumablePath(publicID, ""), access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "resumable.query", f.Type)
	assert.Equal(t, 0, f.Offset)
	assert.Equal(t, 0, f.Limit, "旧形态不分页：limit=0 表示整份")

	writeAgentFrame(t, ws, agentFrame{Type: "resumable.report", Seq: 2, RequestID: f.RequestID,
		Resumables: []agentResumable{{SessionID: "a"}, {SessionID: "b"}}})
	res := <-done
	require.Equal(t, http.StatusOK, res.status)
	env := decodeEnvelope(t, res)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(string(env.Data)), "["), "旧形态回数组")
	var items []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &items))
	assert.Len(t, items, 2)
}

// TestAgentResumable_PagedObjectAndClamp ⑥：给参数回对象；offset 默认 0、
// limit 默认 50、上限夹到 200；total 透传；旧代理不带 total 时回退本页条数；
// subtree=0 下发 false。
func TestAgentResumable_PagedObjectAndClamp(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "paging-object@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 只给 offset：limit 默认 50。
	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, resumablePath(publicID, "&offset=0"), access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 50, f.Limit, "limit 默认 50")
	require.NotNil(t, f.Subtree)
	assert.True(t, *f.Subtree, "缺省子树扫描")
	writeAgentFrame(t, ws, agentFrame{Type: "resumable.report", Seq: 2, RequestID: f.RequestID,
		Total: 3, Resumables: []agentResumable{{SessionID: "a"}, {SessionID: "b"}}})
	res := <-done
	var page struct {
		Items     []map[string]any `json:"items"`
		Total     int              `json:"total"`
		Offset    int              `json:"offset"`
		Limit     int              `json:"limit"`
		Stale     bool             `json:"stale"`
		ScannedAt string           `json:"scanned_at"`
	}
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, res).Data, &page))
	assert.Len(t, page.Items, 2)
	assert.Equal(t, 3, page.Total, "total 取代理报告的扫描总数")
	assert.Equal(t, 0, page.Offset)
	assert.Equal(t, 50, page.Limit)
	assert.False(t, page.Stale, "在线扫描 stale=false")
	assert.NotEmpty(t, page.ScannedAt, "分页回应带本次扫描时刻（票 68）")
	assert.Contains(t, page.Items[0], "conversation_id", "每条带 conversation_id（没有为 null）")

	// limit 超上限夹到 200；subtree=0 下发 false；旧代理不带 total → 本页条数。
	done = make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodGet, resumablePath(publicID, "&limit=999&subtree=0"), access, nil)
	}()
	f, err = readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 200, f.Limit, "limit 上限 200")
	require.NotNil(t, f.Subtree)
	assert.False(t, *f.Subtree, "subtree=0 表示精确目录")
	writeAgentFrame(t, ws, agentFrame{Type: "resumable.report", Seq: 3, RequestID: f.RequestID,
		Resumables: []agentResumable{{SessionID: "a"}}})
	res = <-done
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, res).Data, &page))
	assert.Equal(t, 1, page.Total, "旧代理不带 total 时回退为本页条数")
}

// TestAgentDirs_PagedObject ⑥：dirs 与 resumable 同一分页约定。
func TestAgentDirs_PagedObject(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "paging-dirs@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	path := "/api/v1/agent/dirs?agent_id=" + url.QueryEscape(publicID) +
		"&folder=" + url.QueryEscape(remoteFolder) + "&offset=0&limit=1"
	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "dir.list", f.Type)
	assert.Equal(t, 1, f.Limit)
	writeAgentFrame(t, ws, agentFrame{Type: "dir.report", Seq: 2, RequestID: f.RequestID,
		Total: 2, Dirs: []agentDir{{Name: "a", Path: `C:/work/demo/a`}}})
	res := <-done
	var page struct {
		Items  []map[string]any `json:"items"`
		Total  int              `json:"total"`
		Offset int              `json:"offset"`
		Limit  int              `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, res).Data, &page))
	assert.Len(t, page.Items, 1)
	assert.Equal(t, 2, page.Total)
	assert.Equal(t, 1, page.Limit)
}

// TestAgentFolders_RoundTripAndOffline 增补：folders 端点全链路
// [{folder,count}]；离线代理 409 agent_offline。
func TestAgentFolders_RoundTripAndOffline(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "folders@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	done := make(chan rawResult, 1)
	path := "/api/v1/agent/folders?agent_id=" + url.QueryEscape(publicID)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err, "服务端应下发 folders.query")
	assert.Equal(t, "folders.query", f.Type)
	assert.NotEmpty(t, f.RequestID)

	writeAgentFrame(t, ws, agentFrame{Type: "folders.report", Seq: 2, RequestID: f.RequestID,
		FolderInfos: []agentFolderInfo{
			{Folder: `C:/work/demo`, Count: 3},
			{Folder: `C:/work/demo/sub`, Count: 1},
		}})
	var items []struct {
		Folder string `json:"folder"`
		Count  int    `json:"count"`
	}
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, <-done).Data, &items))
	require.Len(t, items, 2)
	assert.Equal(t, "C:/work/demo", items[0].Folder)
	assert.Equal(t, 3, items[0].Count)
	assert.Equal(t, 1, items[1].Count)

	// 掉线后：409 agent_offline。
	ws.CloseNow()
	require.Eventually(t, func() bool {
		st, env := k.DoJSON(http.MethodGet, path, access, nil)
		return st == http.StatusConflict && env.Error != nil && env.Error.Code == "agent_offline"
	}, 5*time.Second, 20*time.Millisecond, "离线应回 409 agent_offline")
}

// TestAgentFolders_Timeout 增补：代理不回报 → 504 agent_offline（与其余
// 列表查询同一等待上限）。
func TestAgentFolders_Timeout(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.ResumableTimeout = 150 * time.Millisecond
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "folders-timeout@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	path := "/api/v1/agent/folders?agent_id=" + url.QueryEscape(publicID)
	done := make(chan rawResult, 1)
	go func() { done <- doRawJSON(k, http.MethodGet, path, access, nil) }()
	f, err := readAgentFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "folders.query", f.Type)

	res := <-done
	assert.Equal(t, http.StatusGatewayTimeout, res.status)
	assert.Equal(t, "agent_offline", decodeEnvelope(t, res).Error.Code)
}
