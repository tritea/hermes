// 代理通道黑盒用例的共用助手（票 01）：线上帧视图、WS 拨号与帧读写、
// 业务播种与查询。帧结构是黑盒视角的本地视图，不依赖服务端结构体。
package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentFrame 是线上帧的黑盒视图。
type agentFrame struct {
	Type            string             `json:"type"`
	Seq             int64              `json:"seq,omitempty"`
	Proto           int                `json:"proto,omitempty"`
	Token           string             `json:"token,omitempty"`
	AgentID         string             `json:"agent_id,omitempty"`
	ClaudeSessionID string             `json:"claude_session_id,omitempty"`
	Messages        []agentIncomingMsg `json:"messages,omitempty"`
	// 票 02 的指令通道字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	SessionRowID  string   `json:"session_row_id,omitempty"`
	State         string   `json:"state,omitempty"`
	Cwd           string   `json:"cwd,omitempty"`
	Text          string   `json:"text,omitempty"`
	Fork          bool     `json:"fork,omitempty"`
	ImportHistory bool     `json:"import_history,omitempty"`
	Folders       []string `json:"folders,omitempty"`
	ClaudeVersion string   `json:"claude_version,omitempty"`
	Error         string   `json:"error,omitempty"`
	Received      string   `json:"received,omitempty"`
	// 票 03 的权限转发字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	ToolName     string          `json:"tool_name,omitempty"`
	ToolInput    json.RawMessage `json:"tool_input,omitempty"`
	Decision     string          `json:"decision,omitempty"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updated_input,omitempty"`
	Interrupt    bool            `json:"interrupt,omitempty"`
	// 票 07 的实时流式字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	StreamID   string `json:"stream_id,omitempty"`
	BlockIndex int    `json:"block_index,omitempty"`
	// 票 05b 的可续开查询字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	RequestID  string           `json:"request_id,omitempty"`
	Folder     string           `json:"folder,omitempty"`
	Resumables []agentResumable `json:"resumables,omitempty"`
	// 票 43 的分页字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	Offset  int   `json:"offset,omitempty"`
	Limit   int   `json:"limit,omitempty"`
	Total   int   `json:"total,omitempty"`
	Subtree *bool `json:"subtree,omitempty"`
	// FolderInfos 是 folders.report 的目录索引（票 43 增补）。
	FolderInfos []agentFolderInfo `json:"folder_infos,omitempty"`
	// 票 12 的子目录列举字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	Dirs []agentDir `json:"dirs,omitempty"`
	// 票 54 的实时图片字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	LineID             string `json:"line_id,omitempty"`
	ImageIndex         int    `json:"image_index,omitempty"`
	AltClaudeSessionID string `json:"alt_claude_session_id,omitempty"`
	Variant            string `json:"variant,omitempty"`
	Window             int    `json:"window,omitempty"`
	Index              int    `json:"index,omitempty"`
	Data               string `json:"data,omitempty"`
	MediaType          string `json:"media_type,omitempty"`
	TotalBytes         int    `json:"total_bytes,omitempty"`
	Last               bool   `json:"last,omitempty"`
	// 票 23 的安全字段（黑盒视角）：指令帧的来源 IP 透传。
	ClientIP    string   `json:"client_ip,omitempty"`
	Risk        string   `json:"risk,omitempty"`
	RiskReasons []string `json:"risk_reasons,omitempty"`
	// 票 69 的插话立即送达字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	HookOnly       bool   `json:"hook_only,omitempty"`
	DeliveredVia   string `json:"delivered_via,omitempty"`
	FallbackReason string `json:"fallback_reason,omitempty"`
	// 票 24 的配对/签名/挑战字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	Auth          *agentCommandAuth `json:"auth,omitempty"`
	Approval      *agentApproval    `json:"approval,omitempty"`
	ProxyFP       string            `json:"proxy_fp,omitempty"`
	RequireSigned string            `json:"require_signed,omitempty"`
	// 票 27 的本机急停字段（黑盒视角，与服务端 Frame 的 JSON 形态对齐）。
	Paused       bool             `json:"paused,omitempty"`
	Nonce        string           `json:"nonce,omitempty"`
	ExpiresAt    int64            `json:"expires_at,omitempty"`
	ProxySig     string           `json:"proxy_sig,omitempty"`
	DeviceName   string           `json:"device_name,omitempty"`
	ClientPubKey string           `json:"client_pubkey,omitempty"`
	ClientProof  string           `json:"client_proof,omitempty"`
	DeviceID     string           `json:"device_id,omitempty"`
	ProxyPubKey  string           `json:"proxy_pubkey,omitempty"`
	ProxyProof   string           `json:"proxy_proof,omitempty"`
	PairOK       bool             `json:"ok,omitempty"`
	Devices      []agentPairedDev `json:"devices,omitempty"`
	// 票 58 的可选模型/推理强度字段（黑盒视角，与服务端 Frame 的 JSON 形态
	// 对齐）：announce 带清单/档位/缺省值，指令帧带本轮取值。
	Models        []agentOfferedModel `json:"models,omitempty"`
	Efforts       []string            `json:"efforts,omitempty"`
	DefaultModel  string              `json:"default_model,omitempty"`
	DefaultEffort string              `json:"default_effort,omitempty"`
	Model         string              `json:"model,omitempty"`
	Effort        string              `json:"effort,omitempty"`
}

// agentOfferedModel 是清单里的一项（票 58）。
type agentOfferedModel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// agentCommandAuth 是指令签名信封的黑盒视图（票 24）。
type agentCommandAuth struct {
	DeviceID string `json:"device_id"`
	TS       int64  `json:"ts"`
	Nonce    string `json:"nonce"`
	Sig      string `json:"sig"`
}

// agentApproval 是批准证明的黑盒视图（票 24）。
type agentApproval struct {
	DeviceID  string `json:"device_id"`
	Nonce     string `json:"nonce"`
	ExpiresAt int64  `json:"expires_at"`
	Sig       string `json:"sig"`
}

// agentPairedDev 是 devices.report 条目的黑盒视图（票 24）。
type agentPairedDev struct {
	DeviceID   string `json:"device_id"`
	Name       string `json:"name"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// agentFolderInfo 是 folders.report 里一条目录索引的黑盒视图（票 43 增补）。
type agentFolderInfo struct {
	Folder string `json:"folder"`
	Count  int    `json:"count"`
}

// agentDir 是 dir.report 里一条直属子目录的黑盒视图（票 12）。
type agentDir struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// agentResumable 是 resumable.report 里一条本地 transcript 的黑盒视图。
type agentResumable struct {
	SessionID   string `json:"session_id"`
	Folder      string `json:"folder,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Summary     string `json:"summary,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// agentIncomingMsg 是 messages.append 里单条消息的黑盒视图。
type agentIncomingMsg struct {
	Role        string `json:"role"`
	ContentType string `json:"content_type"`
	Text        string `json:"text"`
	Seq         int64  `json:"seq,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	// Origin 是消息来源标注（票 33）：空/local_window。
	Origin string `json:"origin,omitempty"`
}

// agentWSURL 拼代理通道的 ws 地址。
func agentWSURL(base string) string {
	return "ws" + strings.TrimPrefix(base, "http") + "/api/v1/agent/ws"
}

// agentWSClient 返回不经系统代理的干净客户端：握手 5 秒预算。
func agentWSClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
}

// dialAgentWS 建一条 WebSocket，失败即致命。
func dialAgentWS(t *testing.T, k *testkit.Kit) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, agentWSURL(k.Base), &websocket.DialOptions{
		HTTPClient: agentWSClient(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// dialAgentWSErr 只关心拨号能否成功：同 IP 上限用例用。
func dialAgentWSErr(t *testing.T, k *testkit.Kit) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, agentWSURL(k.Base), &websocket.DialOptions{
		HTTPClient: agentWSClient(),
	})
	if conn != nil {
		_ = conn.CloseNow()
	}
	return err
}

// writeAgentFrame 发一帧。
func writeAgentFrame(t *testing.T, ws *websocket.Conn, f agentFrame) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, wsjson.Write(ctx, ws, f))
}

// readAgentFrame 读一帧；2 秒读不到按超时算，返回错误由调用方解释。
func readAgentFrame(t *testing.T, ws *websocket.Conn) (agentFrame, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var f agentFrame
	err := wsjson.Read(ctx, ws, &f)
	return f, err
}

// readAgentFrameWithin 读一帧，预算由调用方给：挂起类用例（等待窗口、
// 离线补投）里帧的到达时间取决于异步链路，短预算会把未到的帧一起丢掉。
func readAgentFrameWithin(t *testing.T, ws *websocket.Conn, budget time.Duration) (agentFrame, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	var f agentFrame
	err := wsjson.Read(ctx, ws, &f)
	return f, err
}

// readAgentUntilClose 收集帧直到连接关闭，返回帧列表与关闭码。
func readAgentUntilClose(t *testing.T, ws *websocket.Conn) ([]agentFrame, int) {
	t.Helper()
	frames := []agentFrame{}
	for {
		f, err := readAgentFrame(t, ws)
		if err != nil {
			return frames, int(websocket.CloseStatus(err))
		}
		frames = append(frames, f)
	}
}

// authenticate 完成首帧认证，断言 auth_ok 并返回该帧。
func authenticate(t *testing.T, ws *websocket.Conn, plain string) agentFrame {
	t.Helper()
	writeAgentFrame(t, ws, agentFrame{Type: "auth", Token: plain, Proto: 1})
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	require.Equal(t, "auth_ok", f.Type, "应为 auth_ok，收到 %+v", f)
	return f
}

// readCommandFrame 读到一条业务帧：跳过票 64 在认证回执之后直写的
// session.follow——follow 帧恒在其余出站帧之前（写协程先直写再进循环），
// 只需在第一条业务帧前过滤。签名与 readAgentFrame 同形，调用方照旧
// `f, err :=` 接。
func readCommandFrame(t *testing.T, ws *websocket.Conn) (agentFrame, error) {
	t.Helper()
	for {
		f, err := readAgentFrame(t, ws)
		if err != nil || f.Type != "session.follow" {
			return f, err // 票 64：follow 帧与指令用例无关，只有它被跳过
		}
	}
}

// readCommandFrameWithin 同 readCommandFrame，读预算由调用方给（挂起类用例）。
func readCommandFrameWithin(t *testing.T, ws *websocket.Conn, budget time.Duration) (agentFrame, error) {
	t.Helper()
	for {
		f, err := readAgentFrameWithin(t, ws, budget)
		if err != nil {
			return agentFrame{}, err
		}
		if f.Type == "session.follow" {
			continue // 票 64：follow 帧与指令用例无关
		}
		return f, nil
	}
}

// frameOf 构造注册表 Send 用的服务端帧。
func frameOf(typ string) agentserver.Frame {
	return agentserver.Frame{Type: typ}
}

// createAgentTokenPlain 只取代理 Token 的明文（自带用户）。
func createAgentTokenPlain(t *testing.T, k *testkit.Kit) string {
	t.Helper()
	_, plain, _, _, _ := newAgentUser(t, k, "purpose-agent-tokens@example.com")
	return plain
}

// seedAgentSession 直接在库里播种一条会话行（票 01 里会话行由测试引导）。
func seedAgentSession(t *testing.T, k *testkit.Kit, userID, rowID, sessionKey string) {
	t.Helper()
	now := time.Now().UTC()
	sess := &model.ClaudeSession{
		ID:          rowID,
		UserID:      userID,
		APITokenID:  uuid.NewString(),
		SessionKey:  sessionKey,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	require.NoError(t, k.DB.Create(sess).Error)
}

// userIDByEmail 按 email 查用户 ID。
func userIDByEmail(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	var u model.User
	require.NoError(t, k.DB.Where("email = ?", email).First(&u).Error)
	return u.ID
}

// agentTokenRowID 按 public_id 查 token 行 ID。
func agentTokenRowID(t *testing.T, k *testkit.Kit, publicID string) string {
	t.Helper()
	var tok model.APIToken
	require.NoError(t, k.DB.Where("public_id = ?", publicID).First(&tok).Error)
	return tok.ID
}

// newAgentUser 建用户并创建 purpose=agent 的 Token：
// 返回登录态、明文、public_id、token 行 ID 与属主 ID。
func newAgentUser(t *testing.T, k *testkit.Kit, email string) (access, plain, publicID, tokenID, userID string) {
	t.Helper()
	access = k.NewUser(email, "pw-12345678")
	status, env := k.PostJSON("/api/v1/tokens", map[string]any{
		"name": "远程代理", "purpose": "agent",
	})
	require.Equal(t, http.StatusCreated, status)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain = created.Token
	publicID = plain[len("hermes_"):][:12]
	tokenID = agentTokenRowID(t, k, publicID)
	userID = userIDByEmail(t, k, email)
	return access, plain, publicID, tokenID, userID
}
