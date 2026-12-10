// 可续开 interactive 判定的纯函数用例（票 05b，TDD）：服务端只信自己的一
// 次批量反查结果，不采信代理上报——存在 purpose=agent Token 名下的同键会话
// 行就是代理托管（原地续开），否则是终端会话（必须分叉，ADR-0014）。
package agentserver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnnotateInteractive(t *testing.T) {
	list := []ResumableSession{
		{SessionID: "agent-sid", DisplayName: "代理", Summary: "一", CreatedAt: "2026-12-09T10:00:00Z"},
		{SessionID: "hook-sid", DisplayName: "终端", Summary: "二", CreatedAt: "2026-12-08T10:00:00Z"},
		{SessionID: "ghost-sid", DisplayName: "未记录", Summary: "三"},
	}
	owned := map[string]bool{"agent-sid": true}

	got := annotateInteractive(list, owned)
	require.Len(t, got, 3)
	assert.False(t, got[0].Interactive, "代理托管的会话原地续开")
	assert.True(t, got[1].Interactive, "hook 记录的终端会话必须分叉")
	assert.True(t, got[2].Interactive, "未记录的会话按终端交互会话处理")
	assert.Equal(t, "代理", got[0].DisplayName)
	assert.Equal(t, "2026-12-09T10:00:00Z", got[0].CreatedAt)
	assert.Equal(t, "三", got[2].Summary)
}

// 空集合与 nil 都按“没有任何代理托管行”处理（全部 interactive）。
func TestAnnotateInteractive_EmptyOwned(t *testing.T) {
	got := annotateInteractive([]ResumableSession{{SessionID: "x"}}, nil)
	require.Len(t, got, 1)
	assert.True(t, got[0].Interactive)
}
