// 事件流词汇用例（票 08）：notice.updated 进入封闭词汇后 Append 才会
// 接受。用字符串字面量断言（词汇未扩前这里是 RED：Append 拒绝写入）。
package userfeed_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestAppend_NoticeUpdatedInVocabulary notice.updated 进封闭词汇（票 08）：
// Append 接受该类型并原样落库；ref_id 与 payload 契约不变。
func TestAppend_NoticeUpdatedInVocabulary(t *testing.T) {
	h := start(t)
	ev := mustAppend(t, h.Svc, "u1", model.UserEventType("notice.updated"),
		map[string]any{"read_at": "2026-01-01T00:01:00Z"})
	assert.Equal(t, "notice.updated", string(ev.Type), "事件类型字面量")
	assert.Equal(t, "ref-1", ev.RefID)
	require.Equal(t, map[string]any{"read_at": "2026-01-01T00:01:00Z"}, ev.Payload)
}
