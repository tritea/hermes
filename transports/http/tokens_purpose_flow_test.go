// purpose=agent 的接口用例（票 01）：创建带 purpose、列表透出、未知用途 400，
// 以及互斥用例——代理 Token 调 hook 上报端点必须 403。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// 创建 purpose=agent 的 Token：201，明文前缀仍是 hermes_。
func TestTokenPurpose_CreateAgentToken(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("purpose-owner@example.com", "pw-12345678")

	status, env := k.PostJSON("/api/v1/tokens", map[string]any{
		"name": "远程代理", "purpose": "agent",
	})
	require.Equal(t, http.StatusCreated, status)
	require.True(t, env.Success)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	assert.Regexp(t, `^hermes_[A-Za-z0-9_-]{12}_[A-Za-z0-9_-]{40}$`, created.Token)
}

// 列表透出 purpose；缺省创建的仍是 hooks。
func TestTokenPurpose_ListExposesPurpose(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("purpose-list@example.com", "pw-12345678")
	_, _ = k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	_, _ = k.PostJSON("/api/v1/tokens", map[string]any{"name": "本机"})

	status, env := k.DoJSON(http.MethodGet, "/api/v1/tokens", k.Token, nil)
	require.Equal(t, http.StatusOK, status)
	var items []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 2)
	byName := map[string]map[string]any{}
	for _, item := range items {
		byName[item["name"].(string)] = item
	}
	assert.Equal(t, "agent", byName["远程代理"]["purpose"])
	assert.Equal(t, "hooks", byName["本机"]["purpose"])
}

// 未知用途 400 validation_failed，明细带 purpose 字段。
func TestTokenPurpose_RejectsUnknownPurpose(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("purpose-bad@example.com", "pw-12345678")

	status, env := k.PostJSON("/api/v1/tokens", map[string]any{"name": "乱写", "purpose": "future"})
	require.Equal(t, 400, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	found := false
	for _, d := range env.Error.Details {
		if d.Field == "purpose" {
			found = true
		}
	}
	assert.True(t, found, "明细应带 purpose 字段: %+v", env.Error.Details)
}

// 互斥用例：代理 Token 调 hook 上报端点 → 403 forbidden（不是 401）。
func TestTokenPurpose_AgentTokenCannotReportHooks(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("purpose-hooks@example.com", "pw-12345678")
	plain := createAgentTokenPlain(t, k)

	status, env := k.DoJSON(http.MethodPost, "/api/v1/hooks/stop", plain, map[string]any{"session_id": "x"})
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "forbidden", env.Error.Code)
}
