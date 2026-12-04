// Hook 上报的测试缝：带给定 API Token 向 hook 接收接口发请求。
// hook 回应不是包络 JSON（api.md 第 4 节），与 PostJSON 分开。
package testkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/stretchr/testify/require"
)

// HookResult 是一次 hook 上报的黑盒结果：状态码与响应体原文。
type HookResult struct {
	Status int
	Body   []byte
}

// PostHook 上报一条 hook 事件：POST /api/v1/hooks/{event}，带 API Token，
// payload 是可 JSON 序列化的载荷（真实形态见 spike 样例）。
func (k *Kit) PostHook(token, event string, payload any) HookResult {
	k.T.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(k.T, err)
	return k.PostHookRaw(token, event, raw)
}

// PostHookRaw 上报原始字节：畸形 JSON 用例用它。
func (k *Kit) PostHookRaw(token, event string, body []byte) HookResult {
	k.T.Helper()
	req, err := http.NewRequest(http.MethodPost, k.Base+"/api/v1/hooks/"+event, bytes.NewReader(body))
	require.NoError(k.T, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := k.Client.Do(req)
	require.NoError(k.T, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(k.T, err)
	return HookResult{Status: resp.StatusCode, Body: raw}
}

// PostHookOversize 发一个超过 256 KiB 的合法 UserPromptSubmit 载荷：
// 超限请求在鉴权之前就要被 413。
func (k *Kit) PostHookOversize(token, event string) HookResult {
	k.T.Helper()
	pad := strings.Repeat("字", 200_000) // UTF-8 下约 600 KB
	body := fmt.Sprintf(`{"session_id":"oversize-1","prompt":%q}`, pad)
	return k.PostHookRaw(token, event, []byte(body))
}
