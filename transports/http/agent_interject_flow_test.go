// 插话端点的黑盒用例（票 67）：门槛（401 / 403 step_up_required / 400 /
// 404）、成功往返后 201 返回指令对象（on_stop=true、挂在本机行）、服务器
// 审计一条 instruction.created、跟随行解析本机行。帧按线上 JSON 形态对拍。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// postInterject 发一次插话请求。
func postInterject(k *testkit.Kit, token string, body map[string]any) (int, testkit.Envelope) {
	return k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/interject", token, body)
}

// TestAgentInterject_RevokedHookTokenFollowRow 票 71 端到端重验（HTTP 全链路）：
// 页面打开的是跟随行（view_only=true）时，撤销 hooks 接入码后详情
// interject.enabled=false、插话接口以跟随行 ID 调回 409“没装 Hermes 的
// hook…”，而不是下发到代理入口门才 403。
func TestAgentInterject_RevokedHookTokenFollowRow(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "interject-revoked-follow@example.com")
	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])

	now := time.Now().UTC()
	const key = "sess-revoked-follow"
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "local-revoked-follow", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: key, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}).Error)
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "row-follow-revoked-follow", UserID: userID, APITokenID: tokenID,
		SessionKey: key, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		FirstSeenAt: now, CreatedAt: now, ViewOnly: true, FollowsSessionID: "local-revoked-follow",
	}).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 撤销前：跟随行详情 enabled=true（有效 hooks 接入码）。
	before := sessionDetail(t, k, access, "row-follow-revoked-follow")
	require.Equal(t, true, before["interject"].(map[string]any)["enabled"], "撤销前跟随行可插话")

	// 撤销 hooks 接入码。
	st, env := k.DoJSON(http.MethodDelete, "/api/v1/tokens/"+hooksTokenID, access, nil)
	require.Equal(t, http.StatusNoContent, st, "%+v", env.Error)

	// 撤销后：跟随行详情 enabled=false。
	after := sessionDetail(t, k, access, "row-follow-revoked-follow")
	interject := after["interject"].(map[string]any)
	assert.Equal(t, false, interject["enabled"], "撤销后跟随行不可插话")
	assert.Nil(t, interject["local_session_id"])

	// 撤销后：以跟随行 ID 调插话接口 → 409 白话（不进代理入口门）。
	st, env = postInterject(k, access, map[string]any{
		"session_id": "row-follow-revoked-follow", "agent_id": publicID, "text": "留句话",
	})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeConflict, env.Error.Code)
	assert.Contains(t, env.Error.Message, "Hermes 的 hook", "按没装 hook 的 409 白话处理")
}

// TestAgentInterject_Flow 票 67 的 HTTP 全链路：门槛、成功往返、审计与本机行
// 挂靠、跟随行解析、404 与 400。
func TestAgentInterject_Flow(t *testing.T) {
	k := stepUpKit(t)
	const email = "agent-interject@example.com"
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
	publicID := plain[len("hermes_"):][:12]
	tokenID := agentTokenRowID(t, k, publicID)
	userID := userIDByEmail(t, k, email)

	// 本机 hook 接入码与一条本机对话行。
	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])
	now := time.Now().UTC()
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "local-inter-http", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: "sess-inter-http", CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// 成功：代理回 instruction.result（announce 占 seq 1）后 201。
	done := make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, "/api/v1/agent/sessions/interject", k.Token, map[string]any{
			"session_id": "local-inter-http", "agent_id": publicID, "text": "  帮我把测试跑绿  ",
		})
	}()
	f, err := readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "instruction.interject", f.Type)
	assert.Equal(t, "local-inter-http", f.SessionRowID, "帧挂本机行")
	assert.Equal(t, "sess-inter-http", f.ClaudeSessionID)
	assert.Equal(t, "帮我把测试跑绿", f.Text, "正文首尾已 trim")
	require.NotEmpty(t, f.RequestID, "帧带请求编号")
	writeAgentFrame(t, ws, agentFrame{Type: "instruction.result", Seq: 2, SessionRowID: "local-inter-http", RequestID: f.RequestID})
	res := <-done
	env = decodeEnvelope(t, res)
	require.Equal(t, http.StatusCreated, res.status, "%+v", env.Error)
	var ins struct {
		ID          string  `json:"id"`
		Body        string  `json:"body"`
		Status      string  `json:"status"`
		CreatedVia  string  `json:"created_via"`
		OnStop      bool    `json:"on_stop"`
		OnPrompt    bool    `json:"on_prompt"`
		DeliveredAt *string `json:"delivered_at"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &ins))
	assert.NotEmpty(t, ins.ID)
	assert.Equal(t, "帮我把测试跑绿", ins.Body)
	assert.Equal(t, "queued", ins.Status)
	assert.Equal(t, "web", ins.CreatedVia)
	assert.True(t, ins.OnStop, "插话固定下一轮结束送达")
	assert.False(t, ins.OnPrompt)
	assert.Nil(t, ins.DeliveredAt)

	// 指令落在本机行；服务器审计一条 instruction.created（不含正文）。
	var row model.Instruction
	require.NoError(t, k.DB.Where("id = ?", ins.ID).First(&row).Error)
	assert.Equal(t, "local-inter-http", row.ClaudeSessionID, "指令挂在本机行")
	var audits int64
	require.NoError(t, k.DB.Model(&model.AuditEntry{}).
		Where("action = ? AND target_id = ?", model.AuditInstructionCreated, "local-inter-http").
		Count(&audits).Error)
	assert.Equal(t, int64(1), audits, "服务器审计一条 instruction.created")
	var auditRow model.AuditEntry
	require.NoError(t, k.DB.Where("action = ?", model.AuditInstructionCreated).
		Order("created_at DESC").Limit(1).First(&auditRow).Error)
	assert.Equal(t, "interject", auditRow.Meta["via"], "审计 Meta 记 via=interject")
	assert.Equal(t, "local-inter-http", auditRow.Meta["session_row_id"])
	auditRaw, err := json.Marshal(auditRow)
	require.NoError(t, err)
	assert.NotContains(t, string(auditRaw), "帮我把测试跑绿", "正文不进审计")

	// 跟随行页面：按会话键解析本机行（指令仍落本机行）。
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "row-follow-inter-http", UserID: userID, APITokenID: tokenID,
		SessionKey: "sess-inter-http", CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		FirstSeenAt: now, CreatedAt: now, ViewOnly: true,
	}).Error)
	done = make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, "/api/v1/agent/sessions/interject", k.Token, map[string]any{
			"session_id": "row-follow-inter-http", "agent_id": publicID, "text": "接着做",
		})
	}()
	f, err = readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "instruction.interject", f.Type)
	assert.Equal(t, "local-inter-http", f.SessionRowID, "帧挂解析出的本机行")
	require.NotEmpty(t, f.RequestID, "帧带请求编号")
	writeAgentFrame(t, ws, agentFrame{Type: "instruction.result", Seq: 3, SessionRowID: "local-inter-http", RequestID: f.RequestID})
	res = <-done
	env = decodeEnvelope(t, res)
	require.Equal(t, http.StatusCreated, res.status, "%+v", env.Error)
	var second struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &second))
	var row2 model.Instruction
	require.NoError(t, k.DB.Where("id = ?", second.ID).First(&row2).Error)
	assert.Equal(t, "local-inter-http", row2.ClaudeSessionID, "指令落在本机行，不是跟随行")

	// 票 69：代理回 delivered_via=inbox 时 201 直接是已送达形态。
	done = make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, "/api/v1/agent/sessions/interject", k.Token, map[string]any{
			"session_id": "local-inter-http", "agent_id": publicID, "text": "立即送达",
		})
	}()
	f, err = readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "instruction.interject", f.Type)
	assert.Equal(t, "local-inter-http", f.SessionRowID)
	require.NotEmpty(t, f.RequestID)
	writeAgentFrame(t, ws, agentFrame{
		Type: "instruction.result", Seq: 4, SessionRowID: "local-inter-http",
		RequestID: f.RequestID, DeliveredVia: "inbox",
	})
	res = <-done
	env = decodeEnvelope(t, res)
	require.Equal(t, http.StatusCreated, res.status, "%+v", env.Error)
	var third struct {
		ID           string  `json:"id"`
		Status       string  `json:"status"`
		DeliveredVia string  `json:"delivered_via"`
		DeliveredAt  *string `json:"delivered_at"`
		OnStop       bool    `json:"on_stop"`
		OnPrompt     bool    `json:"on_prompt"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &third))
	assert.Equal(t, "delivered", third.Status, "立即送达的 201 直接是已送达形态")
	assert.Equal(t, "inbox", third.DeliveredVia)
	require.NotNil(t, third.DeliveredAt)
	assert.True(t, third.OnStop)
	assert.False(t, third.OnPrompt)
	var row3 model.Instruction
	require.NoError(t, k.DB.Where("id = ?", third.ID).First(&row3).Error)
	assert.Equal(t, model.InstructionStatusDelivered, row3.Status)
	assert.Equal(t, "inbox", row3.DeliveredVia)
	assert.Empty(t, row3.DeliveredEventID, "没有入口事件")

	// 未知会话 404；正文为空 400。
	st, env := postInterject(k, k.Token, map[string]any{
		"session_id": "00000000-0000-0000-0000-000000000000", "agent_id": publicID, "text": "hi",
	})
	require.Equal(t, http.StatusNotFound, st)
	st, env = postInterject(k, k.Token, map[string]any{
		"session_id": "local-inter-http", "agent_id": publicID, "text": "",
	})
	require.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 未登录 401。
	st, _ = postInterject(k, "", map[string]any{
		"session_id": "local-inter-http", "agent_id": publicID, "text": "hi",
	})
	require.Equal(t, http.StatusUnauthorized, st)

	// 邮箱安全验证未通过（主动上锁）：403 step_up_required。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	st, env = postInterject(k, k.Token, map[string]any{
		"session_id": "local-inter-http", "agent_id": publicID, "text": "hi",
	})
	require.Equal(t, http.StatusForbidden, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
}
