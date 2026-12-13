package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// qContent 是一条两题的提问正文：Q1 单选，Q2 多选。
var qContent = []byte(`{"questions":[` +
	`{"question":"Q1","options":[{"label":"A"},{"label":"B"}],"multiSelect":false},` +
	`{"question":"Q2","options":[{"label":"X"},{"label":"Y"}],"multiSelect":true}]}`)

// wantIssue 断言问题列表恰好是一条 field/rule。
func wantIssue(t *testing.T, issues []FieldIssue, field, rule string) {
	t.Helper()
	require.Len(t, issues, 1, "issues=%v", issues)
	assert.Equal(t, field, issues[0].Field)
	assert.Equal(t, rule, issues[0].Rule)
}

// TestValidateDecisionForKind 决策校验矩阵：按 api.md 第 7 节决策表。
func TestValidateDecisionForKind(t *testing.T) {
	long := strings.Repeat("附", DecisionMessageMaxRunes+1)

	t.Run("permission合法", func(t *testing.T) {
		for _, in := range []DecisionInput{
			{Type: DecisionTypeAllow},
			{Type: DecisionTypeAllow, RememberTool: true}, // 票 28：来源校验在 service 层
			{Type: DecisionTypeDeny},
			{Type: DecisionTypeDeny, Message: strPtr("先别动 .env")},
			{Type: DecisionTypeDeny, Interrupt: true},
			{Type: DecisionTypeHandback},
		} {
			assert.Empty(t, ValidateDecisionForKind(RequestKindPermission, in, nil), "%+v", in)
		}
	})
	t.Run("question合法", func(t *testing.T) {
		for _, in := range []DecisionInput{
			{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A", "Q2": "X,Y"}},
			{Type: DecisionTypeAnswer, Answers: map[string]string{"Q2": "X, Y"}},
			{Type: DecisionTypeDeny, Message: strPtr("回头再说")},
			{Type: DecisionTypeHandback},
		} {
			assert.Empty(t, ValidateDecisionForKind(RequestKindQuestion, in, qContent), "%+v", in)
		}
	})
	t.Run("plan合法", func(t *testing.T) {
		for _, in := range []DecisionInput{
			{Type: DecisionTypeAllow},
			{Type: DecisionTypeDeny},
			{Type: DecisionTypeHandback},
		} {
			assert.Empty(t, ValidateDecisionForKind(RequestKindPlan, in, nil), "%+v", in)
		}
	})
	t.Run("非法用例", func(t *testing.T) {
		cases := []struct {
			name  string
			kind  string
			in    DecisionInput
			field string
			rule  string
		}{
			// 票 28：remember_tool 只属于 permission 的 allow。
			{"记住只配allow", RequestKindPermission, DecisionInput{Type: DecisionTypeDeny, RememberTool: true}, "remember_tool", "permission_allow_only"},
			{"提问不能记住", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A"}, RememberTool: true}, "remember_tool", "permission_allow_only"},
			{"计划不能记住", RequestKindPlan, DecisionInput{Type: DecisionTypeAllow, RememberTool: true}, "remember_tool", "permission_allow_only"},
			{"未知type", RequestKindPermission, DecisionInput{Type: "maybe"}, "type", "oneof"},
			{"空type", RequestKindPermission, DecisionInput{}, "type", "oneof"},
			{"permission不收answer", RequestKindPermission, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A"}}, "type", "kind"},
			{"question不收allow", RequestKindQuestion, DecisionInput{Type: DecisionTypeAllow}, "type", "kind"},
			{"plan不收answer", RequestKindPlan, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A"}}, "type", "kind"},
			{"interrupt只配deny", RequestKindPermission, DecisionInput{Type: DecisionTypeAllow, Interrupt: true}, "interrupt", "deny_only"},
			{"附言只配deny", RequestKindPermission, DecisionInput{Type: DecisionTypeAllow, Message: strPtr("x")}, "message", "deny_only"},
			{"附言超2000", RequestKindPermission, DecisionInput{Type: DecisionTypeDeny, Message: &long}, "message", "max"},
			{"answers必填", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer}, "answers", "required"},
			{"未知问题键", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"不存在": "A"}}, "answers", "unknown_question"},
			{"非法选项", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "C"}}, "answers", "invalid_option"},
			{"空标签", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A,"}}, "answers", "invalid_option"},
			{"单选多标签", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A,B"}}, "answers", "single_choice"},
			{"畸形正文", RequestKindQuestion, DecisionInput{Type: DecisionTypeAnswer, Answers: map[string]string{"Q1": "A"}}, "answers", "invalid_content"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				content := qContent
				if tc.name == "畸形正文" {
					content = []byte(`{`)
				}
				wantIssue(t, ValidateDecisionForKind(tc.kind, tc.in, content), tc.field, tc.rule)
			})
		}
	})
}

// TestDecodeDecisionInput 决策请求体解码。
func TestDecodeDecisionInput(t *testing.T) {
	in, err := DecodeDecisionInput([]byte(`{"type":"deny","message":"慢点","interrupt":true}`))
	require.NoError(t, err)
	assert.Equal(t, DecisionTypeDeny, in.Type)
	require.NotNil(t, in.Message)
	assert.Equal(t, "慢点", *in.Message)
	assert.True(t, in.Interrupt)

	// 票 28：remember_tool 是 allow 决策的可选附加字段。
	allow, err := DecodeDecisionInput([]byte(`{"type":"allow","remember_tool":true}`))
	require.NoError(t, err)
	assert.True(t, allow.RememberTool)

	_, err = DecodeDecisionInput([]byte(`{`))
	require.Error(t, err)
}

// strPtr 构造字符串指针。
func strPtr(s string) *string { return &s }
