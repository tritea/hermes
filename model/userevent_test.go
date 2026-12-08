package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestUserEventNoticeUpdated 封闭词汇 +1（票 08，api.md 第 9 节）：
// notice.updated 是合法字面量并进入 ValidUserEventType。
func TestUserEventNoticeUpdated(t *testing.T) {
	assert.Equal(t, "notice.updated", string(UserEventNoticeUpdated), "事件类型字面量")
	assert.True(t, ValidUserEventType(string(UserEventNoticeUpdated)), "必须在封闭词汇内")
	assert.True(t, ValidUserEventType("notice.updated"), "字符串字面量也必须在封闭词汇内")
}
