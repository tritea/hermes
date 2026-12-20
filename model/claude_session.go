package model

import (
	"strings"
	"time"
)

// ClaudeSession 是一台机器上运行的一个 Claude Code 会话
// （system-design 1.2 claude_sessions）。唯一键是 (api_token_id, session_key,
// agent_id)：同一会话标识复用同一行——/exit 后再开 session_id 不变
// （spike FINDINGS），所以 SessionEnd 只记时间点，不进终态。
type ClaudeSession struct {
	ID          string `gorm:"column:id;primaryKey;size:36"`
	UserID      string `gorm:"column:user_id;size:36;index;not null"`
	APITokenID  string `gorm:"column:api_token_id;size:36;uniqueIndex:ux_claude_sessions;not null"`
	SessionKey  string `gorm:"column:session_key;size:128;uniqueIndex:ux_claude_sessions;not null"` // #nosec G117 -- Claude Code 的会话标识是公开 ID，不是机密
	AgentID     string `gorm:"column:agent_id;size:128;uniqueIndex:ux_claude_sessions;not null;default:''"`
	CWD         string `gorm:"column:cwd;size:512;not null;default:''"`
	ProjectName string `gorm:"column:project_name;size:255;not null;default:''"`
	// Title 是用户自定义的会话标题（UserPromptSubmit 载荷的 session_title，
	// 票 P2-02）：只在用户改过标题时出现，没有就用项目名兜底。
	Title string `gorm:"column:title;size:255;not null;default:''"`
	Model string `gorm:"column:model;size:128;not null;default:''"`
	// Effort 是远程对话的推理强度（票 58，迁移 16）：--effort 的原样值
	// low|medium|high|max；空 = 不带参数。Model 是 --model 的原样值
	// （档位别名或自定义全名；default/空 = 不带参数）。
	Effort            string     `gorm:"column:effort;size:16;not null;default:''"`
	PermissionMode    string     `gorm:"column:permission_mode;size:64;not null;default:''"`
	State             string     `gorm:"column:state;size:16;not null;default:running"`
	LastLocalPromptAt *time.Time `gorm:"column:last_local_prompt_at"`
	LastEventAt       *time.Time `gorm:"column:last_event_at"`
	FollowupUntil     *time.Time `gorm:"column:followup_until"`
	FirstSeenAt       time.Time  `gorm:"column:first_seen_at;not null"`
	EndedAt           *time.Time `gorm:"column:ended_at"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
	// FollowsSessionID 是只读跟随行（票 65，迁移 18）指向的原本机会话行
	// ID；电脑条目的跟随行没有本机行，这里为空。不进任何帧。
	FollowsSessionID string `gorm:"column:follows_session_id;size:36;index:ix_claude_sessions_follows"`
	// ViewOnly 标记只读跟随行（票 65，迁移 18）：所有“这是跟随行”的判定
	// 一律看它（不进列表、建行即 ended、第一次起进程时去掉标记）。
	ViewOnly bool `gorm:"column:view_only;not null;default:false"`
}

// TableName 指定表名：claude_sessions（system-design 1.2）。
func (ClaudeSession) TableName() string { return "claude_sessions" }

// 会话状态的封闭词汇（system-design 2.3）。本票写得到的是 running 与 idle：
// waiting 随票 07 的挂起流程出现，ended 只由到期清理写（SessionEnd 在本票
// 只记 ended_at，会话不进入终态）。
const (
	// ClaudeSessionStateRunning 最近收到权限、提问或提交提示词事件，且没有结束。
	ClaudeSessionStateRunning = "running"
	// ClaudeSessionStateWaiting 有 pending 的请求（票 07）。
	ClaudeSessionStateWaiting = "waiting"
	// ClaudeSessionStateIdle 一轮工作结束，且不在追问窗口内。
	ClaudeSessionStateIdle = "idle"
	// ClaudeSessionStateEnded 收到会话结束事件或超过 30 天不活跃（到期清理写；
	// 新事件到达时回到 running，不是终态）。
	ClaudeSessionStateEnded = "ended"
)

// ProjectNameFromCWD 取 cwd 的最后一段作为项目名（system-design 1.2）。
// Windows 与 POSIX 的分隔符都按分隔符处理；空 cwd 与盘符根（e:\、/）
// 没有项目段，返回空串。
func ProjectNameFromCWD(cwd string) string {
	trimmed := strings.TrimRight(cwd, `/\`)
	if trimmed == "" || strings.HasSuffix(trimmed, ":") {
		return ""
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

// claudeSessionStates 是会话状态的封闭词汇（system-design 2.3）。
var claudeSessionStates = map[string]bool{
	ClaudeSessionStateRunning: true,
	ClaudeSessionStateWaiting: true,
	ClaudeSessionStateIdle:    true,
	ClaudeSessionStateEnded:   true,
}

// IsValidClaudeSessionState 报告给定的状态是否在封闭词汇内。
// 会话列表的 state 过滤用它（api.md 第 8 节）。
func IsValidClaudeSessionState(state string) bool {
	return claudeSessionStates[state]
}

// EndChange 描述一次事件对会话结束时间点的三类改动：不动（SessionEnd
// 之外的字段级更新不碰它）、记结束时间点（SessionEnd）、复用会话
// （SessionEnd 之后的新事件把行继续用起来）。
type EndChange int

const (
	// EndUnchanged 不改 ended_at。
	EndUnchanged EndChange = iota
	// EndEnded 记录会话结束时间点（EndAt 生效）。
	EndEnded
	// EndResumed 清掉 ended_at：同一会话标识在结束之后又发来了事件。
	EndResumed
)

// FollowupChange 描述一次事件对追问窗口的三类改动：不动、开窗（FollowupAt
// 生效）、关窗（置空）。与 EndChange 同一处理。
type FollowupChange int

const (
	// FollowupUnchanged 不改 followup_until。
	FollowupUnchanged FollowupChange = iota
	// FollowupOpen 开追问窗口：followup_until 记 FollowupAt。
	FollowupOpen
	// FollowupClear 关追问窗口：followup_until 置空。
	FollowupClear
)

// ClaudeSessionPatch 是一次事件要落到会话行上的字段改动。
// 指针为 nil 表示不改该列；State 为空串表示不改状态。
// 改哪些列由 services/ingest 按事件类型决定，仓储只负责翻译成 UPDATE。
type ClaudeSessionPatch struct {
	CWD               *string
	ProjectName       *string
	Title             *string // 用户自定义的会话标题（票 P2-02）
	PermissionMode    *string
	State             string
	LastLocalPromptAt *time.Time
	LastEventAt       *time.Time
	End               EndChange
	EndAt             time.Time // End == EndEnded 时生效
	Followup          FollowupChange
	FollowupAt        time.Time // Followup == FollowupOpen 时生效
}

// ClaudeSessionPresent 报告“在电脑前”（system-design 第 4 节）：最近一次
// 本地提交提示词距今不超过 presence 就算在。没有记录算不在；活动时间
// 在未来（时钟偏差）也算在。
func ClaudeSessionPresent(lastPromptAt *time.Time, now time.Time, presence time.Duration) bool {
	if lastPromptAt == nil {
		return false
	}
	return now.Sub(*lastPromptAt) <= presence
}
