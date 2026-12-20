package app

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/model"
)

// TestFollowBackfillTrigger_PerToken 票 68 审查第 3 条：按助手令牌触发——
// 空白名单不补也不消耗；助手 A 上报后补 A；同一助手再次上报不补；助手 B
// 随后上报仍补 B；另一台空白名单 C 不补，随后非空仍补 C。确定性同步断言。
func TestFollowBackfillTrigger_PerToken(t *testing.T) {
	dirs := map[string][]string{}
	var ran []string
	trigger := &followBackfillTrigger{
		whitelist: func(tokenID string) ([]string, bool) {
			got, ok := dirs[tokenID]
			return got, ok
		},
		run: func(tok model.APIToken) { ran = append(ran, tok.ID) },
	}
	tokA := model.APIToken{ID: "tok-a", UserID: "u1"}
	tokB := model.APIToken{ID: "tok-b", UserID: "u1"}
	tokC := model.APIToken{ID: "tok-c", UserID: "u2"}

	trigger.OnAnnounce(tokA)
	assert.Empty(t, ran, "没有白名单上报不补")

	dirs[tokA.ID] = []string{}
	trigger.OnAnnounce(tokA)
	assert.Empty(t, ran, "空白名单不补（也不消耗）")

	dirs[tokA.ID] = []string{"C:/work/a"}
	trigger.OnAnnounce(tokA)
	assert.Equal(t, []string{tokA.ID}, ran, "白名单到达后补 A 的")

	trigger.OnAnnounce(tokA)
	assert.Equal(t, []string{tokA.ID}, ran, "同一助手再次上报不补")

	dirs[tokB.ID] = []string{"C:/work/b"}
	trigger.OnAnnounce(tokB)
	assert.Equal(t, []string{tokA.ID, tokB.ID}, ran, "助手 B 随后上报仍补 B 的")

	dirs[tokC.ID] = []string{}
	trigger.OnAnnounce(tokC)
	assert.Equal(t, []string{tokA.ID, tokB.ID}, ran)
	dirs[tokC.ID] = []string{"C:/work/c"}
	trigger.OnAnnounce(tokC)
	assert.Equal(t, []string{tokA.ID, tokB.ID, tokC.ID}, ran, "空白名单不消耗，非空后照常补")

	// nil 触发与空 run 安全。
	var nilTrigger *followBackfillTrigger
	nilTrigger.OnAnnounce(tokA)
	(&followBackfillTrigger{}).OnAnnounce(tokA)
}
