package token_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

func TestCreate_PlaintextShownOnce(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	plain, tok := h.mustCreate(t, uid, "工作笔记本")

	// 明文是固定形态，public_id 就是明文中间那一段。
	require.Regexp(t, `^hermes_[A-Za-z0-9_-]{12}_[A-Za-z0-9_-]{40}$`, plain)
	assert.Equal(t, plain[len("hermes_"):len("hermes_")+12], tok.PublicID)
	assert.Equal(t, model.APITokenPurposeHooks, tok.Purpose)
	assert.Equal(t, uid, tok.UserID)
	assert.Equal(t, "工作笔记本", tok.Name)
	assert.True(t, tok.CreatedAt.Equal(h.Clock.Now()))

	// 服务端只存散列：散列能对上明文里的 secret 段。
	var row model.APIToken
	require.NoError(t, h.DB.Where("id = ?", tok.ID).First(&row).Error)
	secret := plain[len(plain)-crypto.APITokenSecretChars:]
	assert.True(t, crypto.VerifyAPITokenSecret(secret, row.SecretHash))
	assert.Len(t, row.SecretHash, 32)
	assert.Empty(t, row.LastUsedIP, "刚创建没有使用记录")

	// 审计 token.created：属主、目标与客户地址都在。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditTokenCreated).First(&audit).Error)
	assert.Equal(t, uid, audit.UserID)
	assert.Equal(t, tok.ID, audit.TargetID)
	assert.Equal(t, "api_token", audit.TargetType)
	assert.Equal(t, "1.2.3.4", audit.IP)
}

func TestCreate_ListHasNoPlaintext(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	plain, tok := h.mustCreate(t, uid, "工作笔记本")
	items, err := h.Svc.List(ctxIP(), uid)
	require.NoError(t, err)
	require.Len(t, items, 1)

	// 列表条目只有 api.md 第 6 节声明的字段：id、名称、public_id、时间。
	// 明文与散列在类型上就不存在，名字也与 public_id 无关。
	got := items[0]
	assert.Equal(t, tok.ID, got.ID)
	assert.Equal(t, "工作笔记本", got.Name)
	assert.Equal(t, tok.PublicID, got.PublicID)
	assert.Nil(t, got.LastUsedAt)
	assert.Nil(t, got.RevokedAt)
	// 明文不出现在任何视图字段里（长度上排除明文整串）。
	assert.NotEqual(t, plain, got.Name)
	assert.NotEqual(t, plain, got.PublicID)
}

func TestCreate_NameValidation(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	err := createErr(h, uid, "")
	require.Equal(t, 400, statusOf(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOf(t, err))

	err = createErr(h, uid, strings.Repeat("长", 65))
	require.Equal(t, 400, statusOf(t, err))

	// 边界值合法：1 个与 64 个字符。
	_, err = h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: "a"})
	require.NoError(t, err)
	_, err = h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: strings.Repeat("长", 64)})
	require.NoError(t, err)
}

func TestCreate_QuotaGuardAtTwenty(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	for i := 0; i < model.APITokenMaxPerUser; i++ {
		_, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: fmt.Sprintf("名称%d", i)})
		require.NoError(t, err)
	}
	// 第 21 个被拒：409 conflict。
	err := createErr(h, uid, "extra")
	require.Equal(t, 409, statusOf(t, err))
	assert.Equal(t, model.CodeConflict, codeOf(t, err))

	// 吊销一个之后名额让出来：又能创建。
	items, err := h.Svc.List(ctxIP(), uid)
	require.NoError(t, err)
	require.Len(t, items, model.APITokenMaxPerUser)
	require.NoError(t, h.Svc.Revoke(ctxIP(), uid, items[0].ID))
	_, err = h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: "腾出名额后再建"})
	require.NoError(t, err)
}

func TestCreate_PerUserQuotaOverride(t *testing.T) {
	h := start(t)
	quota := 1
	uid := h.seedUser(t, "quota@example.com", "user", model.UserStatusActive, &quota)

	_, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: "第一条"})
	require.NoError(t, err)
	err = createErr(h, uid, "第二条")
	require.Equal(t, 409, statusOf(t, err), "管理员把额度调到 1 后第二个就被拒")
}

// createErr 只取创建错误。
func createErr(h *harness, userID, name string) error {
	_, err := h.Svc.Create(ctxIP(), userID, servicestoken.CreateInput{Name: name})
	return err
}
