// 白名单上报（票 02、spec 3 决策 6）：代理在每次连接认证通过后上报本地
// 白名单与 claude 版本；服务器只登记与展示，不校验内容（本地配置权威）。
// session.start 的白名单校验以“当前连接的上报”为准——离线即失效，代理
// 重连后重新上报。票 36：下线不再删除登记——最后一条上报降级为“离线
// 快照”保留（LastAnnounced 读）：fp 是机器身份的稳定属性（identity 文件
// 持久，不随连接变化），下线清掉会把网页签名态打回“未配对”，重启代理后
// 窗口期的第一条消息不带签名发出、被 require_signed=all 拒绝（票 32 E2E
// 实测的误导性拒绝“没有通过电脑的验证”）。两个读法：Announced（白名单
// 门禁，只认当前连接的上报——语义不变）与 LastAnnounced（快照/签名态
// 展示，忽略在线与否）；重连后 handleAnnounce 原地覆盖。
package agentserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"git.podcode.net/podcode/hermes/model"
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
	// 票 58：可选模型清单、推理强度档位与新对话缺省值（顺序即展示顺序）。
	// 老代理不上报 → 全为空，网页不出下拉、行取值恒空（行为与今天一致）。
	Models        []OfferedModel
	Efforts       []string
	DefaultModel  string
	DefaultEffort string
}

// announcedEntry 是一条白名单登记：上报内容 + 该上报是否来自当前连接。
// 票 36 起下线不删登记，只把 offline 置真——条目降级为“最后已知快照”，
// 门禁读法（Announced）看不到它，快照读法（LastAnnounced）照常取到。
type announcedEntry struct {
	whitelist AnnouncedWhitelist
	offline   bool
}

// handleAnnounce 处理 whitelist.announce：按 Token 登记（当前连接的上报）。
// 与其他业务帧同一严格 seq 门（票 07）：重复/乱序/跳号的上报不登记也不
// 推进水位——修复前无条件 *watermark = frame.Seq 跳号推进，会吞掉紧随其后
// 的合法业务帧。返回给代理的错误帧（nil 表示成功）。
func (s *Service) handleAnnounce(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	s.annMu.Lock()
	s.announced[tok.ID] = announcedEntry{
		whitelist: AnnouncedWhitelist{
			Folders:       append([]string(nil), frame.Folders...),
			ClaudeVersion: frame.ClaudeVersion,
			ProxyFP:       frame.ProxyFP,
			RequireSigned: frame.RequireSigned,
			Paused:        frame.Paused,
			// 票 58：清单按值复制（调用方/帧解码后的切片归读循环所有）。
			Models:        append([]OfferedModel(nil), frame.Models...),
			Efforts:       append([]string(nil), frame.Efforts...),
			DefaultModel:  frame.DefaultModel,
			DefaultEffort: frame.DefaultEffort,
		},
		offline: false,
	}
	s.annMu.Unlock()
	*watermark = frame.Seq
	// 票 68：白名单快照已登记，通知登记方（内部协程，不阻塞读循环）。
	s.fireAnnounceHook(tok)
	return nil
}

// SetAnnounceHook 登记 whitelist.announce 成功登记后的回调（票 68：按助手
// 令牌在白名单快照首次到位后补一轮）。回调在独立协程里执行并 recover
// 恐慌，不阻塞帧处理；只保留最后一个，nil 清除。
func (s *Service) SetAnnounceHook(fn func(tok model.APIToken)) {
	s.announceHookMu.Lock()
	s.announceHook = fn
	s.announceHookMu.Unlock()
}

// fireAnnounceHook 异步触发登记的回调。读循环不被回调的耗时或恐慌拖住。
func (s *Service) fireAnnounceHook(tok model.APIToken) {
	s.announceHookMu.RLock()
	fn := s.announceHook
	s.announceHookMu.RUnlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("announce hook panicked", "token_id", tok.ID, "err", r)
			}
		}()
		fn(tok)
	}()
}

// Announced 取某 Token 当前连接上报的白名单；没有当前连接的有效上报
// （离线或未上报）时返回 false。web 新建会话入口（票 05）从这里取“在线
// 代理的白名单”，whitelistOf 的离线门禁依赖这一 ok 语义。票 36：下线的
// 登记只是降级为快照（见 markOffline），这里看不到——白名单门禁“离线即
// 失效”的语义不变。
func (s *Service) Announced(tokenID string) (AnnouncedWhitelist, bool) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	got, ok := s.announced[tokenID]
	if !ok || got.offline {
		return AnnouncedWhitelist{}, false
	}
	// 返回副本：调用方改切片不能改到登记值（不可变原则）。
	return copyWhitelist(got.whitelist), true
}

// LastAnnounced 取某 Token 最后一次上报的白名单（票 36）：离线也返回——
// fp 是机器身份的稳定属性（identity 文件持久，不随连接变化），网页快照与
// 签名态据此跨断线稳定。从未上报过的 Token 返回 false（不凭空出现指纹）。
// 安全边界：fp 真的过期时（用户离线期间换了 identity），页面签出的签名到
// 代理处照样对不上新钥匙、拒绝不变——代理侧验签是权威门，快照没有伪造面。
// 快照展示与签名态判断用这个读法；白名单门禁必须继续用 Announced。
func (s *Service) LastAnnounced(tokenID string) (AnnouncedWhitelist, bool) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	got, ok := s.announced[tokenID]
	if !ok {
		return AnnouncedWhitelist{}, false
	}
	return copyWhitelist(got.whitelist), true
}

// copyWhitelist 返回登记内容的副本（不可变原则：调用方改切片不能改到登记值）。
func copyWhitelist(w AnnouncedWhitelist) AnnouncedWhitelist {
	return AnnouncedWhitelist{
		Folders:       append([]string(nil), w.Folders...),
		ClaudeVersion: w.ClaudeVersion,
		ProxyFP:       w.ProxyFP,
		RequireSigned: w.RequireSigned,
		Paused:        w.Paused,
		Models:        append([]OfferedModel(nil), w.Models...),
		Efforts:       append([]string(nil), w.Efforts...),
		DefaultModel:  w.DefaultModel,
		DefaultEffort: w.DefaultEffort,
	}
}

// markOffline 把一个 Token 的登记降级为离线快照（票 36，替代旧的下线整条
// 删除）：WHY 下线不清指纹——fp 是机器身份的稳定属性，清了会把页面打回
// “未配对”，重启代理后窗口期第一条消息裸发被 require_signed=all 拒绝；
// 保留无伪造面（代理侧验签是权威门），重连后 handleAnnounce 原地覆盖。
// 从未上报过的 Token 没有条目可降级，保持无登记。
func (s *Service) markOffline(tokenID string) {
	s.annMu.Lock()
	defer s.annMu.Unlock()
	got, ok := s.announced[tokenID]
	if !ok {
		return
	}
	s.announced[tokenID] = announcedEntry{whitelist: got.whitelist, offline: true}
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
