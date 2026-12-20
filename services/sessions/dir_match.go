// dir_match.go 是会话列表用的目录归一与子树判定（票 68）：与
// services/agentserver 的 SameDir/UnderWhitelist 同一口径（平台清理路径、
// Windows 下大小写不敏感、子树前缀必须收在分隔符边界）。复制一份纯函数
// 而不是让 services/sessions 依赖 services/agentserver（避免包间耦合）。
package sessions

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// sameDir 报告两个目录是否是同一个目录（语义同 agentserver.SameDir）。
func sameDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// underWhitelist 报告 cwd 是否落在 folders 任一条目的子树里（含根本身），
// 语义同 agentserver.UnderWhitelist。
func underWhitelist(cwd string, folders []string) bool {
	if cwd == "" {
		return false
	}
	child := filepath.Clean(cwd)
	for _, f := range folders {
		root := filepath.Clean(f)
		if sameDir(child, root) {
			return true
		}
		if underDir(child, root) {
			return true
		}
	}
	return false
}

// underDir 报告 child 是否在 root 的子树内（不含 root 本身）。
func underDir(child, root string) bool {
	if root == "" || len(child) <= len(root) {
		return false
	}
	head := child[:len(root)]
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(head, root) {
			return false
		}
	} else if head != root {
		return false
	}
	if root[len(root)-1] == os.PathSeparator {
		return true
	}
	return child[len(root)] == os.PathSeparator
}
