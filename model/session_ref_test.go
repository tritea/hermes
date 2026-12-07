// session_ref_test.go：会话标识摘要的纯函数用例（票 02，spec 4.1 与
// 第 8 节拍板：短标识 4 位、子代理独立、display_name 标题优先）。
package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSessionShortKeyOf 短标识：主会话取 session_key 末 4 位、子代理行取
// agent_id 末 4 位；不足 4 位取全长；统一转小写。
func TestSessionShortKeyOf(t *testing.T) {
	cases := []struct {
		name       string
		sessionKey string
		agentID    string
		want       string
	}{
		{"主会话取 session_key 末 4 位", "short-main-a1b2c3d4", "", "c3d4"},
		{"子代理行取 agent_id 末 4 位", "short-main-a1b2c3d4", "agent-99w1x2y3", "x2y3"},
		{"不足 4 位取全长", "ab", "", "ab"},
		{"子代理不足 4 位取全长", "short-main-a1b2c3d4", "x9", "x9"},
		{"大写转小写", "SHORT-MAIN-A1B2C3D4", "", "c3d4"},
		{"子代理大写转小写", "short-main-a1b2c3d4", "AGENT-99W1X2Y3", "x2y3"},
		{"两端为空返回空串", "", "", ""},
		{"agent_id 只有空白按主会话取", "short-main-a1b2c3d4", "  ", "c3d4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SessionShortKeyOf(tc.sessionKey, tc.agentID))
		})
	}
}

// TestSessionDisplayNameOf 展示名：标题优先（空白标题不算），没有标题
// 回退项目名。
func TestSessionDisplayNameOf(t *testing.T) {
	cases := []struct {
		name        string
		title       string
		projectName string
		want        string
	}{
		{"标题优先", "修复登录页", "hermes", "修复登录页"},
		{"没有标题回退项目名", "", "hermes", "hermes"},
		{"空白标题回退项目名", "  ", "hermes", "hermes"},
		{"两者都空返回空串", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SessionDisplayNameOf(tc.title, tc.projectName))
		})
	}
}

// TestSessionRefOf 从会话行拼标识摘要：主会话与子代理行各一个方向。
func TestSessionRefOf(t *testing.T) {
	main := SessionRefOf(ClaudeSession{
		ID: "row-1", SessionKey: "short-main-a1b2c3d4", AgentID: "",
		Title: "修复登录页", ProjectName: "hermes",
	})
	assert.Equal(t, SessionRef{
		ID: "row-1", DisplayName: "修复登录页", ShortKey: "c3d4", SubAgent: false,
	}, main, "主会话：展示名用标题、短标识取 session_key")

	sub := SessionRefOf(ClaudeSession{
		ID: "row-2", SessionKey: "short-main-a1b2c3d4", AgentID: "agent-99w1x2y3",
		Title: "", ProjectName: "hermes",
	})
	assert.Equal(t, SessionRef{
		ID: "row-2", DisplayName: "hermes", ShortKey: "x2y3", SubAgent: true,
	}, sub, "子代理行：展示名回退项目名、短标识取 agent_id、SubAgent 为真")
}
