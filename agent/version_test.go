// 版本门禁的用例（票 02）：三段式解析、逐段比较、门禁拒绝路径（解析失败
// 与低于最低版本都拒绝启动）。
package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseVersion(t *testing.T) {
	v, err := parseVersion("2.1.91 (Claude Code)")
	require.NoError(t, err)
	assert.Equal(t, [3]int{2, 1, 91}, v)

	_, err = parseVersion("2.1 (Claude Code)")
	require.Error(t, err, "两段式应解析失败")

	_, err = parseVersion("not-a-version")
	require.Error(t, err)
}

func TestVersionAtLeast(t *testing.T) {
	assert.True(t, versionAtLeast("2.1.91 (Claude Code)", MinClaudeVersion), "等于最低版本应放行")
	assert.True(t, versionAtLeast("2.2.0 (Claude Code)", MinClaudeVersion), "更高版本应放行")
	assert.True(t, versionAtLeast("3.0.1", MinClaudeVersion))
	assert.False(t, versionAtLeast("2.1.90 (Claude Code)", MinClaudeVersion), "低版本应拒绝")
	assert.False(t, versionAtLeast("1.9.9", MinClaudeVersion))
	assert.False(t, versionAtLeast("garbage", MinClaudeVersion), "解析失败按拒绝")
}

// TestVersionAtLeast_InboxGate 票 69：收件箱版本门的边界（2.1.233 拒、
// 2.1.234 收）。
func TestVersionAtLeast_InboxGate(t *testing.T) {
	assert.False(t, versionAtLeast("2.1.233 (Claude Code)", MinInboxClaudeVersion), "2.1.233 没有收件箱")
	assert.True(t, versionAtLeast("2.1.234 (Claude Code)", MinInboxClaudeVersion), "2.1.234 起有收件箱")
	assert.True(t, versionAtLeast("2.1.353 (Claude Code)", MinInboxClaudeVersion))
	assert.False(t, versionAtLeast("garbage", MinInboxClaudeVersion))
}

// TestVersionAtLeast_Malformed 畸形与短版本串：解析失败一律按"不满足"处理，
// 两段式（2.2）不通过；段内按数字比较（2.1.9 < 2.1.10，不是字典序）；带
// 后缀（-rc）不是数字段，按不满足。审查补（票 69）。
func TestVersionAtLeast_Malformed(t *testing.T) {
	assert.False(t, versionAtLeast("2.1.9 (Claude Code)", "2.1.10"),
		"段内按数字比较：9 < 10（字典序会误判 9 > 1）")
	assert.True(t, versionAtLeast("2.1.10 (Claude Code)", "2.1.9"),
		"反方向同样按数字比较：10 > 9 应满足")
	assert.False(t, versionAtLeast("2.2", MinClaudeVersion), "两段式不是三段式，按不满足")
	assert.False(t, versionAtLeast("2", MinClaudeVersion), "一段式按不满足")
	assert.False(t, versionAtLeast("2.1.234-rc", MinInboxClaudeVersion), "带后缀的段不是纯数字，按不满足")
	assert.False(t, versionAtLeast("", MinClaudeVersion), "空串按不满足")
	assert.False(t, versionAtLeast("2.1.x (Claude Code)", MinClaudeVersion), "非数字段按不满足")
}

func TestCheckVersionGate(t *testing.T) {
	// 假 claude 默认报 2.1.91：门禁通过并回显版本行。
	line, err := checkVersionGate(t.Context(), fakeClaudePath)
	require.NoError(t, err)
	assert.Contains(t, line, "2.1.91")

	// 低版本：拒绝启动并提示升级。
	t.Setenv("FAKE_CLAUDE_VERSION", "2.0.0 (Claude Code)")
	_, err = checkVersionGate(t.Context(), fakeClaudePath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "claude update")

	// 版本输出无法解析：同样拒绝。
	t.Setenv("FAKE_CLAUDE_VERSION", "什么都不是")
	_, err = checkVersionGate(t.Context(), fakeClaudePath)
	require.Error(t, err)
}
