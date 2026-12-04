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
	for key := range item {
		assert.Contains(t, []string{"id", "name", "public_id", "created_at", "last_used_at", "revoked_at"}, key,
			"列表条目只有声明的字段，永远没有明文")
	}

	// hook-config：模板与说明，golden 形态（api.md 第 4、6 节）。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/tokens/hook-config", access, nil)
	require.Equal(t, http.StatusOK, status)
	var cfg struct {
		PublicURL string `json:"public_url"`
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
		} `json:"instructions"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &cfg))
	assert.Equal(t, "https://hermes.test", cfg.PublicURL)
	require.Len(t, cfg.Events, 4)
	var cfgKeys []string
	for _, ev := range cfg.Events {
		cfgKeys = append(cfgKeys, ev.Key)
		require.Len(t, cfg.Hooks[ev.Label], 1)
		require.Len(t, cfg.Hooks[ev.Label][0].Hooks, 1)
		hook := cfg.Hooks[ev.Label][0].Hooks[0]
		assert.Equal(t, "http", hook.Type)
		assert.Equal(t, "https://hermes.test/api/v1/hooks/"+ev.Key, hook.URL)
		assert.Equal(t, "Bearer __TOKEN__", hook.Headers["Authorization"])
		assert.Equal(t, cfg.Timeouts[ev.Key], hook.Timeout)
	}
	assert.ElementsMatch(t,
		[]string{"user-prompt-submit", "permission-request", "stop", "session-end"}, cfgKeys)
	assert.Equal(t, map[string]int{
		"permission-request": 330, // 等待窗口 300 + 30
		"stop":               90,  // 追问窗口 60 + 30
		"user-prompt-submit": 25,
		"session-end":        5,
	}, cfg.Timeouts)
	assert.NotEmpty(t, cfg.Instructions.User)
	assert.Contains(t, cfg.Instructions.Project, "项目级配置不要放进可提交的文件")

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
