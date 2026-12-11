// 白名单上报（票 02、spec 3 决策 6）：代理在每次连接认证通过后上报本地
// 白名单与 claude 版本；服务器只登记与展示，不校验内容（本地配置权威）。
// session.start 的白名单校验以“当前连接的上报”为准——离线即失效，代理
// 重连后重新上报。
package agentserver

import (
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

// AnnouncedWhitelist 是一条白名单上报：目录列表与代理本机的 claude 版本
// （排障可见，spec 第 6 节风险项）。
type AnnouncedWhitelist struct {
	Folders       []string
	ClaudeVersion string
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
	}, true
}

// clearAnnounced 清除一个 Token 的白名单登记（连接下线时由下线回调触发）。
func (s *Service) clearAnnounced(tokenID string) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	delete(s.announced, tokenID)
}

// inWhitelist 报告 cwd 是否在白名单里：按清理后的路径精确匹配（web 从
// 上报列表里选目录，代理也只认自己上报过的条目）。大小写不敏感仅用于
// Windows 盘符/大小写漂移的容错，语义仍是“精确目录”而非“子目录放行”。
func inWhitelist(cwd string, folders []string) bool {
	for _, f := range folders {
		if SameDir(cwd, f) {
			return true
		}
	}
	return false
}
