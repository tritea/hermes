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

func TestRenderNoticeFinished_ContainsTitleAndLink(t *testing.T) {
	body, err := RenderNoticeFinished(NoticeFinishedData{
		Title: "hermes",
		Link:  "https://hermes.test/",
	})
	require.NoError(t, err)
	require.Contains(t, body, "hermes")
	require.Contains(t, body, "https://hermes.test/")
}
