package mail

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderVerificationCode(t *testing.T) {
	body, err := RenderVerificationCode("042917", 30*time.Minute, 5)
	require.NoError(t, err)
	assert.Contains(t, body, "验证码：042917")
	assert.Contains(t, body, "30 分钟内有效")
	assert.Contains(t, body, "尝试 5 次")
}

func TestRenderPasswordReset(t *testing.T) {
	link := "https://hermes.test/reset-password#token=abc"
	body, err := RenderPasswordReset(link, 30*time.Minute)
	require.NoError(t, err)
	assert.Contains(t, body, link, "重置链接必须原样出现在正文里")
	assert.Contains(t, body, "30 分钟内有效")
	assert.Contains(t, body, "只能使用一次")
}

func TestRenderNewDeviceLogin(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	body, err := RenderNewDeviceLogin(at, "203.0.113.9", "Mozilla/5.0 desktop")
	require.NoError(t, err)
	assert.Contains(t, body, "203.0.113.9")
	assert.Contains(t, body, "Mozilla/5.0 desktop")
	assert.Contains(t, body, "2026-05-01T12:30:00Z", "时间以 RFC3339 UTC 出现")
}

func TestRenderRefreshReuse(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	body, err := RenderRefreshReuse(at)
	require.NoError(t, err)
	assert.Contains(t, body, "全部下线")
	assert.Contains(t, body, "2026-05-01T12:30:00Z")
}

func TestMinutes_RoundsUp(t *testing.T) {
	assert.Equal(t, 1, minutes(30*time.Second))
	assert.Equal(t, 1, minutes(time.Minute))
	assert.Equal(t, 31, minutes(30*time.Minute+time.Second))
}

func TestSubjects_AreStable(t *testing.T) {
	assert.Equal(t, "Hermes 登录验证码", SubjectVerificationCode)
	assert.Equal(t, "Hermes 重置口令", SubjectPasswordReset)
	assert.True(t, strings.HasPrefix(SubjectVerificationCode, "Hermes"))
}

func TestRenderStepUpCode_ContainsCodeContextAndWarning(t *testing.T) {
	body, err := RenderStepUpCode(StepUpCodeData{
		Code:        "042917",
		Purpose:     "远程操作",
		Time:        "2026-01-01T00:00:00Z",
		IP:          "1.2.3.4",
		UserAgent:   "UA/1",
		TTLMinutes:  10,
		MaxAttempts: 5,
	})
	require.NoError(t, err)
	assert.Contains(t, body, "验证码：042917")
	assert.Contains(t, body, "1.2.3.4")
	assert.Contains(t, body, "UA/1")
	assert.Contains(t, body, "10 分钟内有效")
	assert.Contains(t, body, "尝试 5 次")
	assert.Contains(t, body, "账号密码可能已泄露")
}

func TestRenderStepUpLocked_ContainsLockPolicyAndWarning(t *testing.T) {
	body, err := RenderStepUpLocked(StepUpLockedData{
		Time:        "2026-01-01T00:00:00Z",
		IP:          "1.2.3.4",
		UserAgent:   "UA/1",
		MaxAttempts: 5,
		LockMinutes: 30,
	})
	require.NoError(t, err)
	assert.Contains(t, body, "锁定 30 分钟")
	assert.Contains(t, body, "连续 5 次")
	assert.Contains(t, body, "账号密码可能已泄露")
}

func TestRenderRequestPending_SummaryOnly(t *testing.T) {
	body, err := RenderRequestPending(RequestPendingData{
		TokenName: "工作笔记本",
		ToolName:  "Bash",
		Summary:   "npm test -- --watch",
		Link:      "https://hermes.test/requests/req-1",
	})
	require.NoError(t, err)
	require.Contains(t, body, "工作笔记本")
	require.Contains(t, body, "Bash")
	require.Contains(t, body, "npm test -- --watch")
	require.Contains(t, body, "https://hermes.test/requests/req-1")
}

// 来源行（票 07）：有项目与短标识时渲染“来源：项目 · 短标识”，缺项
// 整行不渲染（来源行不出现“来源：”前缀）。
func TestRenderRequestPending_SourceLine(t *testing.T) {
	body, err := RenderRequestPending(RequestPendingData{
		TokenName: "工作笔记本",
		ToolName:  "Bash",
		Summary:   "npm test -- --watch",
		Source:    "hermes · a1b2",
		Link:      "https://hermes.test/requests/req-1",
	})
	require.NoError(t, err)
	require.Contains(t, body, "来源：hermes · a1b2")

	missing, err := RenderRequestPending(RequestPendingData{
		TokenName: "工作笔记本",
		ToolName:  "Bash",
		Summary:   "npm test -- --watch",
		Link:      "https://hermes.test/requests/req-1",
	})
	require.NoError(t, err)
	require.NotContains(t, missing, "来源：")
}

func TestRenderNoticeFinished_ContainsTitleAndLink(t *testing.T) {
	body, err := RenderNoticeFinished(NoticeFinishedData{
		Title: "hermes",
		Link:  "https://hermes.test/",
	})
	require.NoError(t, err)
	require.Contains(t, body, "hermes")
	require.Contains(t, body, "https://hermes.test/")
}

// 来源行与提醒详情链接（票 07）：有项目与短标识时渲染来源行；缺项整行
// 不渲染；链接原样出现在正文里。
func TestRenderNoticeFinished_SourceLine(t *testing.T) {
	body, err := RenderNoticeFinished(NoticeFinishedData{
		Title:  "hermes",
		Source: "hermes · a1b2",
		Link:   "https://hermes.test/notices/n-1",
	})
	require.NoError(t, err)
	require.Contains(t, body, "来源：hermes · a1b2")
	require.Contains(t, body, "https://hermes.test/notices/n-1")

	missing, err := RenderNoticeFinished(NoticeFinishedData{
		Title: "hermes",
		Link:  "https://hermes.test/notices/n-1",
	})
	require.NoError(t, err)
	require.NotContains(t, missing, "来源：")
}
