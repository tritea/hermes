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
