// 事件接入策略的入口用例（票 02）：四类事件按 Token 的 event_policy
// 分派；未接入一律回 {} + outcome=unhandled，不登记会话、不落任何业务行。
package ingest_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// eventSample 是四类事件的一条可用载荷。
type eventSample struct {
	path string
	body string
}

func eventSamples(sessionKey string) []eventSample {
	return []eventSample{
		{"permission-request", `{"session_id":"` + sessionKey + `","cwd":"/x/demo","tool_name":"Bash","tool_input":{"command":"ls"}}`},
		{"stop", `{"session_id":"` + sessionKey + `","cwd":"/x/demo","stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`},
		{"user-prompt-submit", `{"session_id":"` + sessionKey + `","cwd":"/x/demo"}`},
		{"session-end", `{"session_id":"` + sessionKey + `","reason":"other"}`},
	}
}

// TestIngestEventPolicyMatrix 四类事件 × 接入开关：未接入回空且不建会话、
// 不落请求/提醒/事件以外的任何行；接入时照常处理。
func TestIngestEventPolicyMatrix(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, ev := range eventSamples("policy-sess") {
			name := ev.path + "/enabled"
			if !enabled {
				name = ev.path + "/disabled"
			}
			t.Run(name, func(t *testing.T) {
				h := start(t)
				if !enabled {
					h.Token.EventPolicy = fmt.Sprintf(`{"%s":false}`, ev.path)
				}
				resp, rec, err := h.Svc.Ingest(ctxIP(), h.report(ev.path, []byte(ev.body)))
				require.NoError(t, err)
				encoded, err := model.EncodeHookResponse(resp)
				require.NoError(t, err)
				assert.Equal(t, "{}", string(encoded), "回应永远是空对象")

				if !enabled {
					assert.Equal(t, model.HookOutcomeUnhandled, rec.Outcome, "未接入记 unhandled")
					assert.Empty(t, rec.ClaudeSessionID, "未接入不登记会话")
				} else {
					assert.NotEqual(t, model.HookOutcomeUnhandled, rec.Outcome, "接入的事件照常处理")
					assert.NotEmpty(t, rec.ClaudeSessionID, "接入的事件登记会话")
				}

				var sessions, requests, notices, instructions int64
				require.NoError(t, h.DB.Model(&model.ClaudeSession{}).Count(&sessions).Error)
				require.NoError(t, h.DB.Model(&model.Request{}).Count(&requests).Error)
				require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
				require.NoError(t, h.DB.Model(&model.Instruction{}).Count(&instructions).Error)
				if !enabled {
					assert.Equal(t, int64(0), sessions, "未接入不建会话")
					assert.Equal(t, int64(0), requests, "未接入不建请求")
					assert.Equal(t, int64(0), notices, "未接入不建提醒")
					assert.Equal(t, int64(0), instructions, "未接入不落指令")
				}

				// 每条上报都有且仅有自己的一条入口记录。
				var events int64
				require.NoError(t, h.DB.Model(&model.HookEvent{}).Count(&events).Error)
				assert.Equal(t, int64(1), events)
			})
		}
	}
}
