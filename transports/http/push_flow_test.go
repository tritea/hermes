// 浏览器推送接口的黑盒用例（票 13 验收，api.md 第 10 节）：vapid-key
// 未配置 404、订阅登记校验、重复登记更新、别人的 endpoint 409、撤销幂等。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// subBody 构造一条订阅请求体。
func subBody(endpoint string) map[string]any {
	return map[string]any{
		"endpoint": endpoint,
		"keys":     map[string]any{"p256dh": "BP01234567890123456789012345678901234567890", "auth": "auth-16-bytes-ok"},
	}
}

func TestPushFlow_VapidKeyConfiguredAndNot(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("push-vapid@example.com", "password-123")
	status, env := k.DoJSON("GET", "/api/v1/push/vapid-key", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data struct {
		PublicKey string `json:"public_key"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.NotEmpty(t, data.PublicKey)

	// 未配置：404（前端据此降级，不报错）。
	cfg := testkit.NewTestConfig(t)
	testkit.WithoutWebPush(cfg)
	k2 := testkit.New(t, testkit.Options{Cfg: cfg})
	k2.NewUser("push-novapid@example.com", "password-123")
	status, env = k2.DoJSON("GET", "/api/v1/push/vapid-key", k2.Token, nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", env.Error.Code)
}

func TestPushFlow_SubscribeLifecycle(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("push-life@example.com", "password-123")

	// 形态校验：http 的 endpoint、残缺密钥都 400。
	status, env := k.DoJSON("POST", "/api/v1/push/subscriptions", k.Token,
		subBody("http://push.example/abc"))
	require.Equal(t, http.StatusBadRequest, status)
	status, env = k.DoJSON("POST", "/api/v1/push/subscriptions", k.Token,
		map[string]any{"endpoint": "https://push.example/abc", "keys": map[string]any{"p256dh": "short", "auth": "short"}})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 登记：201；重复登记同 endpoint：更新（201）。
	status, env = k.DoJSON("POST", "/api/v1/push/subscriptions", k.Token, subBody("https://push.example/abc"))
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	status, env = k.DoJSON("POST", "/api/v1/push/subscriptions", k.Token, subBody("https://push.example/abc-new"))
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	var rows []model.PushSubscription
	require.NoError(t, k.DB.Where("user_id = ?", getUserIDByEmail(t, k, "push-life@example.com")).Find(&rows).Error)
	require.Len(t, rows, 2, "同 endpoint 更新不重复成行")

	// 别人的 endpoint：409 conflict。
	other := pushOtherUser(k, "push-life-other@example.com", "password-123")
	status, env = k.DoJSON("POST", "/api/v1/push/subscriptions", other, subBody("https://push.example/abc"))
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "conflict", env.Error.Code)

	// 撤销：204；再撤销一次仍 204（幂等，不泄露存在性）。
	status, env = k.DoJSON("DELETE", "/api/v1/push/subscriptions", k.Token,
		map[string]any{"endpoint": "https://push.example/abc"})
	require.Equal(t, http.StatusNoContent, status, "%+v", env.Error)
	status, _ = k.DoJSON("DELETE", "/api/v1/push/subscriptions", k.Token,
		map[string]any{"endpoint": "https://push.example/absent"})
	require.Equal(t, http.StatusNoContent, status)
}

// pushOtherUser 新建用户并返回它的 Access Token（不动 k.Token）。
func pushOtherUser(k *testkit.Kit, email, password string) string {
	k.T.Helper()
	k.AddAdminUser(email, password, "admin")
	status, env := k.Login(email, password)
	require.Equal(k.T, http.StatusOK, status)
	access, _ := testkit.TokenPair(k.T, env)
	return access
}
