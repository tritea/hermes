// 对话列表与详情 conversation 块的黑盒用例（票 68 §2.1、§2.3）：登录门槛、
// 助手不存在 404、归并（本机行 + 跟随行一条且规范行是跟随行；只有本机行
// 规范行是本机行；子代理单独成条）、open/folder 过滤、分页，以及详情里
// 没有网页行时 agent_id 按目录覆盖归属反查（主会话补充）。
package http_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

type conversationItem struct {
	ID             string         `json:"id"`
	SessionKey     string         `json:"session_key"`
	CWD            string         `json:"cwd"`
	ProjectName    string         `json:"project_name"`
	Title          string         `json:"title"`
	DisplayName    string         `json:"display_name"`
	ShortKey       string         `json:"short_key"`
	SubAgent       bool           `json:"sub_agent"`
	WebSessionID   *string        `json:"web_session_id"`
	LocalSessionID *string        `json:"local_session_id"`
	ViewOnly       bool           `json:"view_only"`
	State          string         `json:"state"`
	Pending        int64          `json:"pending_requests"`
	Driver         map[string]any `json:"driver"`
	CreatedAt      string         `json:"created_at"`
}

func listConversations(t *testing.T, k *testkit.Kit, token, publicID, extra string) ([]conversationItem, map[string]any) {
	t.Helper()
	path := "/api/v1/agent/conversations?agent_id=" + url.QueryEscape(publicID) + extra
	st, env := k.DoJSON(http.MethodGet, path, token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data struct {
		Items []conversationItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data.Items, env.Meta
}

func conversationByID(items []conversationItem) map[string]conversationItem {
	out := make(map[string]conversationItem, len(items))
	for _, it := range items {
		out[it.ID] = it
	}
	return out
}

func seedConversationSession(t *testing.T, k *testkit.Kit, row model.ClaudeSession) {
	t.Helper()
	now := time.Now().UTC()
	if row.State == "" {
		row.State = model.ClaudeSessionStateIdle
	}
	if row.FirstSeenAt.IsZero() {
		row.FirstSeenAt = now
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	}
	if row.LastEventAt == nil {
		row.LastEventAt = &now
	}
	require.NoError(t, k.DB.Create(&row).Error)
}

// TestAgentConversations_AuthValidationAndNotFound 登录门槛、agent_id 必填
// 与助手不存在 404。
func TestAgentConversations_AuthValidationAndNotFound(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("conv-auth@example.com", "pw-12345678")

	st, _ := k.DoJSON(http.MethodGet, "/api/v1/agent/conversations?agent_id=x", "", nil)
	assert.Equal(t, http.StatusUnauthorized, st, "未登录 401")

	st, env := k.DoJSON(http.MethodGet, "/api/v1/agent/conversations", access, nil)
	assert.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeValidationFailed, env.Error.Code, "agent_id 必填")

	st, env = k.DoJSON(http.MethodGet, "/api/v1/agent/conversations?agent_id=no-such-agent", access, nil)
	assert.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
}

// TestAgentConversations_OwnershipMergeFiltersAndPaging 归属与归并、open 与
// folder 过滤、分页，以及详情 conversation 块（agent_id 覆盖归属）。
func TestAgentConversations_OwnershipMergeFiltersAndPaging(t *testing.T) {
	rec := testkit.NewLogRecorder()
	k := testkit.New(t, testkit.Options{Log: rec.Logger()})
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "conv-list@example.com")
	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)
	// 票 68 审查第 5 条：announce 会触发一轮按助手的补齐；先等这一轮跑完
	// 再播种，避免补齐协程与用例播种竞态。
	require.Eventually(t, func() bool {
		return strings.Contains(rec.Output(), "follow backfill finished")
	}, 3*time.Second, 10*time.Millisecond, "首次白名单后的补齐轮次应已结束")

	now := time.Now().UTC()
	// 1) 本机行 + 只读跟随行：应归并成一条，规范行是跟随行。
	followKey := uuid.NewString()
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "local-follow", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: followKey, CWD: remoteFolder, ProjectName: "demo", Title: "跟随标题",
		State: model.ClaudeSessionStateRunning,
	})
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-follow", UserID: userID, APITokenID: tokenID,
		SessionKey: followKey, CWD: remoteFolder, ProjectName: "demo", Title: "跟随标题",
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		ViewOnly: true, FollowsSessionID: "local-follow",
	})
	// 2) 只有本机行：规范行是本机行。
	localOnlyKey := uuid.NewString()
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "local-only", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: localOnlyKey, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateIdle,
	})
	// 3) 子代理行：单独成条（即使共享会话键）。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-sub", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: localOnlyKey, AgentID: "agent-sub-1", CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	})
	// 4) 网页开的远程对话（未结束、在跑）。
	webOnlyKey := uuid.NewString()
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-web", UserID: userID, APITokenID: tokenID,
		SessionKey: webOnlyKey, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	})
	// 5) 目录不在助手允许文件夹内且无跟随行的本机行：不进列表。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "local-outside", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: uuid.NewString(), CWD: `C:/outside`, ProjectName: "outside",
		State: model.ClaudeSessionStateRunning,
	})

	items, meta := listConversations(t, k, access, publicID, "&limit=100")
	require.Len(t, items, 4, "四条对话（归并后不重复、范围外不进、子代理单独成条）")
	assert.Equal(t, float64(4), meta["total"])
	assert.Equal(t, float64(1), meta["page"])
	assert.Equal(t, float64(100), meta["limit"])

	byID := conversationByID(items)
	followConv, ok := byID["row-follow"]
	require.True(t, ok, "本机行 + 跟随行归并成一条，规范行是跟随行")
	require.NotNil(t, followConv.WebSessionID)
	assert.Equal(t, "row-follow", *followConv.WebSessionID)
	require.NotNil(t, followConv.LocalSessionID)
	assert.Equal(t, "local-follow", *followConv.LocalSessionID)
	assert.True(t, followConv.ViewOnly)
	assert.Equal(t, model.ConversationDriverLocalRunning, followConv.Driver["state"], "电脑上的窗口在跑")
	assert.Equal(t, true, followConv.Driver["agent_online"])
	assert.Equal(t, "跟随标题", followConv.DisplayName)
	assert.Equal(t, remoteFolder, followConv.CWD)
	assert.Equal(t, "demo", followConv.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateEnded, followConv.State, "state 取规范行校正后的值")

	localConv, ok := byID["local-only"]
	require.True(t, ok, "只有本机行时规范行是本机行")
	assert.Nil(t, localConv.WebSessionID)
	require.NotNil(t, localConv.LocalSessionID)
	assert.Equal(t, "local-only", *localConv.LocalSessionID)
	assert.Equal(t, model.ConversationDriverNone, localConv.Driver["state"])

	subConv, ok := byID["row-sub"]
	require.True(t, ok, "子代理行单独成条")
	assert.True(t, subConv.SubAgent)
	require.NotNil(t, subConv.LocalSessionID)
	assert.Equal(t, "row-sub", *subConv.LocalSessionID)

	webConv, ok := byID["row-web"]
	require.True(t, ok)
	assert.False(t, webConv.ViewOnly)
	assert.Nil(t, webConv.LocalSessionID)
	assert.Equal(t, model.ConversationDriverWebRunning, webConv.Driver["state"], "网页这边在跑")
	require.NotNil(t, webConv.WebSessionID)
	assert.Equal(t, "row-web", *webConv.WebSessionID)

	// open=1：只取网页行未结束的（row-web）。
	openItems, openMeta := listConversations(t, k, access, publicID, "&open=1")
	require.Len(t, openItems, 1)
	assert.Equal(t, "row-web", openItems[0].ID)
	assert.Equal(t, float64(1), openMeta["total"])

	// folder 过滤：精确匹配只回该目录的（不含范围外的本机行）。
	folderItems, folderMeta := listConversations(t, k, access, publicID, "&folder="+url.QueryEscape(remoteFolder))
	require.Len(t, folderItems, 4)
	assert.Equal(t, float64(4), folderMeta["total"])
	otherItems, _ := listConversations(t, k, access, publicID, "&folder="+url.QueryEscape(`C:/work/other`))
	assert.Empty(t, otherItems)

	// 分页：limit=2 两页、total 保持过滤后的总数、无重复。
	page1, meta1 := listConversations(t, k, access, publicID, "&page=1&limit=2")
	page2, meta2 := listConversations(t, k, access, publicID, "&page=2&limit=2")
	require.Len(t, page1, 2)
	require.Len(t, page2, 2)
	assert.Equal(t, float64(4), meta1["total"])
	assert.Equal(t, float64(4), meta2["total"])
	assert.NotEqual(t, page1[0].ID, page2[0].ID)
	assert.NotEqual(t, page1[1].ID, page2[1].ID)

	// 详情 conversation 块：传本机行与跟随行得到同一份块。
	localDetail := sessionDetail(t, k, access, "local-follow")
	followDetail := sessionDetail(t, k, access, "row-follow")
	localConvBlock := localDetail["conversation"].(map[string]any)
	followConvBlock := followDetail["conversation"].(map[string]any)
	assert.Equal(t, followConvBlock, localConvBlock, "任一成员行 ID 得到同一份 conversation 块")
	assert.Equal(t, "row-follow", localConvBlock["id"])
	assert.Equal(t, publicID, localConvBlock["agent_id"], "agent_id 由网页行接入码反查")
	assert.Equal(t, "row-follow", localConvBlock["web_session_id"])
	assert.Equal(t, "local-follow", localConvBlock["local_session_id"])
	assert.ElementsMatch(t, []any{"row-follow", "local-follow"}, localConvBlock["row_ids"])
	driverBlock := localConvBlock["driver"].(map[string]any)
	assert.Equal(t, model.ConversationDriverLocalRunning, driverBlock["state"])
	assert.Equal(t, true, driverBlock["agent_online"])
	assert.NotEmpty(t, driverBlock["updated_at"])
	for _, key := range []string{"id", "agent_id", "web_session_id", "local_session_id", "row_ids", "driver"} {
		assert.Contains(t, localConvBlock, key, "详情 conversation 块字段")
	}

	// 只有本机行的详情：主会话补充——agent_id 按目录覆盖归属反查（不是 null）。
	localOnlyDetail := sessionDetail(t, k, access, "local-only")
	localOnlyBlock := localOnlyDetail["conversation"].(map[string]any)
	assert.Equal(t, "local-only", localOnlyBlock["id"])
	assert.Equal(t, publicID, localOnlyBlock["agent_id"], "没有网页行时按目录覆盖归属反查 public_id")
	assert.Nil(t, localOnlyBlock["web_session_id"])
	assert.Equal(t, "local-only", localOnlyBlock["local_session_id"])
	assert.ElementsMatch(t, []any{"local-only"}, localOnlyBlock["row_ids"])
	assert.Equal(t, true, localOnlyBlock["driver"].(map[string]any)["agent_online"])

	// 没有任何助手覆盖目录的本机行：agent_id 才是 null、离线。
	outsideDetail := sessionDetail(t, k, access, "local-outside")
	outsideBlock := outsideDetail["conversation"].(map[string]any)
	assert.Nil(t, outsideBlock["agent_id"], "没有助手覆盖目录时 agent_id 为 null")
	assert.Equal(t, false, outsideBlock["driver"].(map[string]any)["agent_online"])
}

// TestAgentConversations_CrossUserIsolation 票 68 审查第 9 条：两个用户同
// 会话键、同目录字符串——用户 B 用 A 的 agent_id 调对话列表 404；各自列表
// 只看到自己的行，互不串。
func TestAgentConversations_CrossUserIsolation(t *testing.T) {
	k := testkit.New(t)
	accessA, _, publicA, tokenA, userA := newAgentUser(t, k, "conv-cross-a@example.com")
	hooksAPlain := k.CreateAPIToken("hook A")
	hooksATokenID := agentTokenRowID(t, k, hooksAPlain[len("hermes_"):][:12])
	accessB, _, publicB, tokenB, userB := newAgentUser(t, k, "conv-cross-b@example.com")
	hooksBPlain := k.CreateAPIToken("hook B")
	hooksBTokenID := agentTokenRowID(t, k, hooksBPlain[len("hermes_"):][:12])

	sharedKey := uuid.NewString()
	now := time.Now().UTC()
	seedPair := func(userID, hooksTokenID, agentTokenID, suffix string) {
		seedConversationSession(t, k, model.ClaudeSession{
			ID: "local-" + suffix, UserID: userID, APITokenID: hooksTokenID,
			SessionKey: sharedKey, CWD: remoteFolder, ProjectName: "demo",
			State: model.ClaudeSessionStateRunning,
		})
		seedConversationSession(t, k, model.ClaudeSession{
			ID: "web-" + suffix, UserID: userID, APITokenID: agentTokenID,
			SessionKey: sharedKey, CWD: remoteFolder, ProjectName: "demo",
			State: model.ClaudeSessionStateEnded, EndedAt: &now,
			ViewOnly: true, FollowsSessionID: "local-" + suffix,
		})
	}
	seedPair(userA, hooksATokenID, tokenA, "a")
	seedPair(userB, hooksBTokenID, tokenB, "b")

	itemsA, _ := listConversations(t, k, accessA, publicA, "&limit=100")
	require.Len(t, itemsA, 1)
	assert.Equal(t, "web-a", itemsA[0].ID)
	require.NotNil(t, itemsA[0].LocalSessionID)
	assert.Equal(t, "local-a", *itemsA[0].LocalSessionID)

	itemsB, _ := listConversations(t, k, accessB, publicB, "&limit=100")
	require.Len(t, itemsB, 1)
	assert.Equal(t, "web-b", itemsB[0].ID)
	require.NotNil(t, itemsB[0].LocalSessionID)
	assert.Equal(t, "local-b", *itemsB[0].LocalSessionID)

	// 用户 B 用用户 A 的 agent_id 调对话列表：404（代理不属当前用户）。
	path := "/api/v1/agent/conversations?agent_id=" + url.QueryEscape(publicA)
	st, env := k.DoJSON(http.MethodGet, path, accessB, nil)
	assert.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
}
