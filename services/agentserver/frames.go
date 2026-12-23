// Package agentserver 是远程代理通道的业务（票 01、ADR-0013）：WS 连接的
// 生命周期、连接注册表与消息落地。传输细节（升级握手、JSON 帧编解码、
// 关闭码）由 transports/http 的适配器实现 AgentConn 接口；本包不接触
// net/http 与 websocket 库。
//
// 帧契约（ADR-0013、spec 第 5 节）：首帧认证 {type:"auth", token, proto:1}
// 在认证窗口内到达，认证前的帧一律丢弃；校验失败/超时/非 agent 用途 →
// {type:"auth_error"} 后以 1008 断开；成功回 {type:"auth_ok", agent_id}
// （agent_id 是 token 的 public_id）。业务帧带 seq：服务器按连接水位
// （watermark）幂等去重——只处理 seq == 水位+1 的帧，重复/乱序/跳号一律
// 丢弃（代理按 seq 定位重发）。未知帧类型回错误帧但不断开。
package agentserver

import (
	"context"
	"encoding/json"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// 帧类型的封闭词汇（spec 第 5 节，只增不改）。session.start/resume/stop 与
// message.send 是服务器→代理的业务指令（票 02 接入处理逻辑）；session.state
// 与 whitelist.announce 是代理→服务器的状态上报（票 02）。
const (
	FrameAuth           = "auth"
	FrameAuthOK         = "auth_ok"
	FrameAuthError      = "auth_error"
	FrameMessagesAppend = "messages.append"
	// FrameMessagesDelta 实时流式增量（票 07，只增不改）：代理把 claude 的
	// text_delta 折算上传；服务器不落库，只发总线透传给 web。
	FrameMessagesDelta = "messages.delta"
	FramePing          = "ping"
	FramePong          = "pong"
	FrameError         = "error"
	FrameSessionStart  = "session.start"
	FrameSessionResume = "session.resume"
	FrameSessionStop   = "session.stop"
	// FrameSessionFollow 让代理跟随一条它名下的对话（票 64，spec 决策 71）：
	// 服务器→代理，认证通过后按行下发；代理只校验与登记，不起进程。
	FrameSessionFollow = "session.follow"
	// FrameSessionInterrupt 打断当前生成（票 21，spec 决策 33，只增不改）：
	// 代理只 Interrupt 不关 stdin——进程保留，会话回到可继续状态；与
	// session.stop 的“打断+关 stdin=杀进程”区分（research 第 7 节）。
	FrameSessionInterrupt  = "session.interrupt"
	FrameMessageSend       = "message.send"
	FrameSessionState      = "session.state"
	FrameWhitelistAnnounce = "whitelist.announce"
	// 权限转发（票 03，spec 3 决策 7）：permission.request 是代理→服务器的
	// can_use_tool 转发（创建请求行走现有审批流），permission.decision 是
	// 服务器→代理的决策回执（代理据此写 control_response）。
	FramePermissionRequest  = "permission.request"
	FramePermissionDecision = "permission.decision"
	// 可续开列表（票 05b，spec 3 决策 8/ADR-0014）：服务器发起查询，
	// 代理扫描白名单目录下的本地 transcripts 后回报只读元数据。
	// 请求-应答按 request_id 关联（同一连接上可并发多条查询）。
	FrameResumableQuery  = "resumable.query"
	FrameResumableReport = "resumable.report"
	// 子目录列举（票 12，spec 增补 III 决策 17）：服务器发起查询，代理只
	// 列举本地白名单根的直属子目录（一层）后回报。与 resumable 同一
	// request_id 关联与超时模式。
	FrameDirList   = "dir.list"
	FrameDirReport = "dir.report"
	// 目录索引（票 43 增补）：服务器发起查询，代理只读列举本地白名单各根
	// 子树里有本地 transcript 的目录及其直接会话数（不读文件内容），供
	// 侧边栏树按目录分组懒加载。与 resumable/dir 同一 request_id 模式。
	FrameFoldersQuery  = "folders.query"
	FrameFoldersReport = "folders.report"
)

// 权限决策的封闭词汇（票 03，只增不改）：allow 放行并回填 updatedInput；
// deny 拒绝（附言 Message），带 Interrupt 表示拒绝并停止（代理补发
// interrupt 控制帧打断当前轮）。
const (
	PermissionDecisionAllow = "allow"
	PermissionDecisionDeny  = "deny"
)

// 代理侧会话状态的封闭词汇（spec 3.9，只增不改）：代理托管会话的生命周期。
// 服务器按 state.go 的映射落会话行；封闭词汇之外的上报不改行。
const (
	SessionStateSpawning = "spawning"
	SessionStateRunning  = "running"
	SessionStateIdle     = "idle"
	SessionStateExited   = "exited"
	SessionStateError    = "error"
)

// session.state exited 的退场原因封闭词汇（票 75，只增不改）：idle = 一轮
// 结束后空闲到点的自动退场。缺省（帧不带 reason）= 用户结束/崩溃等既有语
// 义。老服务器忽略未知字段；老代理不带 reason，行为不变。
const SessionExitReasonIdle = "idle"

// 消息来源标注的封闭词汇（票 33，只增不改）：local_window 是接管后被本机
// 旧窗口写入、由代理的 transcript 监视补传到网页的消息。服务器校验封闭词
// 汇，落 agent_messages.origin 列；网页据此渲染“本机窗口”徽标。
const MessageOriginLocalWindow = "local_window"

// agentSessionStates 是上述词汇的判定表。
var agentSessionStates = map[string]bool{
	SessionStateSpawning: true,
	SessionStateRunning:  true,
	SessionStateIdle:     true,
	SessionStateExited:   true,
	SessionStateError:    true,
}

// IsAgentSessionState 报告状态是否在代理侧封闭词汇内。
func IsAgentSessionState(state string) bool { return agentSessionStates[state] }

// 代理协议版本：auth 帧必须带 proto:1。后续协议演进再开 proto 2。
const ProtoVersion = 1

// ClosePolicyViolation 是 WS 关闭码 1008（策略违规）：首帧认证失败、
// 超时或用途不对都用它断开（ADR-0013）。本包不 import websocket 库，
// 关闭码按 int 定义在这里，传输层适配器按 int 传递。
const ClosePolicyViolation = 1008

// 默认参数（ADR-0013）：首帧认证窗口 30 秒、同 IP 未认证连接上限 5。
// 配置可覆盖（pkg/config 的 agent 节），测试用更小的值。
const (
	DefaultAuthTimeout    = 30 * time.Second
	DefaultMaxUnauthPerIP = 5
)

// DefaultResumableTimeout 是 HTTP 等待代理回报可续开列表的上限（票 05b）：
// 扫描是本地磁盘操作，10 秒足够；超时回 504 并清理等待表项。
const DefaultResumableTimeout = 10 * time.Second

// Frame 是代理通道上的 JSON 帧。同一结构承载双向的帧：字段按 omitempty
// 只在相关帧里出现，线上形态见 api.md 的“代理通道”一节。
type Frame struct {
	Type            string            `json:"type"`
	Seq             int64             `json:"seq,omitempty"`
	Proto           int               `json:"proto,omitempty"`
	Token           string            `json:"token,omitempty"`
	AgentID         string            `json:"agent_id,omitempty"`
	ClaudeSessionID string            `json:"claude_session_id,omitempty"`
	Messages        []IncomingMessage `json:"messages,omitempty"`
	// 以下为票 02 的指令通道字段。SessionRowID 是会话行 ID：代理的上传帧
	// 一律挂行（messages.append 的 claude_session_id 就是行 ID，票 01 契约），
	// 服务器→代理的指令同时带行 ID 与 claude 会话键，代理按键定位本地进程、
	// 按行回挂上传。
	SessionRowID string `json:"session_row_id,omitempty"`
	State        string `json:"state,omitempty"` // session.state 的状态（封闭词汇）
	// Reason 是 session.state exited 的退场原因（票 75，可选，封闭词汇见
	// SessionExitReason*）：只随 exited 帧出现，idle = 空闲自动退场——服务
	// 器把行收敛为 idle（不写 ended_at、不发“已结束”事件）。缺省不带 =
	// 既有语义（用户结束/崩溃），行收敛 ended。
	Reason string `json:"reason,omitempty"`
	Cwd    string `json:"cwd,omitempty"`  // session.start 的工作目录（白名单校验后）
	Text   string `json:"text,omitempty"` // session.start 首条消息 / message.send 文本
	Fork   bool   `json:"fork,omitempty"` // session.resume 的分叉标记（ADR-0014）
	// ImportHistory 是 resume 帧的历史回填标记（票 20，spec 决策 32）：目标
	// 行当前没有任何 agent 消息时置 true，代理据此读取本机 transcript 把
	// user/assistant 历史回填上传；行上已有消息不带（幂等：重复 resume 不
	// 重复回填）。
	ImportHistory bool `json:"import_history,omitempty"`
	// Unspawned 是 session.follow 的“从未起过进程”标记（票 65）：这条行是
	// 只读跟随行，没有任何远程助手为它起过进程。代理据此不套用退出宽限
	// 与观察期——它们是给自己的进程认领尾行用的，这里没有进程可认领。
	Unspawned bool     `json:"unspawned,omitempty"`
	Folders   []string `json:"folders,omitempty"` // whitelist.announce 的白名单目录
	// 以下为票 58 的可选模型与推理强度字段（只增不改，线上形态见 api.md
	// 第 7.1/7.2/8 节）。取值是 CLI 参数原样值：model 是 --model 的参数
	// （档位别名或自定义全名；保留值 default = 不带参数），effort 是
	// --effort 的参数（low|medium|high|max；空 = 不带）。Models/Efforts/
	// DefaultModel/DefaultEffort 只出现在 whitelist.announce（清单与缺省值，
	// 顺序即展示顺序）；Model/Effort 出现在 session.start / session.resume /
	// message.send / session.set_model / session.model_result（本轮取值）。
	Models        []OfferedModel `json:"models,omitempty"`
	Efforts       []string       `json:"efforts,omitempty"`
	DefaultModel  string         `json:"default_model,omitempty"`
	DefaultEffort string         `json:"default_effort,omitempty"`
	Model         string         `json:"model,omitempty"`
	Effort        string         `json:"effort,omitempty"`
	// ClaudeVersion 是 whitelist.announce 附带的 claude 版本（排障可见）。
	ClaudeVersion string `json:"claude_version,omitempty"`
	// Paused 是 whitelist.announce 附带的急停状态（票 27）：true 表示本机
	// 急停哨兵激活，远程助手会拒绝一切远程指令。网页据此显示“已暂停”
	// 并禁用发送（查看历史、拒绝、停止不受限）。
	Paused bool `json:"paused,omitempty"`
	// 以下为票 03 的权限转发字段。ToolUseID 是 can_use_tool 的
	// tool_use_id（关联键，决策帧原样带回）；ToolInput 是工具输入的原样
	// 字节（allow 的 updatedInput 从请求行回填，不经代理）；Decision 取
	// 权限决策封闭词汇；Message 是 deny 附言；UpdatedInput 是 allow 的
	// 回填；Interrupt 是拒绝并停止的标记。协议没有下发权限模式（如
	// bypassPermissions）的任何字段——spawn 参数只在代理侧组装（spec 3 决策 7）。
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	ToolName     string          `json:"tool_name,omitempty"`
	ToolInput    json.RawMessage `json:"tool_input,omitempty"`
	Decision     string          `json:"decision,omitempty"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updated_input,omitempty"`
	Interrupt    bool            `json:"interrupt,omitempty"`
	// RememberTool 是“本对话内不再询问”的决策标记（票 28，可选）：只在
	// decision=allow 时有效；代理验签通过后把工具名记进本次会话的内存集合，
	// 之后同工具的黄色/绿色调用由代理直接放行（红色仍转发审批）。
	RememberTool bool `json:"remember_tool,omitempty"`
	// 以下为票 07 的实时流式字段。StreamID 是增量流的归属键（claude
	// message_start 事件 message.id，同一条流里的块与片段用它对齐）；
	// BlockIndex 是 content block 的序号；Text 复用为 messages.delta 的
	// 增量片段（与 message.send 的文本同字段，按帧类型区分语义）。
	StreamID   string `json:"stream_id,omitempty"`
	BlockIndex int    `json:"block_index,omitempty"`
	// 以下为票 05b 的可续开查询字段。RequestID 是查询与报告的关联键（服务器
	// 生成的 UUID；迟到/未知的报告按它丢弃）；Folder 是查询目录（代理在此
	// 目录的本地白名单内扫描）；Resumables 是报告里只读的 transcript 元数据。
	RequestID  string             `json:"request_id,omitempty"`
	Folder     string             `json:"folder,omitempty"`
	Resumables []ResumableSession `json:"resumables,omitempty"`
	// 以下为票 43 的分页字段（只增不改）。resumable.query / dir.list 携带
	// 可选 offset/limit（limit<=0 = 要全部，上限内）；对应 report 回显
	// offset/limit 并带 total（扫描到的总数，受代理侧上限约束）。旧代理不
	// 认分页时照旧回报整份，服务器按 total=实际条数 透传。
	Offset int `json:"offset,omitempty"`
	Limit  int `json:"limit,omitempty"`
	Total  int `json:"total,omitempty"`
	// Subtree 是 resumable.query 的可选子树开关（票 43 增补）：缺省/true =
	// 今天的子树扫描；false = 只看恰好等于 folder 的目录（不走进子树）。
	// resumable.report 原样回显。
	Subtree *bool `json:"subtree,omitempty"`
	// FolderInfos 是 folders.report 的目录索引（票 43 增补）：每个有本地
	// transcript 的目录及其直属 *.jsonl 数；按 folder 排序。
	FolderInfos []FolderInfo `json:"folder_infos,omitempty"`
	// 以下为票 12 的子目录列举字段。Dirs 是 dir.report 里的直属子目录
	// （name 是目录名，path 是完整路径——前端直接用作会话 cwd）。
	Dirs []DirEntry `json:"dirs,omitempty"`
	// Error 是错误帧的错误键（unknown_frame / invalid_frame / bad_frame /
	// unknown_session / internal / mode_off / agent_paused / rate_limited，
	// 票 23；票 27 起配对/签名门禁的拒绝也走这里）；Received 回显收到的
	// 帧型；SessionRowID（见上）带回被拒指令的会话行 ID，服务器据此把
	// 拒绝变成可见结果。
	Error    string `json:"error,omitempty"`
	Received string `json:"received,omitempty"`
	// 以下为票 23 的安全字段（只增不改）。Risk/RiskReasons 是代理在本机
	// 判定的风险分级与原因（红色判定在本机，不依赖服务器标记，票 23；
	// 服务器/UI 只展示）；ClientIP 是服务器在指令帧上透传的来源 IP（代理
	// 的本机审计按它记录"谁发起"）。
	Risk        string   `json:"risk,omitempty"`
	RiskReasons []string `json:"risk_reasons,omitempty"`
	ClientIP    string   `json:"client_ip,omitempty"`
	// 票 24 字段：见文件尾“Frame 的票 24 字段”注释块。
	Auth *CommandAuth `json:"auth,omitempty"`
	// 以下为票 54 的实时图片字段（只增不改，线上形态见 api.md 第 7.1 节）。
	// image.fetch：LineID 是占位里的记录行 uuid，ImageIndex 是行内图片块
	// 序号（0 起），AltClaudeSessionID 是会话行的 claude 会话键（sid 的
	// 记录文件不在时兜底再试一次），SHA256 是占位里解码后字节的 sha256
	// （代理侧取到后核对，不符回 image_not_found——契约注释与本字段为
	// 两侧单一事实源），Variant 是变体词汇，Window 是在途块数
	// 上限（缺省 ImageFetchWindow）。image.chunk / image.ack：Index 是块
	// 序号（0 起、request_id 内连续）。image.chunk 首块带 MediaType 与
	// TotalBytes（该变体输出的总字节数），末块带 Last；Error 是终止错误键
	// （image.chunk 的封闭词汇，data 为空）。
	LineID             string             `json:"line_id,omitempty"`
	ImageIndex         int                `json:"image_index,omitempty"`
	AltClaudeSessionID string             `json:"alt_claude_session_id,omitempty"`
	SHA256             string             `json:"sha256,omitempty"`
	Variant            string             `json:"variant,omitempty"`
	Window             int                `json:"window,omitempty"`
	Index              int                `json:"index,omitempty"`
	Data               string             `json:"data,omitempty"`
	MediaType          string             `json:"media_type,omitempty"`
	TotalBytes         int                `json:"total_bytes,omitempty"`
	Last               bool               `json:"last,omitempty"`
	Approval           *ApprovalProof     `json:"approval,omitempty"`
	ProxyFP            string             `json:"proxy_fp,omitempty"`
	RequireSigned      string             `json:"require_signed,omitempty"`
	Nonce              string             `json:"nonce,omitempty"`
	ExpiresAt          int64              `json:"expires_at,omitempty"`
	ProxySig           string             `json:"proxy_sig,omitempty"`
	DeviceName         string             `json:"device_name,omitempty"`
	ClientPubKey       string             `json:"client_pubkey,omitempty"`
	ClientProof        string             `json:"client_proof,omitempty"`
	DeviceID           string             `json:"device_id,omitempty"`
	ProxyPubKey        string             `json:"proxy_pubkey,omitempty"`
	ProxyProof         string             `json:"proxy_proof,omitempty"`
	PairOK             bool               `json:"ok,omitempty"`
	Devices            []PairedDeviceView `json:"devices,omitempty"`
	// 以下为票 69 的插话立即送达字段（只增不改，线上形态见 api.md 7.1/7.2）。
	// HookOnly 只在 instruction.interject（服务器→代理）出现：真 = 本机行值守
	// 挂起中，代理只走 hook 通道、不试收件箱；缺省假（老服务器下发不带它，
	// 新代理照常可试收件箱）。DeliveredVia / FallbackReason 只在
	// instruction.result（代理→服务器）出现：DeliveredVia=inbox 表示代理已把
	// 正文写进电脑上该会话的收件箱（票 69 立即送达），空表示没走收件箱、
	// 服务器照票 67 排队；FallbackReason 是退回原因的封闭词汇
	// （InterjectFallbackReasons），只给服务器日志与审计 Meta，语义由前端按
	// 指令状态解释。收件箱地址与令牌永远不进任何帧。
	HookOnly       bool   `json:"hook_only,omitempty"`
	DeliveredVia   string `json:"delivered_via,omitempty"`
	FallbackReason string `json:"fallback_reason,omitempty"`
}

// ResumableSession 是一条本地 transcript 的只读元数据（票 05b、ADR-0014）：
// 代理扫描白名单目录下的 *.jsonl，只回报会话键、目录、展示名、首条消息
// 摘要与创建时间——正文永远不出本机。interactive 不在这里：它由服务器按
// “是否存在代理托管的同键会话行”计算（不采信代理上报）。
type ResumableSession struct {
	SessionID   string `json:"session_id"`
	Folder      string `json:"folder,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Summary     string `json:"summary,omitempty"`
	// CreatedAt 是 RFC3339 文本；取不到时允许空串（前端 optional）。
	CreatedAt string `json:"created_at,omitempty"`
}

// FolderInfo 是 folders.report 里的一条目录索引（票 43 增补）：Folder 是
// 目录完整路径，Count 是该目录直属的本地 transcript（*.jsonl）数——只数
// 文件名，不读内容。没有 transcript 的目录不上报。
type FolderInfo struct {
	Folder string `json:"folder"`
	Count  int    `json:"count"`
}

// DirEntry 是 dir.report 里的一条直属子目录（票 12）：Name 是目录名（展示
// 用），Path 是完整路径——web 新建表单选它当会话 cwd，代理侧按同一子树
// 语义放行。
type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// IncomingMessage 是 messages.append 批量里的一条消息。Seq 是代理侧的
// 批内序号（诊断与重发定位用）；服务端 seq 由服务端分配。CreatedAt 是
// 代理归一化时刻（RFC3339，票 02）：可解析则采用，不可解析或缺失由服务端
// 按业务时钟盖——两台机器的时钟差异远小于消息丢失的代价。
type IncomingMessage struct {
	Role        string `json:"role"`
	ContentType string `json:"content_type"`
	Text        string `json:"text"`
	Seq         int64  `json:"seq,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	// Origin 是消息来源标注（票 33，封闭词汇只增不改）：空=实时会话流；
	// local_window=接管后被本机旧窗口写入、由代理监视补传的消息（网页据此
	// 渲染“本机窗口”徽标）。服务端校验后落 origin 列。
	Origin string `json:"origin,omitempty"`
	// UUID 是消息的幂等键（票 64，spec 决策 72）：取自会话记录行或 stdout 事
	// 件的 uuid，写成 <uuid>#N（N 是这一行折算出的消息序号）；系统提示行用
	// 固定值。缺省即旧语义。服务端按（对话、uuid）去重，不落 HTTP 视图。
	UUID string `json:"uuid,omitempty"`
}

// AgentConn 是传输层给 agentserver 用的连接能力（接口定义在使用方）。
// 传输层实现升级后的 WebSocket 连接；Close 按 WS 关闭码收尾。
type AgentConn interface {
	ReadFrame(ctx context.Context) (Frame, error)
	WriteFrame(ctx context.Context, frame Frame) error
	Close(code int, reason string) error
	CloseNow()
}

// AgentTokenVerifier 是代理 Token 鉴权能力，由 services/token 实现。
type AgentTokenVerifier interface {
	VerifyAgentToken(ctx context.Context, plain string) (model.APIToken, error)
}

// MessageStore 是代理消息的仓储能力，由 repository/agentmessage 实现。
type MessageStore interface {
	AppendMessages(ctx context.Context, userID, claudeSessionID string, msgs []model.AgentMessage) ([]model.AgentMessage, error)
	// HasMessages 报告属主会话是否已有任何 agent 消息（票 20）：resume 下发
	// 路径用它判定 import_history——只在目标行还是“零消息”时触发历史回填，
	// agent 重启重复 resume 同一行不再重复回填。
	HasMessages(ctx context.Context, userID, claudeSessionID string) (bool, error)
	// MessagePresence 批量报告哪些会话行已有消息（票 64）：认证通过后下发
	// session.follow 时按它判定 import_history（行上没有 agent_messages 才
	// 置 true），取代逐行 HasMessages 的聚合查询。
	MessagePresence(ctx context.Context, userID string, sessionIDs []string) (map[string]bool, error)
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// —— 票 24（B 层双向本地非对称认证）的帧与字段（封闭词汇只增不改） ——

// 服务器仅透传的配对与设备帧：pair.request / pair.result 由 HTTP 端点发起
// （PairProxy 按 request_id 等回执）；devices.report 是代理对本机已配对设
// 备清单的只读上报（连接时与配对成功后各推一次），服务器只登记展示。
const (
	FramePairRequest   = "pair.request"
	FramePairResult    = "pair.result"
	FrameDevicesReport = "devices.report"
)

// CommandAuth 是指令帧的方向 1 签名信封（票 24）：客户端在本地用已配对
// 设备私钥对 "hermes-cmd-v1\n…" 签名。服务器只验形状（必填字段），绝不验
// 签（验签在本机——服务器零密钥零参与，security-design 设计原则 2）。
type CommandAuth struct {
	DeviceID string `json:"device_id"`
	TS       int64  `json:"ts"` // unix 秒
	Nonce    string `json:"nonce"`
	Sig      string `json:"sig"`
}

// ApprovalProof 是 allow 决策的批准证明（票 24 工具门）：对
// "hermes-approve-v1\n…" 的设备私钥签名。与 model.ApprovalProof 同一结构
// （类型别名单一事实源），服务器照原样透传到 permission.decision 帧。
type ApprovalProof = model.ApprovalProof

// PairedDeviceView 是 devices.report 里的一台已配对设备（票 24，只读视
// 图）：不含公钥原文（展示不需要，公钥不出本机文件）。
type PairedDeviceView struct {
	DeviceID   string `json:"device_id"`
	Name       string `json:"name"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// Frame 的票 24 字段（各帧按需出现，omitempty 保持线上形态最小）：
//
//	Auth          指令帧（session.start/resume、message.send）的签名信封
//	Approval      permission.decision（allow）的批准证明
//	ProxyFP / RequireSigned  whitelist.announce 附带的本机指纹与门禁档位
//	Nonce / ExpiresAt / ProxySig  permission.request 的方向 2 挑战
//	DeviceName / ClientPubKey / ClientProof   pair.request 载荷
//	DeviceID / ProxyPubKey / ProxyProof / PairOK  pair.result 载荷
//	Devices       devices.report 的已配对设备清单（只读展示）
var _ = model.ApprovalProof{} // 保持 model 引用（ApprovalProof 别名）
