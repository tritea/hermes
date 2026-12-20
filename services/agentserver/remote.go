// 远程入口的业务处理（票 05b，spec 3.11）：代理面板、新建远程会话、续开
// （原地/分叉）。全部走“登录属主 + purpose=agent Token 反查 + 代理在线 +
// 白名单”的校验链；会话行与 Token 行的属主条件内建在仓储里（ADR-0006）。
// 传输层（transports/http）只做请求解码与回应编码。
package agentserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// AgentTokenReader 是代理 Token 行的查询能力（票 05b），由
// repository/apitoken 实现。接口定义在使用方；属主条件内建在查询里。
type AgentTokenReader interface {
	// GetAgentTokenByPublicID 取属主一条有效的 purpose=agent Token；
	// 不存在/不属该属主/用途不对/已吊销/已过期都返回 model.ErrNotFound。
	GetAgentTokenByPublicID(ctx context.Context, userID, publicID string, at time.Time) (*model.APIToken, error)
	// ListValidAgentTokensByUser 列出属主全部有效的 purpose=agent Token。
	ListValidAgentTokensByUser(ctx context.Context, userID string, at time.Time) ([]model.APIToken, error)
}

// AgentSessionAdmin 是票 05b 需要的会话行写入与聚合查询能力，由
// repository/session 实现。接口按使用方需要裁剪，属主条件内建在方法里。
type AgentSessionAdmin interface {
	// CreateClaudeSession 插入一条会话行（新建远程会话/分叉续开的目标行）。
	CreateClaudeSession(ctx context.Context, sess *model.ClaudeSession) error
	// HookSessionKeysOwned 返回 keys 里属于本属主 hook 用途（终端 Claude
	// Code）会话行的那部分（票 47）：可续开列表据此剔除 hook 会话。
	HookSessionKeysOwned(ctx context.Context, userID string, keys []string) (map[string]bool, error)
	// GetOwnedSessionByAgentKey 按 (属主, 代理 Token, claude 会话键) 取行。
	GetOwnedSessionByAgentKey(ctx context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error)
	// GetOwnedSessionBySessionKey 按 (属主, claude 会话键) 取最近的会话行
	// （分叉续开的源行，允许是 hook 记录的终端会话）。
	GetOwnedSessionBySessionKey(ctx context.Context, userID, sessionKey string) (*model.ClaudeSession, error)
	// CountRunningSessionsByTokens 批量统计 Token 名下进行中（state=running）
	// 的会话数（票 16 起不含 idle：空闲不算“运行中”）。
	CountRunningSessionsByTokens(ctx context.Context, userID string, tokenIDs []string) (map[string]int64, error)
	// AgentSessionKeysOwned 批量报告哪些会话键属于 purpose=agent Token。
	AgentSessionKeysOwned(ctx context.Context, userID string, keys []string) (map[string]bool, error)
	// ListActiveAgentSessions 列出属主名下全部活跃（running/waiting/idle）
	// 且来源为代理 Token 的会话行（票 23 “停止全部”的清单来源）。
	ListActiveAgentSessions(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// UpdateAgentSessionModel 两列一起写会话行的模型与推理强度（票 58，
	// 切换成功后落行；属主条件内建，不存在回 model.ErrNotFound）。
	UpdateAgentSessionModel(ctx context.Context, userID, rowID, modelName, effort string) error
	// ListAgentSessionRowsByToken 列出一个代理 Token 名下 cwd 非空的全部
	// 会话行（票 64：认证通过后按行下发 session.follow 的清单来源）。
	ListAgentSessionRowsByToken(ctx context.Context, tokenID string) ([]model.ClaudeSession, error)
	// GetViewOnlyRowOfLocal 取属主某代理 Token 名下指向某本机行的只读跟随
	// 行（票 65）；查不到返回 model.ErrNotFound。
	GetViewOnlyRowOfLocal(ctx context.Context, userID, tokenID, localRowID string) (*model.ClaudeSession, error)
	// GetViewOnlyRowByKey 取属主某代理 Token 名下某会话键的只读跟随行
	// （票 65，电脑条目的入口）；查不到返回 model.ErrNotFound。
	GetViewOnlyRowByKey(ctx context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error)
	// ListHookRowsBySessionKey 列出属主某会话键下 hooks 用途的全部本机行，
	// last_event_at 最新的在前（票 67 插话的本机行解析：页面行是只读跟随行
	// 时按会话键找本机行；多个 hooks 接入码同键多行时取最近的一条）。
	ListHookRowsBySessionKey(ctx context.Context, userID, sessionKey string) ([]model.ClaudeSession, error)
	// ListWebRowsByToken 列出属主某代理 Token 名下 agent_id 为空的联网页行
	// （含只读跟随行，票 68 可续开的 conversation_id 解析）。
	ListWebRowsByToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error)
	// ListHookRowsLinkedToToken 列出被该 Token 网页行 follows_session_id
	// 指向的本机行（票 68）。
	ListHookRowsLinkedToToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error)
	// ListUnlinkedHookRows 列出没有任何跟随行指向的 hooks 主行（票 68）。
	ListUnlinkedHookRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListHookMainRows 列出属主全部 hooks 主行（agent_id 为空，票 68 审查
	// 第 4 条：统一归属规则按归属助手筛选本机成员）。
	ListHookMainRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListFollowRowsByUser 列出属主全部带 follows_session_id 指向的网页行，
	// 最新创建的在前（票 68 审查第 4 条）。
	ListFollowRowsByUser(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// ListHookSubAgentRows 列出属主 hooks 用途的子代理行（agent_id 非空，
	// 票 68 审查第 8 条：指向子代理行的跟随行不并进主会话）。
	ListHookSubAgentRows(ctx context.Context, userID string) ([]model.ClaudeSession, error)
	// CreateViewOnlyRow 插入只读跟随行（票 65）：撞唯一键时回读既有行并返回
	// created=false（不改既有行）。
	CreateViewOnlyRow(ctx context.Context, row *model.ClaudeSession) (*model.ClaudeSession, bool, error)
	// TouchViewOnlySessionLastEventAt 刷新只读跟随行的 last_event_at（票 65
	// 审查：messages.append 落库后调用；非只读行不动）。
	TouchViewOnlySessionLastEventAt(ctx context.Context, userID, rowID string, at time.Time) error
}

// AgentProxy 是代理面板的一行（api.md 第 7 节 GET /agent/proxies）：
// agent_id 是 Token 的 public_id（与 WS auth_ok 一致）。
type AgentProxy struct {
	AgentID         string
	Name            string
	Online          bool
	Folders         []string
	RunningSessions int64
	// 票 24：代理最后上报的本机指纹与签名门禁档位（网页据此提示“需要配对
	// 才能远程操作”）；票 36：离线保留最后已知值（快照读法）。未上报为空串。
	ProxyFP       string
	RequireSigned string
	// Paused 是代理最后上报的本机急停状态（票 27）：网页助手卡片显示
	// “已暂停”、该助手的对话禁用发送。票 36：离线保留最后已知值。
	// 未上报（旧代理）为 false。
	Paused bool
	// 票 58：可选模型清单、推理强度档位与新对话缺省值（最后上报的快照；
	// 离线保留最后已知值，从未上报为 []/空串）。
	Models        []OfferedModel
	Efforts       []string
	DefaultModel  string
	DefaultEffort string
}

// internalErr 是远程入口缺依赖时的兜底：生产装配恒有依赖，缺省只出现在
// 最小装配的单测里。
func internalErr() error {
	return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
}

// notFoundErr 是属主条件统一的 404：不泄露资源是否存在（api.md 第 2 节）。
func notFoundErr() error {
	return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
}

// notRecordedErr 是分叉续开源行的 404：终端会话没有被 Hermes 记录过，服务器
// 不知道它的 cwd，无法在正确目录里 resume。
func notRecordedErr() error {
	return services.NewError(404, model.CodeNotFound, "该会话未被 Hermes 记录，无法续开")
}

// folderNotAllowedErr 与 commands.go 的离线分支同一 409 语义：目录不在
// 代理当前连接上报的白名单里，指令无法送达。
func folderNotAllowedErr() error {
	return services.NewError(409, model.CodeAgentOffline, "这个文件夹不在远程助手允许的范围里")
}

// resumeConflictErr 是 running 会话的 409：原地续开会让两个 claude 进程
// 同时写同一份 transcript（不可逆的损坏，ADR-0014 的核心边界）。
func resumeConflictErr() error {
	return services.NewError(409, model.CodeConflict, "会话正在运行，不能重复续开")
}

// agentToken 按 (属主, public_id) 反查代理 Token；不存在/用途不对 404。
func (s *Service) agentToken(ctx context.Context, userID, publicID string) (*model.APIToken, error) {
	if s.agentTokens == nil {
		return nil, internalErr()
	}
	tok, err := s.agentTokens.GetAgentTokenByPublicID(ctx, userID, publicID, s.clock.Now())
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, notFoundErr()
		}
		return nil, fmt.Errorf("failed to load agent token: %w", err)
	}
	return tok, nil
}

// ListProxies 返回属主全部有效代理接入的面板数据（票 05b，spec 3.11）：
// 在线与否取注册表，白名单/指纹/档位取最后上报（票 36：离线保留最后已知
// 值——快照读法 LastAnnounced），运行中会话数走一条聚合查询。
// 无代理时返回空切片（前端按数组契约渲染，不是 null）。
func (s *Service) ListProxies(ctx context.Context, userID string) ([]AgentProxy, error) {
	if s.agentTokens == nil || s.sessionAdmin == nil {
		return nil, internalErr()
	}
	toks, err := s.agentTokens.ListValidAgentTokensByUser(ctx, userID, s.clock.Now())
	if err != nil {
		return nil, fmt.Errorf("failed to list agent tokens: %w", err)
	}
	tokenIDs := make([]string, 0, len(toks))
	for _, tok := range toks {
		tokenIDs = append(tokenIDs, tok.ID)
	}
	counts, err := s.sessionAdmin.CountRunningSessionsByTokens(ctx, userID, tokenIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to count running agent sessions: %w", err)
	}
	out := make([]AgentProxy, 0, len(toks))
	for _, tok := range toks {
		// 空切片而不是 nil：未上报白名单的代理在 JSON 里是 []，前端可安全 map。
		// 快照读法（票 36）：离线代理显示最后上报的白名单/指纹/档位（online
		// 照旧取注册表）——网页签名态跨断线稳定，重启代理后窗口期第一条消息
		// 带签名发出；从未上报的 Token 保持空值。门禁语义不受影响：新建/续开/
		// 发送的校验链先撞 registry.Online（409 agent_offline），白名单门
		// （whitelistOf）仍只认当前连接的上报（Announced）。
		folders := []string{}
		proxyFP, requireSigned := "", ""
		paused := false
		models := []OfferedModel{}
		efforts := []string{}
		defaultModel, defaultEffort := "", ""
		if ann, ok := s.LastAnnounced(tok.ID); ok {
			if len(ann.Folders) > 0 {
				folders = ann.Folders
			}
			proxyFP, requireSigned, paused = ann.ProxyFP, ann.RequireSigned, ann.Paused
			// 票 58：快照读法（离线保留最后已知值）；从未上报为 []。
			if len(ann.Models) > 0 {
				models = ann.Models
			}
			if len(ann.Efforts) > 0 {
				efforts = ann.Efforts
			}
			defaultModel, defaultEffort = ann.DefaultModel, ann.DefaultEffort
		}
		out = append(out, AgentProxy{
			AgentID:         tok.PublicID,
			Name:            tok.Name,
			Online:          s.registry.Online(tok.ID),
			Folders:         folders,
			RunningSessions: counts[tok.ID],
			ProxyFP:         proxyFP,
			RequireSigned:   requireSigned,
			Paused:          paused,
			Models:          models,
			Efforts:         efforts,
			DefaultModel:    defaultModel,
			DefaultEffort:   defaultEffort,
		})
	}
	return out, nil
}

// CreateSession 新建一条远程会话（票 05b，spec 3.11）：校验文本、代理归属、
// 在线与目录白名单，预分配 UUID 会话键并落行，再经既有 StartSession 下发
// session.start。任何下发失败都把新行标 ended，避免留下孤儿行。
func (s *Service) CreateSession(ctx context.Context, userID, agentID, folder, text string, choice ModelChoice, auth ...*CommandAuth) (string, error) {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) == 0 {
		return "", services.ValidationError([]model.FieldIssue{{Field: "text", Rule: "required"}})
	}
	if len([]rune(trimmed)) > MaxMessageChars {
		return "", services.ValidationError([]model.FieldIssue{{Field: "text", Rule: "max"}})
	}
	choice = TrimModelChoice(choice)
	if err := ValidateModelSyntax(choice.Model, choice.Effort); err != nil {
		return "", err
	}
	if err := validateCommandAuth(firstAuth(auth)); err != nil {
		return "", err
	}
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return "", err
	}
	if !s.registry.Online(tok.ID) {
		return "", offlineErr()
	}
	ann, err := s.whitelistOf(tok.ID)
	if err != nil {
		return "", err
	}
	if !UnderWhitelist(folder, ann.Folders) {
		return "", folderNotAllowedErr()
	}
	// 票 58：取值不在当前上报清单里 → 409 conflict（服务器预检是便利，
	// 权威在代理）；老代理没有清单时提示更新。
	if err := CheckModelChoice(ann, choice); err != nil {
		return "", err
	}
	if s.sessionAdmin == nil {
		return "", internalErr()
	}

	now := s.clock.Now()
	row := &model.ClaudeSession{
		ID:          uuid.NewString(),
		UserID:      userID,
		APITokenID:  tok.ID,
		SessionKey:  uuid.NewString(), // claude --session-id 要求 UUID
		AgentID:     "",               // 代理托管行不记 agent_id（票 02 惯例）
		CWD:         folder,
		ProjectName: model.ProjectNameFromCWD(folder),
		Model:       choice.Model,
		Effort:      choice.Effort,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	if err := s.sessionAdmin.CreateClaudeSession(ctx, row); err != nil {
		return "", fmt.Errorf("failed to create agent session row: %w", err)
	}
	// 复用指令通道的校验与下发；Send=false 已改为返回 offlineErr。这里再
	// 兜一次校验（代理可能在两次检查之间离线/白名单失效），失败即清理孤儿行。
	if err := s.StartSession(ctx, userID, row.ID, trimmed, choice, auth...); err != nil {
		s.endOrphanSession(ctx, userID, row.ID)
		return "", err
	}
	return row.ID, nil
}

// 续开模式（票 19 方案 C，spec 决策 31）：fork 分叉出新会话键（默认安全
// 档，与原会话互不同步）；takeover 原地接管（frame.fork=false，单线历史，
// 用户须保证电脑上不再并行续开同一会话）。
const (
	ResumeModeFork     = "fork"
	ResumeModeTakeover = "takeover"
)

// ResumeRemoteSession 续开一条本地会话（票 05b，ADR-0014；票 19 增补
// folder，方案 C 增补 mode 两档）：
//   - mode=fork（默认）：终端交互会话分叉续开；源行允许绑定 hooks Token
//     （只要求属于当前用户），新建代理托管的目标行，分叉出的新会话键经
//     session.state 落回。源行不存在（可续开列表里“从未被 Hermes 记录”的
//     终端会话）时改用请求带的 folder——分叉只依赖本机 transcript 与 cwd，
//     两者都真实存在，无需任何 Hermes 行。
//   - mode=takeover：原地接管（frame.fork=false，单线历史）。代理托管行
//     原地续开（旧 fork=false 的语义，running 时 409）；终端会话接管建
//     session_key=源会话键的目标行（单线，不再有分叉新键落回）。
func (s *Service) ResumeRemoteSession(ctx context.Context, userID, agentID, sessionID, folder, mode string, choice ModelChoice, auth ...*CommandAuth) (string, error) {
	choice = TrimModelChoice(choice)
	if err := ValidateModelSyntax(choice.Model, choice.Effort); err != nil {
		return "", err
	}
	if err := validateCommandAuth(firstAuth(auth)); err != nil {
		return "", err
	}
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return "", err
	}
	if !s.registry.Online(tok.ID) {
		return "", offlineErr()
	}
	if s.sessionAdmin == nil || s.sessions == nil {
		return "", internalErr()
	}
	// 票 58：显式取值先按当前清单预检（缺省沿用目标行已有取值时不预检——
	// 行的值在配置改动后可能已失效，权威判定在代理）。
	if !choice.IsZero() {
		ann, err := s.whitelistOf(tok.ID)
		if err != nil {
			return "", err
		}
		if err := CheckModelChoice(ann, choice); err != nil {
			return "", err
		}
	}
	if mode == "" {
		mode = ResumeModeFork // 防御旧调用方：传输层已归一，这里兜底默认分叉
	}
	switch mode {
	case ResumeModeFork:
		return s.forkRemoteSession(ctx, userID, tok.ID, sessionID, folder, choice, auth...)
	case ResumeModeTakeover:
		return s.takeoverRemoteSession(ctx, userID, tok.ID, sessionID, folder, choice, auth...)
	default:
		return "", services.ValidationError([]model.FieldIssue{{Field: "mode", Rule: "oneof"}})
	}
}

// forkRemoteSession 是分叉续开的分支：源行按会话键反查（不限 Token），
// 目标行绑当前代理 Token。票 19：源行不存在时 folder 是唯一能替代源行
// cwd 的信息——缺失维持既有 404 文案。新建失败与下发失败都要清理目标行。
func (s *Service) forkRemoteSession(ctx context.Context, userID, tokenID, sessionID, folder string, choice ModelChoice, auth ...*CommandAuth) (string, error) {
	source, err := s.sessionAdmin.GetOwnedSessionBySessionKey(ctx, userID, sessionID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			return "", fmt.Errorf("failed to load fork source session: %w", err)
		}
		if strings.TrimSpace(folder) == "" {
			return "", notRecordedErr()
		}
		if err := s.precheckWhitelist(tokenID, folder); err != nil {
			return "", err
		}
		return s.createResumeRow(ctx, userID, tokenID, sessionID, folder, true, choice, auth...)
	}
	now := s.clock.Now()
	target := &model.ClaudeSession{
		ID:          uuid.NewString(),
		UserID:      userID,
		APITokenID:  tokenID,
		SessionKey:  uuid.NewString(), // 临时键；分叉出的新键经 session.state 落回
		AgentID:     "",
		CWD:         source.CWD, // 跨目录 resume 失败：必须沿用源目录
		ProjectName: model.ProjectNameFromCWD(source.CWD),
		Model:       choice.Model,
		Effort:      choice.Effort,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	if err := s.sessionAdmin.CreateClaudeSession(ctx, target); err != nil {
		return "", fmt.Errorf("failed to create fork target session: %w", err)
	}
	if err := s.ResumeSession(ctx, userID, source.ID, target.ID, true, choice, auth...); err != nil {
		s.endOrphanSession(ctx, userID, target.ID)
		return "", err
	}
	return target.ID, nil
}

// takeoverRemoteSession 是接管续开的分支（票 19 方案 C）：原地 --resume
// <源会话键>（frame.fork=false，单线历史）。优先按 (属主, 本代理, 会话键)
// 找代理托管行——找到就是它原地续开（旧 fork=false 的语义不变）；没有
// 代理托管行时接管终端会话：源行（hook 记录，跨 Token 只要求属主）提供
// cwd，无行时用请求 folder。
func (s *Service) takeoverRemoteSession(ctx context.Context, userID, tokenID, sessionID, folder string, choice ModelChoice, auth ...*CommandAuth) (string, error) {
	row, err := s.sessionAdmin.GetOwnedSessionByAgentKey(ctx, userID, tokenID, sessionID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return "", fmt.Errorf("failed to load takeover agent session: %w", err)
	}
	if err == nil {
		if row.State == model.ClaudeSessionStateRunning {
			return "", resumeConflictErr()
		}
		// 票 58：请求带了取值就先更新行（缺省沿用行上已有取值）；随后
		// ResumeSession 从行读值放进帧。
		if !choice.IsZero() {
			if err := s.sessionAdmin.UpdateAgentSessionModel(ctx, userID, row.ID, choice.Model, choice.Effort); err != nil {
				return "", err
			}
			row.Model, row.Effort = choice.Model, choice.Effort
		}
		if err := s.ResumeSession(ctx, userID, row.ID, row.ID, false, choice, auth...); err != nil {
			// 下发失败（离线/队列满/白名单失效）：行标 ended，下一次可重试。
			s.endOrphanSession(ctx, userID, row.ID)
			return "", err
		}
		return row.ID, nil
	}
	source, err := s.sessionAdmin.GetOwnedSessionBySessionKey(ctx, userID, sessionID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			return "", fmt.Errorf("failed to load takeover source session: %w", err)
		}
		if strings.TrimSpace(folder) == "" {
			return "", notRecordedErr()
		}
		if err := s.precheckWhitelist(tokenID, folder); err != nil {
			return "", err
		}
		return s.createResumeRow(ctx, userID, tokenID, sessionID, folder, false, choice, auth...)
	}
	if source.State == model.ClaudeSessionStateRunning {
		// 源行还活着（终端 claude 正在跑）：原地接管=两个进程写同一
		// transcript（ADR-0014 的核心边界），与代理托管行的 409 同一语义。
		return "", resumeConflictErr()
	}
	// cwd 来自源行（跨目录 resume 失败：必须沿用源目录）；拒绝发生在落行前。
	if err := s.precheckWhitelist(tokenID, source.CWD); err != nil {
		return "", err
	}
	return s.createResumeRow(ctx, userID, tokenID, sessionID, source.CWD, false, choice, auth...)
}

// precheckWhitelist 在落行之前校验目录在代理当前连接上报的白名单子树里
// （票 19）：无行/终端路径的目标行先建后清不如一开始就不建——409 与既有
// 白名单错误同一语义（folderNotAllowedErr）。
func (s *Service) precheckWhitelist(tokenID, cwd string) error {
	ann, err := s.whitelistOf(tokenID)
	if err != nil {
		return err
	}
	if !UnderWhitelist(cwd, ann.Folders) {
		return folderNotAllowedErr()
	}
	return nil
}

// createResumeRow 建续开目标行并出 resume 帧（票 19）：行绑当前代理
// Token，cwd 是源目录（跨目录 resume 失败：必须沿用源目录）。fork=true
// 占临时 UUID（分叉出的新键经 session.state 落回）；takeover（fork=false）
// 的 session_key 直接用源会话键——单线：claude --resume 原地续用同一键，
// 不再有新键落回。调用方已做白名单预检；sendResumeFrame 内的复查是同一
// 判定的兜底（两次检查之间代理可能离线/白名单失效）。
func (s *Service) createResumeRow(ctx context.Context, userID, tokenID, sourceKey, cwd string, fork bool, choice ModelChoice, auth ...*CommandAuth) (string, error) {
	key := uuid.NewString()
	if !fork {
		key = sourceKey
	}
	now := s.clock.Now()
	target := &model.ClaudeSession{
		ID:          uuid.NewString(),
		UserID:      userID,
		APITokenID:  tokenID,
		SessionKey:  key,
		AgentID:     "",
		CWD:         cwd,
		ProjectName: model.ProjectNameFromCWD(cwd),
		Model:       choice.Model,
		Effort:      choice.Effort,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	if err := s.sessionAdmin.CreateClaudeSession(ctx, target); err != nil {
		return "", fmt.Errorf("failed to create resume target session: %w", err)
	}
	if err := s.sendResumeFrame(ctx, userID, target, sourceKey, cwd, fork, choice, auth...); err != nil {
		s.endOrphanSession(ctx, userID, target.ID)
		return "", err
	}
	return target.ID, nil
}

// endOrphanSession 把一条没能下发成功的会话行标 ended（票 05b）：不留没有
// 对应进程的 running 行，也避免它出现在 running_sessions 计数里。清理失败
// 只记日志——原始错误更重要。
func (s *Service) endOrphanSession(ctx context.Context, userID, rowID string) {
	if s.states == nil {
		return
	}
	at := s.clock.Now()
	if err := s.states.UpdateAgentSessionState(ctx, userID, rowID, "", model.ClaudeSessionStateEnded, &at); err != nil {
		s.log.Warn("failed to mark orphan agent session ended",
			"row_id", rowID, "err", err)
	}
}
