// 白名单上报（票 02、spec 3 决策 6）：代理在每次连接认证通过后上报本地
// 白名单与 claude 版本；服务器只登记与展示，不校验内容（本地配置权威）。
// session.start 的白名单校验以“当前连接的上报”为准——离线即失效，代理
// 重连后重新上报。
package agentserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SameDir 报告两个目录是否是同一个目录：两侧都按平台语义清理后比较。
// Windows 文件系统大小写不敏感（盘符与大小写漂移很常见），比较按
// EqualFold；其余平台按大小写敏感。代理（agent/）与服务器共用这一条
// 判定，保证两侧的白名单语义一致。
func SameDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// AnnouncedWhitelist 是一条白名单上报：目录列表、代理本机的 claude 版本
// （排障可见，spec 第 6 节风险项），以及票 24 的本机指纹与签名门禁档位
// （网页据此提示“需要配对才能远程操作”）。
type AnnouncedWhitelist struct {
	Folders       []string
	ClaudeVersion string
	ProxyFP       string
	RequireSigned string
	// Paused 是代理本机急停状态（票 27）：true 表示远程助手暂停接单。
	Paused bool
}

// handleAnnounce 处理 whitelist.announce：按 Token 登记（连接级生命周期，
// 断线清除）。与其他业务帧同一严格 seq 门（票 07）：重复/乱序/跳号的上报
// 不登记也不推进水位——修复前无条件 *watermark = frame.Seq 跳号推进，会
// 吞掉紧随其后的合法业务帧。返回给代理的错误帧（nil 表示成功）。
func (s *Service) handleAnnounce(tokenID string, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	s.annMu.Lock()
	s.announced[tokenID] = AnnouncedWhitelist{
		Folders:       append([]string(nil), frame.Folders...),
		ClaudeVersion: frame.ClaudeVersion,
		ProxyFP:       frame.ProxyFP,
		RequireSigned: frame.RequireSigned,
		Paused:        frame.Paused,
	}
	s.annMu.Unlock()
	*watermark = frame.Seq
	return nil
}

// Announced 取某 Token 当前连接上报的白名单；没有上报（离线或未上报）时
// 返回 false。web 新建会话入口（票 05）从这里取“在线代理的白名单”。
func (s *Service) Announced(tokenID string) (AnnouncedWhitelist, bool) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	got, ok := s.announced[tokenID]
	if !ok {
		return AnnouncedWhitelist{}, false
	}
	// 返回副本：调用方改切片不能改到登记值（不可变原则）。
	return AnnouncedWhitelist{
		Folders:       append([]string(nil), got.Folders...),
		ClaudeVersion: got.ClaudeVersion,
		ProxyFP:       got.ProxyFP,
		RequireSigned: got.RequireSigned,
		Paused:        got.Paused,
	}, true
}

// clearAnnounced 清除一个 Token 的白名单登记（连接下线时由下线回调触发）。
func (s *Service) clearAnnounced(tokenID string) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	delete(s.announced, tokenID)
}

// UnderWhitelist 报告 cwd 是否落在白名单某条目的子树里（票 12，spec 增补
// III 决策 17）：白名单条目的语义是“该目录及其全部子目录”——根本身、
// 直接子目录与任意深度都在内。前缀匹配在分隔符边界上收口（C:/work 放行
// C:/work/demo，不放行 C:/work2——公共前缀不等于子树关系）。两侧都先按
// 平台语义清理路径；Windows 文件系统大小写不敏感，前缀比较按 EqualFold
// （沿用 SameDir 的平台语义）。代理（agent/）与服务器共用这一纯函数：
// 服务器校验与代理校验对同一 cwd 必须得出同一结论（对账，spec 3 决策 6）。
func UnderWhitelist(cwd string, folders []string) bool {
	if cwd == "" {
		return false
	}
	child := filepath.Clean(cwd)
	for _, f := range folders {
		root := filepath.Clean(f)
		if SameDir(child, root) {
			return true
		}
		if underDir(child, root) {
			return true
		}
	}
	return false
}

// underDir 报告 child 是否在 root 的子树内（不含 root 本身）：root 前缀 +
// 分隔符边界。根以分隔符结尾（POSIX 的 "/"、Windows 盘符根 "C:\"）时任何
// 非空余量都在子树内；其余要求边界字符是分隔符——"C:/work" 与 "C:/work2"
// 的公共前缀到 'k' 截止，边界字符不是分隔符，不匹配。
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
		// 根本身就是分隔符（"C:\"、"/"）：余下任意非空路径都是子树内。
		return true
	}
	return child[len(root)] == os.PathSeparator
}
