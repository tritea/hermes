// whitelist announce 钩子的用例（票 68 收尾）：成功登记后异步通知登记方，
// 且不阻塞帧处理。
package agentserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// TestAnnounceHook_FiredAfterWhitelistAnnounce whitelist.announce 登记成功
// 后回调收到 Token；回调阻塞也不拖住后续帧处理（在独立协程里跑）。
func TestAnnounceHook_FiredAfterWhitelistAnnounce(t *testing.T) {
	h := newHarness(t)
	got := make(chan model.APIToken, 1)
	release := make(chan struct{})
	h.svc.SetAnnounceHook(func(tok model.APIToken) {
		<-release // 模拟慢回调：不得阻塞读循环
		got <- tok
	})
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders: []string{`C:/work/demo`}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return ok
	}, time.Second, 5*time.Millisecond, "白名单应先登记（不等回调）")

	// 回调尚未放行时，后续帧照常被处理（这里用另一条白名单上报验证水位推进）。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 2,
		Folders: []string{`C:/work/demo`, `C:/work/other`}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		ann, ok := h.svc.Announced(agentToken.ID)
		return ok && len(ann.Folders) == 2
	}, time.Second, 5*time.Millisecond, "回调未返回也不阻塞后续帧")

	close(release)
	select {
	case tok := <-got:
		assert.Equal(t, agentToken.ID, tok.ID)
		assert.Equal(t, agentToken.UserID, tok.UserID)
	case <-time.After(time.Second):
		t.Fatal("whitelist announce 后应触发回调")
	}
}
