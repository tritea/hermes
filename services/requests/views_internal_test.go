// 票 27：代理本机风险原因并入现有 risk_flags 的纯逻辑用例。
package requests

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeRiskFlags_AppendsMissingWithoutMutation(t *testing.T) {
	existing := []string{"recursive_delete"}
	merged := mergeRiskFlags(existing, []string{"out_of_whitelist", "recursive_delete", "disallowed_mcp"})
	assert.Equal(t, []string{"recursive_delete", "out_of_whitelist", "disallowed_mcp"}, merged) // 去重保序
	assert.Equal(t, []string{"recursive_delete"}, existing, "输入不被改动")
}

func TestMergeRiskFlags_EmptyAndDefensive(t *testing.T) {
	assert.Empty(t, mergeRiskFlags(nil, nil))
	assert.Equal(t, []string{"out_of_whitelist"}, mergeRiskFlags(nil, []string{"", "out_of_whitelist"}))
}
