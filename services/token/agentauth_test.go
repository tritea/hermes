// purpose=agent 的用例（票 01，ADR-0013）：创建透出、校验、代理鉴权助手，
// 以及两类 Token 的互斥——代理 Token 不得上报 hook 事件（403），
// hook Token 不得连代理通道（VerifyAgentToken 拒绝）。
package token_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

func TestCreate_WithAgentPurpose(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "agent@example.com", "user", model.UserStatusActive, nil)

	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "远程代理", Purpose: model.APITokenPurposeAgent,
	})
	require.NoError(t, err)
	assert.Equal(t, model.APITokenPurposeAgent, issued.Token.Purpose)
	assert.Regexp(t, `^hermes_`, issued.Plaintext, "代理 Token 前缀不变：purpose 区分用途，不换前缀")

	var row model.APIToken
	require.NoError(t, h.DB.Where("id = ?", issued.Token.ID).First(&row).Error)
	assert.Equal(t, model.APITokenPurposeAgent, row.Purpose)
}

func TestCreate_DefaultPurposeIsHooks(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "hooks@example.com", "user", model.UserStatusActive, nil)
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: "本机"})
	require.NoError(t, err)
	assert.Equal(t, model.APITokenPurposeHooks, issued.Token.Purpose)
}

func TestCreate_RejectsUnknownPurpose(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "x@example.com", "user", model.UserStatusActive, nil)
	_, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "乱写", Purpose: "future",
	})
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOf(t, err))
	issues := issueFieldsOf(t, err)
	assert.Contains(t, issues, "purpose")
}

func TestList_IncludesPurpose(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "list@example.com", "user", model.UserStatusActive, nil)
	_, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "代理", Purpose: model.APITokenPurposeAgent,
	})
	require.NoError(t, err)
	h.mustCreate(t, uid, "本机")

	rows, err := h.Svc.List(ctxIP(), uid)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byName := map[string]model.APITokenSummary{}
	for _, row := range rows {
		byName[row.Name] = row
	}
	assert.Equal(t, model.APITokenPurposeAgent, byName["代理"].Purpose)
	assert.Equal(t, model.APITokenPurposeHooks, byName["本机"].Purpose)
}

func TestVerifyAgentToken_OKAndStampsUsage(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "agent2@example.com", "user", model.UserStatusActive, nil)
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "远程代理", Purpose: model.APITokenPurposeAgent,
	})
	require.NoError(t, err)
	plain := issued.Plaintext

	tok, err := h.Svc.VerifyAgentToken(ctxIP(), plain)
	require.NoError(t, err)
	assert.Equal(t, uid, tok.UserID)
	assert.Equal(t, model.APITokenPurposeAgent, tok.Purpose)

	var row model.APIToken
	require.NoError(t, h.DB.Where("id = ?", tok.ID).First(&row).Error)
	require.NotNil(t, row.LastUsedAt, "代理连接也要盖上最近使用")
	assert.Equal(t, "1.2.3.4", row.LastUsedIP)
}

func TestVerifyAgentToken_RejectsHooksToken(t *testing.T) {
	// 互斥用例：hook Token 不得连代理通道。
	h := start(t)
	uid := h.seedUser(t, "hooks2@example.com", "user", model.UserStatusActive, nil)
	plain, _ := h.mustCreate(t, uid, "本机")

	_, err := h.Svc.VerifyAgentToken(ctxIP(), plain)
	require.Error(t, err)
	assert.Equal(t, 401, statusOf(t, err))
}

func TestVerifyAgentToken_RejectsInvalid(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "agent3@example.com", "user", model.UserStatusActive, nil)
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "远程代理", Purpose: model.APITokenPurposeAgent,
	})
	require.NoError(t, err)
	revokedAt := h.Clock.Now()
	revoked, err := h.Tokens.RevokeAPITokenByID(ctxIP(), uid, issued.Token.ID, revokedAt)
	require.NoError(t, err)
	require.True(t, revoked)

	for name, tc := range map[string]struct {
		plain string
	}{
		"格式不对": {"not-a-token"},
		"完全未知": {"hermes_AAAAAAAAAAAA_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},
		"已吊销":  {issued.Plaintext},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := h.Svc.VerifyAgentToken(ctxIP(), tc.plain)
			require.Error(t, err)
			assert.Equal(t, 401, statusOf(t, err))
		})
	}
}

func TestVerifyHookToken_AgentTokenForbidden(t *testing.T) {
	// 互斥用例：代理 Token 不得上报 hook 事件——合法凭证但用途不对，
	// 按 403 forbidden 拒绝（api.md 第 3 节，票 01）。
	h := start(t)
	uid := h.seedUser(t, "agent4@example.com", "user", model.UserStatusActive, nil)
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name: "远程代理", Purpose: model.APITokenPurposeAgent,
	})
	require.NoError(t, err)

	_, err = h.Svc.VerifyHookToken(ctxIP(), issued.Plaintext)
	require.Error(t, err)
	assert.Equal(t, 403, statusOf(t, err))
	assert.Equal(t, model.CodeForbidden, codeOf(t, err))
}

// issueFieldsOf 取 validation_failed 明细里的字段名集合；err 必须带 details。
func issueFieldsOf(t *testing.T, err error) []string {
	t.Helper()
	var e *services.Error
	require.ErrorAs(t, err, &e)
	fields := make([]string, 0, len(e.Details))
	for _, issue := range e.Details {
		fields = append(fields, issue.Field)
	}
	return fields
}
