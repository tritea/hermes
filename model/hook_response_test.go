package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closedResponseShapes 是 api.md 第 4 节回应表的封闭集合。每一行断言
// 一种形态编出来的 JSON 逐字等于契约；票 10 扩展时在这里加行，
// 加不进表里的形态（构造不出来）就是封闭性的证明。
var closedResponseShapes = []struct {
	name  string
	resp  HookResponse
	bytes string
}{
	{"空回应", EmptyHookResponse(), `{}`},
	{"同意", AllowHookResponse(), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`},
	{"拒绝带附言", DenyHookResponse("先别动这条命令"), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"先别动这条命令"}}}`},
	{"拒绝无附言", DenyHookResponse(""), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}`},
	{"拒绝并停止", DenyInterruptHookResponse("停下"), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true,"message":"停下"}}}`},
	{"拒绝并停止无附言", DenyInterruptHookResponse(""), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true}}}`},
	{"提问得到答案", AnsweredHookResponse([]byte(`{"questions":[],"answers":{"Q":"A"}}`)), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"questions":[],"answers":{"Q":"A"}}}}}`},
	{"计划被同意", PlanApprovedHookResponse([]byte(`{"plan":"做 x"}`)), `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"plan":"做 x"}}}}`},
	{"带指令续做", BlockHookResponse("继续做收尾"), `{"decision":"block","reason":"继续做收尾"}`},
}

// TestHookResponseClosedSet 封闭性断言：回应编码器能产出的每一种 JSON
// 都在 api.md 第 4 节的表里，一个不多、一个不少。
func TestHookResponseClosedSet(t *testing.T) {
	assert.Len(t, closedResponseShapes, 9, "票 11 的带指令续做补进来后共九种（附带指令另行单测）")
	for _, shape := range closedResponseShapes {
		encoded, err := EncodeHookResponse(shape.resp)
		require.NoError(t, err, "kind %q", shape.resp.Kind)
		assert.Equal(t, shape.bytes, string(encoded), "%s 必须逐字等于 api.md 第 4 节的形态", shape.name)
	}
}

// TestHookResponseRejectsUnknownKind 不在封闭集合里的 Kind 编码不出来：
// 回应只能是服务端构造的形态（ADR-0004）。
func TestHookResponseRejectsUnknownKind(t *testing.T) {
	unknown := []HookResponseKind{
		"",
		"additionalContext",
		"hookSpecificOutput",
		"HOOKRESPONSEALLOW",
	}
	for _, kind := range unknown {
		_, err := EncodeHookResponse(HookResponse{Kind: kind})
		require.Error(t, err, "kind %q 不该编码得出来", kind)
	}
}

// TestEmptyHookResponse 热路径助手：不等待的路径全部回空回应。
func TestEmptyHookResponse(t *testing.T) {
	encoded, err := EncodeHookResponse(EmptyHookResponse())
	require.NoError(t, err)
	assert.Equal(t, `{}`, string(encoded))
}

// TestBuildResponseForRequest 终态到回应的映射表（system-design 2.1 回应表）：
// 每个终态编出的回应形态逐字对上契约；pending 编不出回应。
func TestBuildResponseForRequest(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	msg := []byte("注意 .env")
	answers := []byte(`{"Q1":"A"}`)
	cases := []struct {
		name   string
		status string
		req    func() Request
		want   string
	}{
		{"approved", RequestStatusApproved, func() Request {
			return Request{ID: "r1", Status: RequestStatusApproved}
		}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`},
		{"denied带附言", RequestStatusDenied, func() Request {
			return Request{ID: "r1", Status: RequestStatusDenied, DecisionMessage: msg}
		}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"注意 .env"}}}`},
		{"denied_interrupt", RequestStatusDeniedInterrupt, func() Request {
			return Request{ID: "r1", Status: RequestStatusDeniedInterrupt, DecisionMessage: msg}
		}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true,"message":"注意 .env"}}}`},
		{"denied_timeout带预设附言", RequestStatusDeniedTimeout, func() Request {
			return Request{ID: "r1", Status: RequestStatusDeniedTimeout, DecisionMessage: []byte("不在电脑前，先拒绝")}
		}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"不在电脑前，先拒绝"}}}`},
		{"answered带answers", RequestStatusAnswered, func() Request {
			return Request{ID: "r1", Status: RequestStatusAnswered,
				Content: []byte(`{"questions":[{"question":"Q1","options":[{"label":"A"}]}]}`),
				Answers: answers}
		}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"answers":{"Q1":"A"},"questions":[{"question":"Q1","options":[{"label":"A"}]}]}}}}`},
		{"handed_back", RequestStatusHandedBack, func() Request {
			return Request{ID: "r1", Status: RequestStatusHandedBack}
		}, `{}`},
		{"expired", RequestStatusExpired, func() Request {
			return Request{ID: "r1", Status: RequestStatusExpired}
		}, `{}`},
		{"client_gone", RequestStatusClientGone, func() Request {
			return Request{ID: "r1", Status: RequestStatusClientGone}
		}, `{}`},
		{"abandoned", RequestStatusAbandoned, func() Request {
			return Request{ID: "r1", Status: RequestStatusAbandoned}
		}, `{}`},
		{"pending编不出", RequestStatusPending, func() Request {
			return Request{ID: "r1", Status: RequestStatusPending}
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := BuildResponseForRequest(tc.req())
			if tc.name == "pending编不出" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			encoded, err := EncodeHookResponse(resp)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(encoded))
		})
	}
	_ = now
}
