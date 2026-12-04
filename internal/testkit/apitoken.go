// API Token 测试缝：创建已验证用户并取得 API Token 明文的帮助函数。
package testkit

import (
	"encoding/json"
	"net/http"

	"github.com/stretchr/testify/require"
)

// NewUser 创建一个已验证用户并登录，返回它的 Access Token 并把 k.Token
// 切到该用户。经命令行同一条业务路径（AddAdminUser）创建——管理员同时
// 也是普通用户，对自己的数据与普通用户完全相同（system-design 第 4 节）。
// 同名邮箱已存在时直接登录。
func (k *Kit) NewUser(email, password string) string {
	k.T.Helper()
	k.AddAdminUser(email, password, "admin")
	status, env := k.Login(email, password)
	require.Equal(k.T, http.StatusOK, status, "引导用户必须能直接登录")
	var data struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(k.T, json.Unmarshal(env.Data, &data))
	k.Token = data.AccessToken
	return k.Token
}

// CreateAPIToken 在当前登录用户（k.Token）名下创建一条 API Token，
// 返回明文。明文只在创建回应里出现一次。
func (k *Kit) CreateAPIToken(name string) string {
	k.T.Helper()
	status, env := k.PostJSON("/api/v1/tokens", map[string]string{"name": name})
	require.Equal(k.T, http.StatusCreated, status, "创建回应必须 201")
	var data struct {
		Token string `json:"token"`
	}
	require.NoError(k.T, json.Unmarshal(env.Data, &data))
	require.NotEmpty(k.T, data.Token, "创建回应必须带明文 token")
	return data.Token
}
