// 本机审计文件（票 23，security-design §5 A 层）：代理把每次远程发起的动作
// 追加写入本机 JSONL 审计文件（仅追加、0600、互斥保护）——"下次回到电脑
// 能看到我不在时远程做了什么"。路径由 security.audit_log 配置；未配置
// （单测缺省）时 Record 是空操作。
package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// AuditEntry 是一条本机审计记录（票 23）：字段按 omitempty 只在相关时出现。
type AuditEntry struct {
	// TS 是记录时刻（UTC，RFC3339 纳秒）。
	TS string `json:"ts"`
	// Action 是动作封闭词汇：session.start / session.resume / message.send /
	// session.interrupt / session.stop / permission.request /
	// permission.decision / permission.remembered / permission.auto_allowed /
	// policy.denied / pause.activated / image.fetch（票 54：取图的成功与拒
	// 绝各一条，只记 id、变体与字节数，不记数据）。
	Action string `json:"action"`
	// SessionRowID 是会话行 ID（服务器下发的稳定键）。
	SessionRowID string `json:"session_row_id,omitempty"`
	// ClientIP 是来源 IP（服务器在指令帧上透传 contextx.IP，票 23）。
	ClientIP string `json:"client_ip,omitempty"`
	// Tool/Risk/Decision/Reason 是权限路径的补充字段；Detail 是票 24 验签
	// 失败的细分原因（ts_skew / nonce_replay / sig / device），排障可见。
	Tool     string `json:"tool,omitempty"`
	Risk     string `json:"risk,omitempty"`
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// RememberTool 标记本次决策带了“本对话内不再询问”（票 28）：权限
	// 决策的附注里能看出这次放行是否会给本次对话留下记忆。
	RememberTool bool `json:"remember_tool,omitempty"`
	// Count/FirstAt 是 transcript 外部写入审计的补充字段（票 33）：一批外
	// 部行上传的条数与批内最早的时间戳（transcript 原值）。
	Count   int    `json:"count,omitempty"`
	FirstAt string `json:"first_at,omitempty"`
}

// auditFilePerm 是审计文件权限（0600：只属主可读写）。
const auditFilePerm = 0o600

// AuditLog 是仅追加的 JSONL 审计文件。
type AuditLog struct {
	mu sync.Mutex
	f  *os.File
}

// OpenAuditLog 打开（不存在则创建）审计文件，追加模式。
func OpenAuditLog(path string) (*AuditLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, auditFilePerm)
	if err != nil {
		return nil, fmt.Errorf("failed to open audit log %s: %w", path, err)
	}
	return &AuditLog{f: f}, nil
}

// Record 追加一条审计记录（互斥保护，一行一条 JSON）。nil 接收者是空操作
// （单测缺省不写文件）；写失败只打日志——审计尽力而为，不拖垮主路径。
func (a *AuditLog) Record(entry AuditEntry) {
	if a == nil {
		return
	}
	entry.TS = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(entry)
	if err != nil {
		slog.Default().Warn("failed to marshal audit entry", "err", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.f.WriteString(string(raw) + "\n"); err != nil {
		slog.Default().Warn("failed to write audit entry", "err", err)
	}
}

// Close 关闭审计文件（幂等，nil 安全）。
func (a *AuditLog) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return nil
	}
	err := a.f.Close()
	a.f = nil
	return err
}

// Path 返回审计文件路径（测试断言用；未打开返回空串）。
func (a *AuditLog) Path() string {
	if a == nil || a.f == nil {
		return ""
	}
	return a.f.Name()
}
