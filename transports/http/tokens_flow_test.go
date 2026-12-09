// Token 接口的黑盒用例：经 testkit 从真实装配一路打到响应包络。
package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// runTokenFlowSuite 是 Token 主流程的共用用例体（SQLite 与 PostgreSQL 各跑一遍）。
func runTokenFlowSuite(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("owner@example.com", "pw-12345678")

	// 创建：201，明文只在这一次出现。
	status, env := k.PostJSON("/api/v1/tokens", map[string]string{"name": "工作笔记本"})
	require.Equal(t, http.StatusCreated, status)
	require.True(t, env.Success)
	require.Nil(t, env.Error)
	var created struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Token     string `json:"token"`
		CreatedAt string `json:"created_at"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	require.Regexp(t, `^hermes_[A-Za-z0-9_-]{12}_[A-Za-z0-9_-]{40}$`, created.Token)
	assert.Equal(t, "工作笔记本", created.Name)
	assert.NotEmpty(t, created.ID)
	assert.NotEmpty(t, created.CreatedAt)

	// 列表：字段与 api.md 第 6 节一致，永远没有明文。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens", access, nil)
	require.Equal(t, http.StatusOK, status)
	require.True(t, env.Success)
	var items []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	item := items[0]
	assert.Equal(t, created.ID, item["id"])
	assert.Equal(t, "工作笔记本", item["name"])
	assert.NotEqual(t, created.Token, item["public_id"], "public_id 不是明文")
	assert.Nil(t, item["last_used_at"], "刚创建没有使用记录")
	assert.Nil(t, item["revoked_at"])
	// 值守策略默认值：关闭、全部事件接入、挂起 60 秒。
	assert.Equal(t, false, item["watch_mode"])
	assert.Equal(t, float64(300), item["stop_hold_seconds"])
	policy, ok := item["event_policy"].(map[string]any)
	require.True(t, ok, "event_policy 是对象: %T", item["event_policy"])
	assert.Equal(t, map[string]any{
		"permission-request": true,
		"stop":               true,
		"user-prompt-submit": true,
		"session-end":        true,
	}, policy)
	for key := range item {
		assert.Contains(t, []string{"id", "name", "public_id", "created_at", "last_used_at", "revoked_at",
			"watch_mode", "event_policy", "stop_hold_seconds", "purpose"}, key,
			"列表条目只有声明的字段，永远没有明文")
	}

	// hook-config：模板与说明，golden 形态（api.md 第 4、6 节）。events 清单
	// 带出两个附加提醒事件（非必需，票 P2-02）；默认未勾选时模板只含核心事件。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens/hook-config", access, nil)
	require.Equal(t, http.StatusOK, status)
	var cfg struct {
		PublicURL string `json:"public_url"`
		Note      string `json:"note"`
		Events    []struct {
			Key      string `json:"key"`
			Label    string `json:"label"`
			Required bool   `json:"required"`
		} `json:"events"`
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string            `json:"type"`
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
				Timeout int               `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
		Timeouts     map[string]int `json:"timeouts"`
		Instructions struct {
			User    string `json:"user"`
			Project string `json:"project"`
			Extras  string `json:"extras"`
		} `json:"instructions"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &cfg))
	assert.Equal(t, "https://hermes.test", cfg.PublicURL)
	assert.NotEmpty(t, cfg.Note, "未指定 token_id 时带说明")
	require.Len(t, cfg.Events, 6)
	var cfgKeys []string
	for _, ev := range cfg.Events {
		cfgKeys = append(cfgKeys, ev.Key)
		if !ev.Required {
			continue
		}
		require.Len(t, cfg.Hooks[ev.Label], 1)
		require.Len(t, cfg.Hooks[ev.Label][0].Hooks, 1)
		hook := cfg.Hooks[ev.Label][0].Hooks[0]
		assert.Equal(t, "http", hook.Type)
		assert.Equal(t, "https://hermes.test/api/v1/hooks/"+ev.Key, hook.URL)
		assert.Equal(t, "Bearer __TOKEN__", hook.Headers["Authorization"])
		assert.Equal(t, cfg.Timeouts[ev.Key], hook.Timeout)
	}
	assert.ElementsMatch(t,
		[]string{"user-prompt-submit", "permission-request", "stop", "session-end", "stop-failure", "notification"}, cfgKeys)
	assert.Equal(t, map[string]int{
		"permission-request": 330, // 等待窗口 300 + 30
		"stop":               90,  // 追问窗口 60 + 30
		"user-prompt-submit": 25,
		"session-end":        5,
	}, cfg.Timeouts)
	assert.NotContains(t, cfg.Hooks, "StopFailure", "附加事件默认未勾选，模板不含它")
	assert.NotContains(t, cfg.Hooks, "Notification")
	assert.NotEmpty(t, cfg.Instructions.User)
	assert.Contains(t, cfg.Instructions.Project, "项目级配置不要放进可提交的文件")
	assert.Contains(t, cfg.Instructions.Extras, "只提醒", "附加事件的边界说明")

	// extras 点名的附加提醒事件写进模板（票 P2-02）：超时固定 30/10 秒。
	status, env = k.DoJSON(http.MethodGet,
		"/api/v1/tokens/hook-config?extras=stop-failure,notification", access, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &cfg))
	assert.Contains(t, cfg.Hooks, "StopFailure")
	assert.Contains(t, cfg.Hooks, "Notification")
	assert.Equal(t, 30, cfg.Timeouts["stop-failure"])
	assert.Equal(t, 10, cfg.Timeouts["notification"])
	hook := cfg.Hooks["Notification"][0].Hooks[0]
	assert.Equal(t, "https://hermes.test/api/v1/hooks/notification", hook.URL)

	// 未知键忽略：模板不因多余的段失败。
	status, env = k.DoJSON(http.MethodGet,
		"/api/v1/tokens/hook-config?extras=pre-tool-use", access, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &cfg))
	assert.NotContains(t, cfg.Hooks, "PreToolUse")

	// 撤销：204；再撤销一次 404（已吊销与未知 ID 同回应）。
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/tokens/"+created.ID, access, nil)
	require.Equal(t, http.StatusNoContent, status)
	assert.Equal(t, testkit.Envelope{}, env)
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/tokens/"+created.ID, access, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	// 撤销后列表里还在，带 revoked_at；仍然没有明文。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens", access, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	require.NotNil(t, items[0]["revoked_at"])
	assert.Nil(t, items[0]["last_used_at"])

	// 未登录：401。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/tokens", "", nil)
	require.Equal(t, http.StatusUnauthorized, status)
}

func TestTokensFlow_OnSQLite(t *testing.T) {
	runTokenFlowSuite(t)
}

func TestTokensFlow_OnPostgres(t *testing.T) {
	if os.Getenv("HERMES_TEST_PG_DSN") == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 黑盒用例")
	}
	runTokenFlowSuite(t)
}

// TestTokens_APITokenIsForbidden API Token 只能上报 hook 事件：
// 调 Token 管理接口一律 403 forbidden（api.md 第 3 节）。
func TestTokens_APITokenIsForbidden(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("u@example.com", "pw-12345678")
	plain := k.CreateAPIToken("本机")

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/v1/tokens"},
		{http.MethodPost, "/api/v1/tokens"},
		{http.MethodGet, "/api/v1/tokens/hook-config"},
		{http.MethodPatch, "/api/v1/tokens/whatever"},
		{http.MethodDelete, "/api/v1/tokens/whatever"},
	} {
		status, env := k.DoJSON(tc.method, tc.path, plain, nil)
		require.Equal(t, http.StatusForbidden, status, tc.path)
		require.NotNil(t, env.Error)
		assert.Equal(t, "forbidden", env.Error.Code)
	}
}

// TestTokens_NonOwnerCannotRevoke 别人的 Token 按 404，不泄露存在性。
func TestTokens_NonOwnerCannotRevoke(t *testing.T) {
	k := testkit.New(t)
	ownerAccess := k.NewUser("owner@example.com", "pw-12345678")
	k.CreateAPIToken("笔记本")

	// 第二个用户：拿自己的 access，互不依赖 k.Token 的登录态。
	intruderAccess := k.NewUser("intruder@example.com", "pw-12345678")

	status, env := k.DoJSON(http.MethodGet, "/api/v1/tokens", ownerAccess, nil)
	require.Equal(t, http.StatusOK, status)
	var items []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	tokenID := items[0]["id"].(string)

	// intruder 撤销 owner 的 Token：404，不泄露它是否存在。
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/tokens/"+tokenID, intruderAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	// owner 自己撤销：204。
	status, _ = k.DoJSON(http.MethodDelete, "/api/v1/tokens/"+tokenID, ownerAccess, nil)
	require.Equal(t, http.StatusNoContent, status)
}

// TestTokens_NameValidation 名称 1 到 64 个字符（api.md 第 6 节）。
func TestTokens_NameValidation(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("u@example.com", "pw-12345678")

	// 缺名称：绑定层 400。
	status, env := k.PostJSON("/api/v1/tokens", map[string]string{})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 65 个字符：服务层 400。
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": strings.Repeat("长", 65)})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 1 个字符合法。
	status, _ = k.PostJSON("/api/v1/tokens", map[string]string{"name": "a"})
	require.Equal(t, http.StatusCreated, status)
}

// TestTokens_QuotaGuardAtTwenty 第 21 个有效 Token 创建被拒。
func TestTokens_QuotaGuardAtTwenty(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("u@example.com", "pw-12345678")

	for i := 0; i < 20; i++ {
		status, env := k.PostJSON("/api/v1/tokens", map[string]string{"name": fmt.Sprintf("名称%d", i)})
		require.Equal(t, http.StatusCreated, status, i)
		require.Nil(t, env.Error)
	}
	status, env := k.PostJSON("/api/v1/tokens", map[string]string{"name": "第 21 个"})
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "conflict", env.Error.Code)
}

// tokenIDByName 从属主的 Token 列表里取指定名称的 ID。
func tokenIDByName(t *testing.T, k *testkit.Kit, access, name string) string {
	t.Helper()
	status, env := k.DoJSON(http.MethodGet, "/api/v1/tokens", access, nil)
	require.Equal(t, http.StatusOK, status)
	var items []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &items))
	for _, it := range items {
		if it.Name == name {
			return it.ID
		}
	}
	t.Fatalf("Token %q 不在列表里", name)
	return ""
}

// TestTokens_UpdatePolicy 部分更新值守策略并断言列表与 hook-config 的联动：
// 未接入的事件不出现在模板里，值守开启时 Stop 超时按挂起时长计算。
func TestTokens_UpdatePolicy(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("policy-owner@example.com", "password-123")
	k.CreateAPIToken("值守机")
	id := tokenIDByName(t, k, access, "值守机")

	status, env := k.DoJSON(http.MethodPatch, "/api/v1/tokens/"+id, access, map[string]any{
		"watch_mode":        true,
		"event_policy":      map[string]bool{"session-end": false},
		"stop_hold_seconds": 120,
	})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var updated struct {
		ID              string          `json:"id"`
		WatchMode       bool            `json:"watch_mode"`
		EventPolicy     map[string]bool `json:"event_policy"`
		StopHoldSeconds int             `json:"stop_hold_seconds"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &updated))
	assert.Equal(t, id, updated.ID)
	assert.True(t, updated.WatchMode)
	assert.Equal(t, 120, updated.StopHoldSeconds)
	// 缺省键视为接入：四个键都在，只有显式关闭的 session-end 为 false。
	assert.Equal(t, map[string]bool{
		"permission-request": true,
		"stop":               true,
		"user-prompt-submit": true,
		"session-end":        false,
	}, updated.EventPolicy)

	// 列表里持久化的是同一份策略。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens", access, nil)
	require.Equal(t, http.StatusOK, status)
	var items []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, true, items[0]["watch_mode"])
	assert.Equal(t, float64(120), items[0]["stop_hold_seconds"])

	// hook-config 指定 token_id：只含接入的事件；Stop 超时 = 挂起 120 + 30。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens/hook-config?token_id="+id, access, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var cfg struct {
		Note   string `json:"note"`
		Events []struct {
			Key      string `json:"key"`
			Required bool   `json:"required"`
		} `json:"events"`
		Hooks    map[string][]struct{} `json:"hooks"`
		Timeouts map[string]int        `json:"timeouts"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &cfg))
	assert.Empty(t, cfg.Note, "指定 token_id 时不带说明")
	// events 清单 = 接入的核心事件 + 两个附加提醒事件（非必需，票 P2-02）。
	var keys, optionalKeys []string
	for _, ev := range cfg.Events {
		if ev.Required {
			keys = append(keys, ev.Key)
		} else {
			optionalKeys = append(optionalKeys, ev.Key)
		}
	}
	assert.ElementsMatch(t, []string{"permission-request", "stop", "user-prompt-submit"}, keys)
	assert.ElementsMatch(t, []string{"stop-failure", "notification"}, optionalKeys)
	_, hasSessionEnd := cfg.Hooks["SessionEnd"]
	assert.False(t, hasSessionEnd, "未接入的事件不出现在模板里")
	assert.NotContains(t, cfg.Timeouts, "session-end")
	assert.Equal(t, 150, cfg.Timeouts["stop"], "值守挂起 120 + 30")
	assert.Equal(t, 330, cfg.Timeouts["permission-request"])
}

// TestTokens_UpdatePolicyValidation 是 PATCH 的校验矩阵：范围、未知事件键、
// 空 patch、非属主 404、hermes_ 凭证 403。
func TestTokens_UpdatePolicyValidation(t *testing.T) {
	k := testkit.New(t)
	owner := k.NewUser("policy-validation@example.com", "password-123")
	plain := k.CreateAPIToken("校验机")
	id := tokenIDByName(t, k, owner, "校验机")

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"duration below min", map[string]any{"stop_hold_seconds": 14}},
		{"duration above max", map[string]any{"stop_hold_seconds": 601}},
		{"unknown event key", map[string]any{"event_policy": map[string]bool{"pretooluse": true}}},
		{"empty patch", map[string]any{}},
	} {
		status, env := k.DoJSON(http.MethodPatch, "/api/v1/tokens/"+id, owner, tc.body)
		require.Equal(t, http.StatusBadRequest, status, tc.name)
		require.NotNil(t, env.Error, tc.name)
		assert.Equal(t, "validation_failed", env.Error.Code, tc.name)
	}

	// 边界值合法。
	for _, hold := range []int{15, 600} {
		status, env := k.DoJSON(http.MethodPatch, "/api/v1/tokens/"+id, owner,
			map[string]any{"stop_hold_seconds": hold})
		require.Equal(t, http.StatusOK, status, "边界 %d: %+v", hold, env.Error)
	}

	// 非属主：404，不泄露存在性。
	intruder := k.NewUser("policy-intruder@example.com", "password-123")
	status, env := k.DoJSON(http.MethodPatch, "/api/v1/tokens/"+id, intruder,
		map[string]any{"watch_mode": true})
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", env.Error.Code)

	// hermes_ 凭证：403。
	status, env = k.DoJSON(http.MethodPatch, "/api/v1/tokens/"+id, plain,
		map[string]any{"watch_mode": true})
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "forbidden", env.Error.Code)

	// hook-config 传别人的 token_id 同样 404。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens/hook-config?token_id="+id, intruder, nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", env.Error.Code)
}
