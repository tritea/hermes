// 指令通道的业务处理（票 02）：session.start/resume/stop 与行级
// message.send 的服务器侧校验与转发。全部走“先校验会话行，再经注册表
// 下发”：
//   - 属主条件：会话行必须属于调用用户（ADR-0006，不泄露存在性 → 404）
//   - source=agent：行绑定的 Token 用途必须是 agent（spec 3 决策 4）
//   - 代理在线：行绑定的代理 Token 必须有在线连接，否则 409 agent_offline
//   - 白名单：session.start/resume 的目录必须在代理上报的白名单里
//
// web 新建/续开/停止的 REST 入口属票 05；本票只把业务处理就位，并把
// message.send 挂到 REST（票 04 的发送端点后端归本票）。
package agentserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// MaxMessageChars 是远程会话单条消息的长度上限：与指令正文同一上限
// （api.md 第 8 节 9000 字符）——同一把尺子，不为对话消息另立规则。
const MaxMessageChars = 9000

// AgentSessionReader 是指令通道的会话行读取能力，由 repository/session
// 实现（接口定义在使用方）。属主条件内建在仓储方法里（ADR-0006）。
type AgentSessionReader interface {
	// GetOwnedSession 取属主的一行会话；不存在或不属该用户返回
	// model.ErrNotFound → 服务层包成 404（不泄露存在性）。
	GetOwnedSession(ctx context.Context, userID, rowID string) (*model.ClaudeSession, error)
	// TokenPurposeByID 取属主一条 Token 行的用途（source=agent 判定用）。
	TokenPurposeByID(ctx context.Context, userID, tokenID string) (string, error)
}

// loadAgentSession 加载并校验属主与 source=agent：返回会话行与是否代理
// 会话。ok=false 表示行存在但绑定的不是代理 Token（调用方按 agent_offline
// 处理）。404 与 409 的语义在调用方按指令类型细化。
func (s *Service) loadAgentSession(ctx context.Context, userID, rowID string) (*model.ClaudeSession, bool, error) {
	if s.sessions == nil {
		return nil, false, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	row, err := s.sessions.GetOwnedSession(ctx, userID, rowID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, false, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, false, fmt.Errorf("failed to load agent session: %w", err)
	}
	purpose, err := s.sessions.TokenPurposeByID(ctx, userID, row.APITokenID)
	if err != nil {
		return nil, false, fmt.Errorf("failed to load agent token purpose: %w", err)
	}
	if purpose != model.APITokenPurposeAgent {
		return row, false, nil
	}
	return row, true, nil
}

// offlineErr 是统一的 409 agent_offline：代理离线、非代理会话与白名单未
// 上报都归入这一分支（api 契约的单一冲突语义，前端按同一个码提示）。
func offlineErr() error {
	return services.NewError(409, model.CodeAgentOffline, "远程助手当前不在线，请稍后再试")
}

// whitelistOf 取行绑定代理当前连接的白名单；未上报按离线未就绪处理。
// 票 36：离线的登记降级为快照（LastAnnounced），门禁仍只认当前连接的
// 上报（Announced）——“离线即失效”语义不变；所有调用点在进入前都已
// 先过 registry.Online 的 409 agent_offline 检查。
func (s *Service) whitelistOf(tokenID string) (AnnouncedWhitelist, error) {
	got, ok := s.Announced(tokenID)
	if !ok {
		return AnnouncedWhitelist{}, offlineErr()
	}
	return got, nil
}

// StartSession 校验并转发 session.start：属主、source=agent、代理在线、
// 目录在白名单里，全部通过才下发。firstMessage 是 web 新建会话的首条消息
// （代理写入 stdin，经 --replay-user-messages 回流落库，票 05 装配入口）。
func (s *Service) StartSession(ctx context.Context, userID, rowID, firstMessage string, choice ModelChoice, auth ...*CommandAuth) error {
	row, ok, err := s.loadAgentSession(ctx, userID, rowID)
	if err != nil {
		return err
	}
	if !ok || !s.registry.Online(row.APITokenID) {
		return offlineErr()
	}
	got, err := s.whitelistOf(row.APITokenID)
	if err != nil {
		return err
	}
	if !UnderWhitelist(row.CWD, got.Folders) {
		return services.NewError(409, model.CodeAgentOffline, "这个文件夹不在远程助手允许的范围里")
	}
	if !s.registry.Send(row.APITokenID, Frame{
		Type:            FrameSessionStart,
		ClaudeSessionID: row.SessionKey,
		SessionRowID:    row.ID,
		Cwd:             row.CWD,
		Text:            firstMessage,
		// 票 58：严格照请求原样透传（没带就不放字段）——签名载荷由客户端
		// 按同一请求构造，服务器替客户端补值会让代理验签失败。
		Model:    choice.Model,
		Effort:   choice.Effort,
		Auth:     firstAuth(auth),
		ClientIP: contextx.IP(ctx),
	}) {
		// 在线检查与入队之间连接可能断开/队列满：按 409 返回，调用方据此
		// 清理刚建的会话行（票 05b 的孤儿行处理）。
		return offlineErr()
	}
	return nil
}

// ResumeSession 校验并转发 session.resume：原地续开（fork=false）时
// source 与 target 是同一行；分叉续开（fork=true，ADR-0014）时 source 是
// 被分叉的行（允许 hook 会话——终端会话分叉续开是核心诉求），target 是
// 代理托管的新行，分叉出的新会话 ID 经 session.state 落到 target 行。
// 票 19 起出帧路径收口到 sendResumeFrame：有行（本函数）与无行
// （forkWithoutRecord）两条分支对代理来说完全同形。
func (s *Service) ResumeSession(ctx context.Context, userID, sourceRowID, targetRowID string, fork bool, choice ModelChoice, auth ...*CommandAuth) error {
	if targetRowID == "" {
		targetRowID = sourceRowID
	}
	// 目标行：代理托管的行，全量校验。
	target, ok, err := s.loadAgentSession(ctx, userID, targetRowID)
	if err != nil {
		return err
	}
	if !ok {
		return offlineErr()
	}
	// 源行：只校验属主（分叉源允许 hook 会话）；原地续开时就是目标行。
	source := target
	if fork && sourceRowID != targetRowID {
		source, err = s.sessions.GetOwnedSession(ctx, userID, sourceRowID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
			}
			return fmt.Errorf("failed to load fork source session: %w", err)
		}
	}
	return s.sendResumeFrame(ctx, userID, target, source.SessionKey, source.CWD, fork, choice, auth...)
}

// sendResumeFrame 校验目标代理在线与源目录白名单后转发 session.resume：
// sourceKey/sourceCWD 是源 claude 会话键与源目录（跨目录 resume 失败：必须
// 沿用源目录）。有行路径（ResumeSession）与无行路径（票 19 的
// forkWithoutRecord）共用这一条出帧路径——对代理来说两条分支完全同形。
// 票 20：目标行当前没有任何 agent 消息时帧带 import_history——历史在代理
// 本机的 transcript 里，代理据此回填；行上已有消息（回填过或聊过）不再
// 置位，重复 resume 不产生重复回填。查询失败降级为不带标记（续开本身不
// 该被一个可降级的增强挡住），只记日志排障。
func (s *Service) sendResumeFrame(ctx context.Context, userID string, target *model.ClaudeSession, sourceKey, sourceCWD string, fork bool, choice ModelChoice, auth ...*CommandAuth) error {
	if !s.registry.Online(target.APITokenID) {
		return offlineErr()
	}
	got, err := s.whitelistOf(target.APITokenID)
	if err != nil {
		return err
	}
	if !UnderWhitelist(sourceCWD, got.Folders) {
		return services.NewError(409, model.CodeAgentOffline, "这个文件夹不在远程助手允许的范围里")
	}
	importHistory := false
	if s.store != nil {
		has, err := s.store.HasMessages(ctx, userID, target.ID)
		if err != nil {
			s.log.Warn("failed to check agent messages for resume import_history",
				"row_id", target.ID, "err", err)
		} else {
			importHistory = !has
		}
	}
	if !s.registry.Send(target.APITokenID, Frame{
		Type:            FrameSessionResume,
		ClaudeSessionID: sourceKey,
		SessionRowID:    target.ID,
		Cwd:             sourceCWD,
		Fork:            fork,
		ImportHistory:   importHistory,
		// 票 58：严格照请求原样透传（没带就不放字段），不用目标行的已有
		// 取值兜底——客户端签名覆盖的就是请求里的值。
		Model:    choice.Model,
		Effort:   choice.Effort,
		Auth:     firstAuth(auth),
		ClientIP: contextx.IP(ctx),
	}) {
		// 与 StartSession 同一兜底：入队失败按 409，调用方标记目标行 ended。
		return offlineErr()
	}
	return nil
}

// StopSession 校验并转发 session.stop：属主、source=agent、代理在线。
func (s *Service) StopSession(ctx context.Context, userID, rowID string) error {
	row, ok, err := s.loadAgentSession(ctx, userID, rowID)
	if err != nil {
		return err
	}
	if !ok || !s.registry.Online(row.APITokenID) {
		return offlineErr()
	}
	s.registry.Send(row.APITokenID, Frame{
		Type:            FrameSessionStop,
		ClaudeSessionID: row.SessionKey,
		SessionRowID:    row.ID,
		ClientIP:        contextx.IP(ctx),
	})
	return nil
}

// InterruptSession 校验并转发 session.interrupt（票 21，spec 决策 33）：
// 打断当前生成、进程保留。校验链与 SendMessage/StopSession 完全一致（属主
// 404 / source=agent / 代理在线 409）；下发 interrupt 帧后即返回——claude
// 中断当前动作并吐 result，代理照常上报 idle，状态经既有轮次事件收敛。
// 幂等：claude 对空闲进程 Interrupt 无害（research 第 7 节），重复点击/已
// idle 再点都安全；代理侧行无存活进程回 unknown_session 错误帧，服务器只
// 记日志。票 60 起 stop 不再同口径：它的无存活进程分支改为按“已结束”上
// 报 session.state exited（打断后会话仍可继续，不该收敛成已结束）。
func (s *Service) InterruptSession(ctx context.Context, userID, rowID string) error {
	row, ok, err := s.loadAgentSession(ctx, userID, rowID)
	if err != nil {
		return err
	}
	if !ok || !s.registry.Online(row.APITokenID) {
		return offlineErr()
	}
	s.registry.Send(row.APITokenID, Frame{
		Type:            FrameSessionInterrupt,
		ClaudeSessionID: row.SessionKey,
		SessionRowID:    row.ID,
		ClientIP:        contextx.IP(ctx),
	})
	return nil
}

// SendMessage 校验并转发 message.send（票 04 发送端点的后端）：属主、
// source=agent、代理在线，任一不满足按契约回 404/409。204 由传输层在
// 无错误时返回；下发走注册表队列，代理不在线本来就是 409 前置拦截。
// 票 10 场景 C：帧恒带 cwd（会话行的权威工作目录）——代理对无存活进程
// 的行据此原地 --resume 再投递（自动续开），消息不再凭空消失；白名单由
// 代理按本地权威二次校验（spec 3 决策 6）。
func (s *Service) SendMessage(ctx context.Context, userID, rowID, text string, choice ModelChoice, auth ...*CommandAuth) error {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) == 0 {
		return services.ValidationError([]model.FieldIssue{{Field: "text", Rule: "required"}})
	}
	if len([]rune(trimmed)) > MaxMessageChars {
		return services.ValidationError([]model.FieldIssue{{Field: "text", Rule: "max"}})
	}
	choice = TrimModelChoice(choice)
	if err := ValidateModelSyntax(choice.Model, choice.Effort); err != nil {
		return err
	}
	if err := validateCommandAuth(firstAuth(auth)); err != nil {
		return err
	}
	row, ok, err := s.loadAgentSession(ctx, userID, rowID)
	if err != nil {
		return err
	}
	// 票 65 审查：只读跟随行不能被直接发话（无进程的行会自动续开起进程，
	// 绕过“在电脑上继续”的确认）；接管只走 session.resume。
	if row != nil && row.ViewOnly {
		return readOnlyFollowErr()
	}
	if !ok || !s.registry.Online(row.APITokenID) {
		return offlineErr()
	}
	// 票 58：网页签的是行上的当前取值；请求体带了但与行不一致（切换刚
	// 完成/并发）说明这条签名注定验签失败——提前 409 说清，不白跑一趟。
	if (choice.Model != "" && choice.Model != row.Model) ||
		(choice.Effort != "" && choice.Effort != row.Effort) {
		return services.NewError(409, model.CodeConflict, "这个对话的模型刚切换过，请重新发送")
	}
	s.registry.Send(row.APITokenID, Frame{
		Type:            FrameMessageSend,
		ClaudeSessionID: row.SessionKey,
		SessionRowID:    row.ID,
		Cwd:             row.CWD,
		Text:            trimmed,
		// 票 58：严格照请求原样透传（没带就不放字段）；行上的值只做展示。
		// 请求值与行值的一致性已在上面的 409 预检里核对过。
		Model:    choice.Model,
		Effort:   choice.Effort,
		Auth:     firstAuth(auth),
		ClientIP: contextx.IP(ctx),
	})
	return nil
}

// StopAllSessions 停止属主名下全部活跃远程会话（票 23 C0“停止全部”）：
// 列出 active（running/waiting/idle）且 source=agent 的会话行，对代理在线
// 的逐一下发 session.stop，返回已下发的条数（代理离线的行无法送达，不
// 计数也不报错——离线代理的行本来就在下线时被标 ended）。安全操作：不受
// 限流约束，也不要求逐一属主校验（清单查询本身已按属主过滤）。
func (s *Service) StopAllSessions(ctx context.Context, userID string) (int, error) {
	if s.agentTokens == nil || s.sessionAdmin == nil {
		return 0, internalErr()
	}
	rows, err := s.sessionAdmin.ListActiveAgentSessions(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to list active agent sessions: %w", err)
	}
	stopped := 0
	for _, row := range rows {
		if !s.registry.Online(row.APITokenID) {
			continue // 离线代理的行无法送达：不计入 stopped
		}
		if s.registry.Send(row.APITokenID, Frame{
			Type:            FrameSessionStop,
			ClaudeSessionID: row.SessionKey,
			SessionRowID:    row.ID,
			ClientIP:        contextx.IP(ctx),
		}) {
			stopped++
		}
	}
	return stopped, nil
}

// validateCommandAuth 只验签名信封的形状（票 24：服务器绝不验签——验签
// 在本机代理）：device_id/nonce/sig 非空、ts 是正数即放行。形状不完整回
// 400（客户端的签名流程有 bug，透传没有意义）。
func validateCommandAuth(auth *CommandAuth) error {
	if auth == nil {
		return nil
	}
	var issues []model.FieldIssue
	if auth.DeviceID == "" {
		issues = append(issues, model.FieldIssue{Field: "auth.device_id", Rule: "required"})
	}
	if auth.TS <= 0 {
		issues = append(issues, model.FieldIssue{Field: "auth.ts", Rule: "required"})
	}
	if auth.Nonce == "" {
		issues = append(issues, model.FieldIssue{Field: "auth.nonce", Rule: "required"})
	}
	if auth.Sig == "" {
		issues = append(issues, model.FieldIssue{Field: "auth.sig", Rule: "required"})
	}
	if len(issues) > 0 {
		return services.ValidationError(issues)
	}
	return nil
}

// firstAuth 取可选签名信封（空变参返回 nil——调用方没有签名诉求）。
func firstAuth(auth []*CommandAuth) *CommandAuth {
	if len(auth) == 0 {
		return nil
	}
	return auth[0]
}
