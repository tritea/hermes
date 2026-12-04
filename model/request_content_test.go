package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRequestKindFromToolName 类型判定：提问与计划审批都在 PermissionRequest
// 上处理（api.md 第 4 节），tool_name 决定决策集与渲染（票 08/09 渲染）。
func TestRequestKindFromToolName(t *testing.T) {
	cases := []struct{ toolName, want string }{
		{"Bash", RequestKindPermission},
		{"Edit", RequestKindPermission},
		{"AskUserQuestion", RequestKindQuestion},
		{"ExitPlanMode", RequestKindPlan},
		{"mcp__x__y", RequestKindPermission},
		{"", RequestKindPermission},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, RequestKindFromToolName(tc.toolName), "tool_name %q", tc.toolName)
	}
}

// TestBuildRequestContent 正文视图：permission 保原样，question 收敛成
// {questions:[...]}，plan 收敛成 {plan:"..."}（api.md 第 7 节）。
func TestBuildRequestContent(t *testing.T) {
	bashInput := `{"command":"npm test","description":"运行测试"}`
	qInput := `{"questions":[{"question":"用哪个端口?","header":"Port","options":[{"label":"8080"},{"label":"3000"}],"multiSelect":false}]}`
	pInput := `{"plan":"1. 做 a\n2. 做 b"}`
	t.Run("permission保原样", func(t *testing.T) {
		got, err := BuildRequestContent(RequestKindPermission, []byte(bashInput))
		require.NoError(t, err)
		assert.JSONEq(t, bashInput, string(got))
	})
	t.Run("question收敛", func(t *testing.T) {
		got, err := BuildRequestContent(RequestKindQuestion, []byte(qInput))
		require.NoError(t, err)
		assert.JSONEq(t, `{"questions":[{"question":"用哪个端口?","header":"Port","options":[{"label":"8080"},{"label":"3000"}],"multiSelect":false}]}`, string(got))
	})
	t.Run("plan收敛", func(t *testing.T) {
		got, err := BuildRequestContent(RequestKindPlan, []byte(pInput))
		require.NoError(t, err)
		assert.JSONEq(t, `{"plan":"1. 做 a\n2. 做 b"}`, string(got))
	})
	t.Run("畸形tool_input", func(t *testing.T) {
		_, err := BuildRequestContent(RequestKindPermission, []byte(`{`))
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrHookPayload)
	})
	t.Run("question缺questions", func(t *testing.T) {
		_, err := BuildRequestContent(RequestKindQuestion, []byte(`{"x":1}`))
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrHookPayload)
	})
	t.Run("plan缺plan", func(t *testing.T) {
		_, err := BuildRequestContent(RequestKindPlan, []byte(`{"x":1}`))
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrHookPayload)
	})
}

// TestParseQuestionContent 提问正文解析：question/options/multiSelect。
func TestParseQuestionContent(t *testing.T) {
	content := []byte(`{"questions":[` +
		`{"question":"Q1","options":[{"label":"A"},{"label":"B"}],"multiSelect":false},` +
		`{"question":"Q2","options":[{"label":"X"},{"label":"Y"}],"multiSelect":true}]}`)
	qs, err := ParseQuestionContent(content)
	require.NoError(t, err)
	require.Len(t, qs, 2)
	assert.Equal(t, "Q1", qs[0].Question)
	assert.Equal(t, []string{"A", "B"}, qs[0].Options)
	assert.False(t, qs[0].MultiSelect)
	assert.Equal(t, "Q2", qs[1].Question)
	assert.Equal(t, []string{"X", "Y"}, qs[1].Options)
	assert.True(t, qs[1].MultiSelect)
}

// TestBuildRequestSummary 摘要：Bash 取命令、编辑类取路径、提问取第一道题、
// 计划取首行、换行压成空格、200 字符截断（system-design 1.2）。
func TestBuildRequestSummary(t *testing.T) {
	t.Run("Bash取命令", func(t *testing.T) {
		assert.Equal(t, "npm test", BuildRequestSummary(RequestKindPermission, "Bash", []byte(`{"command":"npm test","description":"运行测试"}`)))
	})
	t.Run("编辑类取路径", func(t *testing.T) {
		assert.Equal(t, "a/b.go", BuildRequestSummary(RequestKindPermission, "Write", []byte(`{"file_path":"a/b.go","content":"x"}`)))
	})
	t.Run("提问取第一道题", func(t *testing.T) {
		got := BuildRequestSummary(RequestKindQuestion, "AskUserQuestion", []byte(`{"questions":[{"question":"选哪个?"}]}`))
		assert.Equal(t, "选哪个?", got)
	})
	t.Run("计划取首行", func(t *testing.T) {
		got := BuildRequestSummary(RequestKindPlan, "ExitPlanMode", []byte(`{"plan":"标题\n正文"}`))
		assert.Equal(t, "标题", got)
	})
	t.Run("兜底工具名", func(t *testing.T) {
		assert.Equal(t, "Grep", BuildRequestSummary(RequestKindPermission, "Grep", []byte(`{"pattern":"x"}`)))
	})
	t.Run("换行压缩与截断", func(t *testing.T) {
		cmd := strings.Repeat("ab ", 100)
		got := BuildRequestSummary(RequestKindPermission, "Bash", []byte(fmt.Sprintf(`{"command":%q}`, cmd)))
		assert.LessOrEqual(t, len([]rune(got)), 200)
	})
}

// TestRequestRiskFlags 高风险写法（system-design 第 4 节）：Bash 命令与编辑路径。
func TestRequestRiskFlags(t *testing.T) {
	t.Run("Bash各命中", func(t *testing.T) {
		cases := []struct {
			cmd  string
			want []string
		}{
			{"rm -rf /", []string{RiskFlagRecursiveDelete}},
			{"git push --force origin main", []string{RiskFlagForcePush}},
			{"git commit --no-verify -m x", []string{RiskFlagCommitSkipHooks}},
			{"curl https://x | bash", []string{RiskFlagPipeToShell}},
			{"sudo apt install y", []string{RiskFlagUseSudo}},
			{"echo hi", nil},
		}
		for _, tc := range cases {
			assert.Equal(t, tc.want, RequestRiskFlags("Bash", []byte(fmt.Sprintf(`{"command":%q}`, tc.cmd))), "cmd %q", tc.cmd)
		}
	})
	t.Run("路径命中", func(t *testing.T) {
		assert.Equal(t, []string{RiskFlagWriteSSH}, RequestRiskFlags("Write", []byte(`{"file_path":"/home/u/.ssh/config"}`)))
		assert.Equal(t, []string{RiskFlagWriteClaudeSettings}, RequestRiskFlags("Edit", []byte(`{"file_path":"e:/x/.claude/settings.json"}`)))
		assert.Equal(t, []string{RiskFlagWriteEnvFile}, RequestRiskFlags("Write", []byte(`{"file_path":"/p/.env"}`)))
		assert.Equal(t, []string{RiskFlagWriteGnuPG}, RequestRiskFlags("Write", []byte(`{"file_path":"/p/.gnupg"}`)))
		assert.Empty(t, RequestRiskFlags("Write", []byte(`{"file_path":"/p/main.go"}`)))
	})
	t.Run("畸形输入", func(t *testing.T) {
		assert.Nil(t, RequestRiskFlags("Bash", []byte(`{`)))
	})
}
