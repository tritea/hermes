package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestTruncateNoticeBody 提醒正文按字符（rune）截断到 4000：
// 多字节字符不截半个，短正文原样返回。
func TestTruncateNoticeBody(t *testing.T) {
	short := "第一轮完成"
	assert.Equal(t, short, TruncateNoticeBody(short))

	long := strings.Repeat("字", NoticeBodyMaxChars+10)
	got := TruncateNoticeBody(long)
	assert.Len(t, []rune(got), NoticeBodyMaxChars, "截断到 4000 字符")

	// 边界：恰好 4000 字符不截断。
	exact := strings.Repeat("字", NoticeBodyMaxChars)
	assert.Equal(t, exact, TruncateNoticeBody(exact))
}

// TestNoticeTitleOf 标题：有项目名用项目名，没有用固定文案。
func TestNoticeTitleOf(t *testing.T) {
	assert.Equal(t, "hermes", NoticeTitleOf("hermes"))
	assert.Equal(t, NoticeTitleFallback, NoticeTitleOf(""))
	assert.Equal(t, NoticeTitleFallback, NoticeTitleOf("   "))
}

// TestBuildTurnFinishedNotice 构造：类型固定、标题按项目名、正文截断、
// 时间原样、未读。
func TestBuildTurnFinishedNotice(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	n := BuildTurnFinishedNotice("n1", "u1", "s1", "", strings.Repeat("字", 4100), now)
	assert.Equal(t, NoticeKindTurnFinished, n.Kind)
	assert.Equal(t, NoticeTitleFallback, n.Title)
	assert.Len(t, []rune(string(n.Body)), NoticeBodyMaxChars)
	assert.True(t, n.CreatedAt.Equal(now))
	assert.Nil(t, n.ReadAt)

	named := BuildTurnFinishedNotice("n2", "u1", "s1", "hermes", "完成", now)
	assert.Equal(t, "hermes", named.Title)
	assert.Equal(t, "完成", string(named.Body))
}

// TestTurnFailedBodyOf 正文拼接：error 与最后一条回复中非空的部分用空行
// 连接；只有空白也按空处理（票 P2-02）。
func TestTurnFailedBodyOf(t *testing.T) {
	assert.Equal(t, "boom", TurnFailedBodyOf("boom", ""))
	assert.Equal(t, "只差一步", TurnFailedBodyOf("", "只差一步"))
	assert.Equal(t, "boom\n\n只差一步", TurnFailedBodyOf("boom", "只差一步"))
	assert.Equal(t, "", TurnFailedBodyOf("", ""))
	assert.Equal(t, "", TurnFailedBodyOf("  ", "  "), "纯空白按空处理")
}

// TestBuildTurnFailedNotice 构造：类型与标题固定、正文截断（票 P2-02）。
func TestBuildTurnFailedNotice(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	n := BuildTurnFailedNotice("n3", "u1", "s1", "API Error 500", strings.Repeat("字", 4100), now)
	assert.Equal(t, NoticeKindTurnFailed, n.Kind)
	assert.Equal(t, NoticeTitleTurnFailed, n.Title)
	assert.Contains(t, string(n.Body), "API Error 500")
	assert.Len(t, []rune(string(n.Body)), NoticeBodyMaxChars, "正文截断到 4000 字符")
	assert.Nil(t, n.ReadAt)

	empty := BuildTurnFailedNotice("n4", "u1", "s1", "", "", now)
	assert.Equal(t, "", string(empty.Body), "两个字段都空时正文为空")
}

// TestBuildPermissionPromptSeenNotice 构造：类型、标题与正文都是固定文案
// （票 P2-02）。
func TestBuildPermissionPromptSeenNotice(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	n := BuildPermissionPromptSeenNotice("n5", "u1", "s1", now)
	assert.Equal(t, NoticeKindPermissionPromptSeen, n.Kind)
	assert.Equal(t, NoticeTitlePermissionPromptSeen, n.Title)
	assert.Equal(t, NoticeBodyPermissionPromptSeen, string(n.Body))
	assert.True(t, n.CreatedAt.Equal(now))
	assert.Nil(t, n.ReadAt)
}

// TestNoticeSummaryOf 摘要视图：RFC3339 UTC、不含正文（加密字段不进
// 事件载荷）、已读时间可空；session 块按调用方给的块原样带出（票 03）。
func TestNoticeSummaryOf(t *testing.T) {
	now := time.Date(2026, 1, 1, 8, 30, 0, 0, time.UTC)
	unread := NoticeSummaryOf(Notice{ID: "n1", ClaudeSessionID: "s1",
		Kind: NoticeKindTurnFinished, Title: "hermes", CreatedAt: now},
		NoticeSessionOf(SessionRef{ID: "s1", DisplayName: "修复登录页", ShortKey: "c3d4"}))
	assert.Equal(t, "n1", unread.ID)
	assert.Equal(t, "s1", unread.SessionID)
	assert.Equal(t, "2026-01-01T08:30:00Z", unread.CreatedAt)
	assert.Nil(t, unread.ReadAt)
	assert.Equal(t, NoticeSession{
		ID: "s1", DisplayName: "修复登录页", ShortKey: "c3d4", Exists: true,
	}, unread.Session, "事件载荷的 session 块与 REST 条目同形")

	at := now.Add(time.Minute)
	read := NoticeSummaryOf(Notice{ID: "n2", ClaudeSessionID: "s1",
		Kind: NoticeKindTurnFinished, Title: "t", CreatedAt: now, ReadAt: &at},
		NoticeSessionMissingOf("s1"))
	require := read.ReadAt
	if assert.NotNil(t, require) {
		assert.Equal(t, "2026-01-01T08:31:00Z", *require)
	}
	assert.Equal(t, NoticeSession{ID: "s1"}, read.Session,
		"会话行被清理后块里只带 id")
}

// TestNoticeSessionBlocks 会话块的两个方向：会话行在场带全部字段，被清理
// 后只带 ID（票 03，spec 第 9 节）。
func TestNoticeSessionBlocks(t *testing.T) {
	present := NoticeSessionOf(SessionRef{ID: "s1", DisplayName: "hermes", ShortKey: "c3d4", SubAgent: true})
	assert.Equal(t, NoticeSession{
		ID: "s1", DisplayName: "hermes", ShortKey: "c3d4", SubAgent: true, Exists: true,
	}, present)

	missing := NoticeSessionMissingOf("s-gone")
	assert.Equal(t, NoticeSession{ID: "s-gone"}, missing, "空块只带 ID、exists 为假")
}

// TestClaudeSessionPresent 在电脑前的判定（system-design 第 4 节）：
// 没有记录算不在；窗口边界（恰好 presence 秒）算在；超过算不在。
func TestClaudeSessionPresent(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	presence := 300 * time.Second

	assert.False(t, ClaudeSessionPresent(nil, now, presence), "没有记录算不在")

	at := now.Add(-301 * time.Second)
	assert.False(t, ClaudeSessionPresent(&at, now, presence), "超过 presence 不在")

	at = now.Add(-300 * time.Second)
	assert.True(t, ClaudeSessionPresent(&at, now, presence), "恰好 presence 算在")

	at = now.Add(-10 * time.Second)
	assert.True(t, ClaudeSessionPresent(&at, now, presence), "刚提交过算在")

	future := now.Add(time.Minute)
	assert.True(t, ClaudeSessionPresent(&future, now, presence), "未来时间（时钟偏差）算在")
}
