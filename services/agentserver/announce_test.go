// 白名单子树判定的纯函数用例（票 12，spec 增补 III 决策 17）：白名单条目
// 的语义是“目录及其全部子目录”——根本身、直接子目录与更深层次都放行；
// 前缀必须收在分隔符边界上（C:/work 不放行 C:/work2）。Windows 大小写
// 不敏感（沿用 SameDir 的平台语义）；平台相关的断言按 GOOS 收敛。
package agentserver_test

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/services/agentserver"
)

func TestUnderWhitelist(t *testing.T) {
	folders := []string{`C:/work/demo`, `C:/work/other`}

	t.Run("根本身放行", func(t *testing.T) {
		assert.True(t, agentserver.UnderWhitelist(`C:/work/demo`, folders))
	})

	t.Run("直接子目录与更深层次放行", func(t *testing.T) {
		assert.True(t, agentserver.UnderWhitelist(`C:/work/demo/subproj`, folders), "根的直接子目录")
		assert.True(t, agentserver.UnderWhitelist(`C:/work/demo/subproj/deeper/x`, folders), "任意深度都在子树内")
		assert.True(t, agentserver.UnderWhitelist(`C:/work/other/anything`, folders), "另一棵根的子树同样放行")
	})

	t.Run("前缀必须收在分隔符边界上", func(t *testing.T) {
		// 验收用例：C:/work 与 C:/work2 只有公共前缀，不是子树关系。
		assert.False(t, agentserver.UnderWhitelist(`C:/work2`, folders), "C:/work2 不是任何白名单根的子目录")
		assert.False(t, agentserver.UnderWhitelist(`C:/work/demoX`, folders), "demoX 不是 demo 的子目录")
		assert.False(t, agentserver.UnderWhitelist(`C:/workX/other`, folders), "workX 不是 work 的子目录")
	})

	t.Run("子树外拒绝", func(t *testing.T) {
		assert.False(t, agentserver.UnderWhitelist(`C:/nope`, folders))
		assert.False(t, agentserver.UnderWhitelist(`D:/work/demo`, folders), "另一块盘的同形路径不是同一目录")
		assert.False(t, agentserver.UnderWhitelist(``, folders), "空 cwd 永不放行")
		assert.False(t, agentserver.UnderWhitelist(`C:/work/demo`, nil), "空白名单全拒")
	})

	t.Run("尾随分隔符清理后按根本身判定", func(t *testing.T) {
		assert.True(t, agentserver.UnderWhitelist(`C:/work/demo/`, folders), "cwd 尾随分隔符清理后就是根本身")
	})

	if runtime.GOOS != "windows" {
		t.Skip("大小写不敏感是 Windows 文件系统语义（其余平台大小写敏感）")
	}
	t.Run("Windows 大小写不敏感", func(t *testing.T) {
		assert.True(t, agentserver.UnderWhitelist(`C:/WORK/demo/SUBPROJ`, folders), "盘符与目录大小写漂移很常见")
		assert.True(t, agentserver.UnderWhitelist(`c:/work/demo`, folders))
		assert.False(t, agentserver.UnderWhitelist(`C:/WORK2`, folders), "大小写折叠不越过分隔符边界")
	})
}
