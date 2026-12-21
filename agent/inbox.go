// 会话收件箱（票 69，spec 决策 80）：Claude Code ≥ 2.1.234 给每个会话在本机
// 绑定一个消息收件箱（原生 Windows 是命名管道），地址与令牌经环境变量
// CLAUDE_CODE_MESSAGING_SOCKET / CLAUDE_CODE_MESSAGING_TOKEN 导出给 hook。
// 转发 hook 在白名单判定之后把当前会话的地址与令牌覆盖写进
// `~/.hermes-agent/inbox/<会话键>.json`（0600，临时文件 + rename 原子写，
// 多会话并行互不竞争、同一会话重复上报就是覆盖）；SessionEnd 删除对应文件
// 并顺手清理 30 天前的旧文件。远程助手主进程收到插话帧时按会话键读条目、
// 按 research §13.5 实测的两行配方（auth 行 + user 纯文本行）投递。
//
// 红线：地址与令牌不出这台电脑——不进帧、不进日志、不进审计、不进服务器。
// 本文件的全部错误路径只返回/记录封闭词（fallbackReasonOf、stderr 一行），
// 管道地址、令牌与错误原文（net.Dial 的错误含地址）一律不外传。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// 收件箱相关的环境变量名（Claude Code 导出给 hook 与 Bash 命令，research §13.5）。
const (
	inboxSocketEnv = "CLAUDE_CODE_MESSAGING_SOCKET"
	inboxTokenEnv  = "CLAUDE_CODE_MESSAGING_TOKEN"
)

// 投递预算（票 69 §2.6）：连接 1s + auth 与 user 行之间 100ms + 关闭前静默
// 500ms，总上限约 1.6s——远小于服务器等 instruction.result 的 15s。
const (
	inboxDialBudget = time.Second
	inboxWriteGap   = 100 * time.Millisecond
	inboxCloseDelay = 500 * time.Millisecond
	// inboxStaleAfter 是收件箱条目的清理时限（SessionEnd 时顺手清旧文件）。
	// 不做人工过期：管道地址的有效性与时间无关，连接失败才是真信号。
	inboxStaleAfter = 30 * 24 * time.Hour
)

// inboxTotalBudget 是整个投递尝试的封顶（票 69 §2.6"总上限 3 秒"；审查修
// 复 3）：管道对端不读时 conn.Write 可能无限阻塞——到点看门狗强制关闭连
// 接（阻塞中的 Write 随关闭返回），该次投递按 timeout 收敛回 hook 通道，
// 服务器在 15 秒的回执等待内就拿到结果。变量而非常量：测试缩小时限的缝。
var inboxTotalBudget = 3 * time.Second

// 收件箱投递失败的封闭哨兵（deliverToInbox 只返回它们，原始错误就地丢弃
// ——net.Dial / os.OpenFile 的错误原文含管道地址，绝不能向上传）。
var (
	errInboxDialFailed  = errors.New("inbox dial failed")
	errInboxWriteFailed = errors.New("inbox write failed")
	errInboxTimedOut    = errors.New("inbox timed out")
)

// inboxSessionIDRe 是会话键的合法形态（UUID：字母数字与连字符）。别的形态
// 一律不写不读——防路径穿越。
var inboxSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// inboxEntry 是一个会话的收件箱索引（inbox/<会话键>.json 的内容）。
// Socket/Token 是 Claude Code 导出的收件箱地址与令牌；Cwd 是这次 hook 的
// 工作目录（主进程投递前复核"条目还在不在我的允许文件夹"）；SeenAt 只给
// 排障与清理用。
type inboxEntry struct {
	Socket string `json:"socket"`
	Token  string `json:"token"`
	Cwd    string `json:"cwd"`
	SeenAt string `json:"seen_at"`
}

// inboxSessionIDValid 报告会话键是否可作文件名（只允许 [A-Za-z0-9-]）。
func inboxSessionIDValid(sessionID string) bool {
	return inboxSessionIDRe.MatchString(sessionID)
}

// inboxPath 是某会话的条目文件路径；会话键不合法返回 false。
func inboxPath(dir, sessionID string) (string, bool) {
	if !inboxSessionIDValid(sessionID) {
		return "", false
	}
	return filepath.Join(dir, sessionID+".json"), true
}

// writeInboxEntry 覆盖写一个会话的收件箱条目（0600，同目录临时文件 +
// rename 原子替换；目录 0700 一并建）。写失败返回错误但错误里只有路径，
// 没有地址与令牌。
func writeInboxEntry(dir, sessionID string, entry inboxEntry) error {
	path, ok := inboxPath(dir, sessionID)
	if !ok {
		return errors.New("invalid inbox session id")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("failed to marshal inbox entry: %w", err)
	}
	return writePrivateFile(path, append(raw, '\n'))
}

// removeInboxEntry 删除一个会话的收件箱条目（会话结束即失效）；文件本来
// 就不存在不算错误（幂等）。
func removeInboxEntry(dir, sessionID string) error {
	path, ok := inboxPath(dir, sessionID)
	if !ok {
		return errors.New("invalid inbox session id")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// readInboxEntry 读一个会话的收件箱条目：文件缺失、损坏、缺地址或缺令牌
// 都按"没有收件箱"处理（投递退回 hook 通道；hook 下次覆盖重写）。
func readInboxEntry(dir, sessionID string) (inboxEntry, bool) {
	path, ok := inboxPath(dir, sessionID)
	if !ok {
		return inboxEntry{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return inboxEntry{}, false
	}
	var entry inboxEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return inboxEntry{}, false
	}
	if strings.TrimSpace(entry.Socket) == "" || strings.TrimSpace(entry.Token) == "" {
		return inboxEntry{}, false
	}
	return entry, true
}

// pruneInboxDir 清理 olderThan 之前的旧条目（尽力而为：读目录或删文件失败
// 都静默跳过，下次 SessionEnd 再试）。只删 *.json——临时文件残留等别的
// 名字不动。
func pruneInboxDir(dir string, olderThan time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-olderThan)
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// inboxAuthLine / inboxUserLine 是两行配方的线上形状（research §13.5 实测）：
// 第一行 auth（Windows 必需），第二行 user、content 是纯文本（JSON 转义交
// 给 encoding/json）。
type inboxAuthLine struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

type inboxUserLine struct {
	Type    string          `json:"type"`
	Message inboxUserMarker `json:"message"`
}

type inboxUserMarker struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// inboxConn 是收件箱连接需要的最小面（*os.File 与 net.Conn 都满足）。
type inboxConn interface {
	Write([]byte) (int, error)
	Close() error
}

// inboxDialer 连接收件箱端点（票 69：Windows 命名管道、类 Unix 域套接字）。
// 独立接口是为了单测：内存双工桩替代真管道，真管道只在本地端到端里验。
type inboxDialer interface {
	DialInbox(addr string) (inboxConn, error)
}

// pipeOrUnixDialer 是生产用的连接器：Windows 走命名管道（管道忙重试，见
// inboxdial_windows.go），类 Unix 走域套接字（见 inboxdial_unix.go）。
type pipeOrUnixDialer struct{}

// defaultInboxDialer 是投递的缺省连接器（测试缝 m.cfg.DialInbox 为空时用）。
var defaultInboxDialer inboxDialer = pipeOrUnixDialer{}

// deliverToInbox 按 research §13.5 实测的两行配方投递：连上后先写 auth 行，
// 停 inboxWriteGap，再写 user 行（正文纯文本，JSON 转义交给 encoding/json），
// 停 inboxCloseDelay 后关闭。不读回应（服务端对任何行都不回包）；成功与
// 否只能从会话行为看出（已知限制，api.md 写明）。
//
// 错误只返回封闭哨兵（fallbackReasonOf 映射成封闭词）：连接失败/超时 →
// errInboxDialFailed / errInboxTimedOut；auth 或 user 行写失败 →
// errInboxWriteFailed。原始错误（含管道地址）在这里就地丢弃。
func deliverToInbox(dialer inboxDialer, entry inboxEntry, text string) error {
	if dialer == nil {
		dialer = defaultInboxDialer
	}
	conn, err := dialer.DialInbox(entry.Socket)
	if err != nil {
		if isInboxTimeoutErr(err) {
			return errInboxTimedOut
		}
		return errInboxDialFailed
	}
	defer conn.Close()

	// 看门狗（审查修复 3）：整个尝试 inboxTotalBudget 封顶；对端不读时
	// Write 无限阻塞，到点强制关闭连接把它解出来，按 timeout 收敛。
	var expired atomic.Bool
	watchdog := time.AfterFunc(inboxTotalBudget, func() {
		expired.Store(true)
		_ = conn.Close()
	})
	defer watchdog.Stop()

	authLine, err := json.Marshal(inboxAuthLine{Type: "auth", Token: entry.Token})
	if err != nil {
		return inboxWriteErr(&expired)
	}
	if _, err := conn.Write(append(authLine, '\n')); err != nil {
		return inboxWriteErr(&expired)
	}

	time.Sleep(inboxWriteGap)

	userLine, err := json.Marshal(inboxUserLine{
		Type:    "user",
		Message: inboxUserMarker{Role: "user", Content: text},
	})
	if err != nil {
		return inboxWriteErr(&expired)
	}
	if _, err := conn.Write(append(userLine, '\n')); err != nil {
		return inboxWriteErr(&expired)
	}

	time.Sleep(inboxCloseDelay)
	return nil
}

// inboxWriteErr 把写失败按看门狗状态收敛成封闭哨兵：被看门狗打断 →
// timeout；其余 → write_failed。
func inboxWriteErr(expired *atomic.Bool) error {
	if expired.Load() {
		return errInboxTimedOut
	}
	return errInboxWriteFailed
}

// fallbackReasonOf 把投递错误收敛成封闭词（票 69 §2.1 的词汇，与服务器侧
// InterjectFallbackReasons 同一清单）：只给 instruction.result 的
// fallback_reason、本机审计与日志。
func fallbackReasonOf(err error) string {
	switch {
	case errors.Is(err, errInboxTimedOut):
		return "timeout"
	case errors.Is(err, errInboxWriteFailed):
		return "write_failed"
	case errors.Is(err, errInboxDialFailed):
		return "connect_failed"
	default:
		return "internal"
	}
}

// isInboxTimeoutErr 报告连接错误是否属于超时（区别于连不上）。
func isInboxTimeoutErr(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// recordInboxFromRelayEnv 是转发 hook 侧的收件箱索引维护（白名单判定之后
// 调用）：session-end 删除对应条目并顺手清理 30 天前的旧文件；其余事件在
// 两个环境变量齐全且会话键合法时覆盖写。变量缺一个不写——低于 2.1.234 的
// Claude Code 不导出它们，环境变量存在与否就是版本门。目录为空（直接调
// runHookRelay 的测试没注入）整段跳过——生产入口 runHookRelayGuarded 会填
// 缺省目录（票 69 审查修复 2：测试永不触碰真实 ~/.hermes-agent）。写失败
// 只给 stderr 一行封闭词（不影响转发；hook 下次覆盖重写）。
func recordInboxFromRelayEnv(in relayInput, spec hookEventSpec, sessionID, cwd string) {
	dir := strings.TrimSpace(in.InboxDir)
	if dir == "" {
		return
	}
	if spec.Event == "SessionEnd" {
		if inboxSessionIDValid(sessionID) {
			_ = removeInboxEntry(dir, sessionID)
		}
		pruneInboxDir(dir, inboxStaleAfter)
		return
	}
	socket := strings.TrimSpace(in.Getenv(inboxSocketEnv))
	token := strings.TrimSpace(in.Getenv(inboxTokenEnv))
	if socket == "" || token == "" || !inboxSessionIDValid(sessionID) {
		return
	}
	if err := writeInboxEntry(dir, sessionID, inboxEntry{
		Socket: socket,
		Token:  token,
		Cwd:    cwd,
		SeenAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil && in.Stderr != nil {
		fmt.Fprintln(in.Stderr, "hook：记录收件箱条目失败（本地文件未写入，不影响转发）")
	}
}
