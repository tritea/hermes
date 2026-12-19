// 各资源的接口函数（api.md 第 5–9 节）：薄封装，回应统一走 request()
// 过 Zod。204 的调用用 voidSchema，data 为 null。
import { z } from 'zod'
import { request, requestBlob, voidSchema } from '@/api/client'
import {
  adminSettingsSchema,
  adminStatsSchema,
  adminUserSchema,
  adminUsersListSchema,
  agentDirPageSchema,
  agentDirSchema,
  agentFolderSchema,
  agentProxySchema,
  agentSessionCreatedSchema,
  resumablePageSchema,
  pairedDeviceSchema,
  auditListSchema,
  decisionResultSchema,
  hookConfigSchema,
  instructionSchema,
  issuedLoginSchema,
  messagesPageSchema,
  noticeItemSchema,
  noticesListSchema,
  requestsListSchema,
  requestDetailSchema,
  requestStatsSchema,
  resumableSessionSchema,
  sessionDetailSchema,
  sessionEventsListSchema,
  sessionsListSchema,
  sessionSummarySchema,
  setupStatusSchema,
  stepUpStatusSchema,
  tokenCreatedSchema,
  tokenItemSchema,
  userSchema,
  userSettingsSchema,
  vapidKeySchema,
} from '@/api/schema'
import { ApiError } from '@/api/client'
import type {
  AdminSettings,
  AdminStats,
  AdminUser,
  AgentDirPage,
  AgentFolder,
  AgentProxy,
  AgentSessionCreated,
  PairedDevice,
  AuditItem,
  DecisionResult,
  HookConfig,
  Instruction,
  IssuedLogin,
  MessagesPage,
  NoticeItem,
  RequestDetail,
  RequestStats,
  RequestSummary,
  ResumablePage,
  SessionDetail,
  SessionEvent,
  SessionSummary,
  SettingsUpdate,
  SetupStatus,
  StepUpStatus,
  TokenCreated,
  TokenItem,
  TokenPolicyPatch,
  TokenPurpose,
  User,
  UserSettings,
  VapidKey,
} from '@/api/schema'

// emptyObjectSchema 给恒定回应 `{}` 的接口用（api.md 第 5 节注册等）。
const emptyObjectSchema = z.record(z.string(), z.unknown())

export interface LoginInput {
  email: string
  password: string
}

// —— 认证（api.md 第 5 节） ——

export function register(input: LoginInput): Promise<void> {
  return request({ method: 'POST', path: '/auth/register', body: input, schema: emptyObjectSchema, anonymous: true }).then(() => undefined)
}

export function resendCode(email: string): Promise<void> {
  return request({ method: 'POST', path: '/auth/resend-code', body: { email }, schema: emptyObjectSchema, anonymous: true }).then(() => undefined)
}

export function verifyEmail(email: string, code: string): Promise<IssuedLogin> {
  return request({
    method: 'POST',
    path: '/auth/verify-email',
    body: { email, code },
    schema: issuedLoginSchema,
    anonymous: true,
  }).then((r) => r.data)
}

export function login(input: LoginInput): Promise<IssuedLogin> {
  return request({ method: 'POST', path: '/auth/login', body: input, schema: issuedLoginSchema, anonymous: true }).then((r) => r.data)
}

// verifyRegion 用登录回应里的挑战令牌与邮箱验证码确认异地登录（票 25）。
// 成功回应与普通登录同形，令牌按同一条路径入账。
export function verifyRegion(challengeToken: string, code: string): Promise<IssuedLogin> {
  return request({
    method: 'POST',
    path: '/auth/verify-region',
    body: { challenge_token: challengeToken, code },
    schema: issuedLoginSchema,
    anonymous: true,
  }).then((r) => r.data)
}

// resendRegionCode 重发异地登录验证码：60 秒冷却，锁定期间 429。
export function resendRegionCode(challengeToken: string): Promise<void> {
  return request({
    method: 'POST',
    path: '/auth/resend-region-code',
    body: { challenge_token: challengeToken },
    schema: emptyObjectSchema,
    anonymous: true,
  }).then(() => undefined)
}

export function forgotPassword(email: string): Promise<void> {
  return request({ method: 'POST', path: '/auth/forgot-password', body: { email }, schema: emptyObjectSchema, anonymous: true }).then(() => undefined)
}

export function resetPassword(token: string, newPassword: string): Promise<void> {
  return request({
    method: 'POST',
    path: '/auth/reset-password',
    body: { token, new_password: newPassword },
    schema: voidSchema,
    anonymous: true,
  }).then(() => undefined)
}

export function logout(refreshToken: string): Promise<void> {
  return request({
    method: 'POST',
    path: '/auth/logout',
    body: { refresh_token: refreshToken },
    schema: voidSchema,
    anonymous: true,
  }).then(() => undefined)
}

export function me(): Promise<User> {
  return request({ method: 'GET', path: '/auth/me', schema: z.object({ user: userSchema }) }).then((r) => r.data.user)
}

export function changePassword(currentPassword: string, newPassword: string): Promise<void> {
  return request({
    method: 'POST',
    path: '/auth/change-password',
    body: { current_password: currentPassword, new_password: newPassword },
    schema: voidSchema,
  }).then(() => undefined)
}

// —— 高危操作邮箱二次验证（票 26） ——
// 这四个接口不经过验证弹窗（stepUpGate 明确跳过 /auth/step-up），
// 否则验证失败会递归弹窗。

export function getStepUpStatus(): Promise<StepUpStatus> {
  return request({ method: 'GET', path: '/auth/step-up/status', schema: stepUpStatusSchema }).then((r) => r.data)
}

export function requestStepUpCode(): Promise<void> {
  return request({ method: 'POST', path: '/auth/step-up/request', schema: emptyObjectSchema }).then(() => undefined)
}

export function verifyStepUpCode(code: string): Promise<StepUpStatus> {
  return request({
    method: 'POST',
    path: '/auth/step-up/verify',
    body: { code },
    schema: stepUpStatusSchema,
  }).then((r) => r.data)
}

export function relockStepUp(): Promise<void> {
  return request({ method: 'POST', path: '/auth/step-up/lock', schema: voidSchema }).then(() => undefined)
}

// —— 首次初始化（票 01 契约，匿名接口） ——

export interface SetupSmtpInput {
  host: string
  port: number
  username: string
  password: string
  from: string
  encryption: string
}

export interface SetupInput {
  code: string
  email: string
  password: string
  registration_mode: 'open' | 'closed'
  // smtp 可省略：用户完全不碰 SMTP 区时不提交，服务端保留原配置。
  smtp?: SetupSmtpInput
}

export function getSetupStatus(): Promise<SetupStatus> {
  return request({
    method: 'GET',
    path: '/setup/status',
    schema: setupStatusSchema,
    anonymous: true,
  }).then((r) => r.data)
}

export function submitSetup(input: SetupInput): Promise<IssuedLogin> {
  return request({
    method: 'POST',
    path: '/setup',
    body: input,
    schema: issuedLoginSchema,
    anonymous: true,
  }).then((r) => r.data)
}

// —— 请求与决策（api.md 第 7 节） ——

export function listRequests(status: 'pending' | 'all', page: number, limit: number) {
  return request({
    method: 'GET',
    path: `/requests?status=${status}&page=${page}&limit=${limit}`,
    schema: requestsListSchema,
  }).then((r) => r.data.items)
}

// —— 请求历史（api.md 第 7 节，P2-01）：筛选列表、统计与导出 ——

// RequestHistoryQuery 是 GET /requests 的筛选参数（api.md 第 7 节）。
// status 缺省 pending（收件箱）；历史页传 done/all。
export interface RequestHistoryQuery {
  status?: 'pending' | 'done' | 'all'
  kind?: string
  tool_name?: string
  token_id?: string
  session_id?: string
  from?: string
  to?: string
  risk?: boolean
  decision_via?: string
  q?: string
  page?: number
  limit?: number
}

// historyQueryString 把筛选参数编成查询串：空值不带。
export function historyQueryString(query: RequestHistoryQuery): string {
  const params = new URLSearchParams()
  if (query.status) params.set('status', query.status)
  if (query.kind) params.set('kind', query.kind)
  if (query.tool_name) params.set('tool_name', query.tool_name)
  if (query.token_id) params.set('token_id', query.token_id)
  if (query.session_id) params.set('session_id', query.session_id)
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  if (query.risk) params.set('risk', 'true')
  if (query.decision_via) params.set('decision_via', query.decision_via)
  if (query.q) params.set('q', query.q)
  if (query.page) params.set('page', String(query.page))
  if (query.limit) params.set('limit', String(query.limit))
  const qs = params.toString()
  return qs === '' ? '' : `?${qs}`
}

// listRequestsHistory 分页拉筛选后的请求历史：条目同摘要视图，total 走
// meta。
export function listRequestsHistory(
  query: RequestHistoryQuery,
): Promise<{ items: RequestSummary[]; total?: number }> {
  return request({
    method: 'GET',
    path: `/requests${historyQueryString(query)}`,
    schema: requestsListSchema,
  }).then((r) => ({ items: r.data.items, total: r.meta?.total }))
}

// getRequestStats 拉时间范围的请求统计；from/to 缺省由服务端取近 7 天。
export function getRequestStats(from?: string, to?: string): Promise<RequestStats> {
  const params = new URLSearchParams()
  if (from) params.set('from', from)
  if (to) params.set('to', to)
  const qs = params.toString()
  return request({
    method: 'GET',
    path: `/requests/stats${qs === '' ? '' : `?${qs}`}`,
    schema: requestStatsSchema,
  }).then((r) => r.data)
}

// exportRequestsCSV 下载 CSV 导出（同筛选参数）：fetch Blob 带认证头，
// 返回 Blob 与建议文件名（Content-Disposition 里没有就按日期兜底）。
export async function exportRequestsCSV(query: RequestHistoryQuery): Promise<void> {
  const blob = await requestBlob(`/requests/export.csv${historyQueryString(query)}`)
  const today = new Date().toISOString().slice(0, 10).replaceAll('-', '')
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `requests-${today}.csv`
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export function getRequestDetail(id: string): Promise<RequestDetail> {
  return request({ method: 'GET', path: `/requests/${id}`, schema: requestDetailSchema }).then((r) => r.data)
}

// DecisionBody 是决策请求体（api.md 第 7 节按类型区分的决策集）。
export type DecisionBody =
  // remember_tool 是“本对话内不再询问”（票 28）：只对远程会话的权限
  // 请求有意义；已配对时 approval 照常附带。
  | { type: 'allow'; approval?: ApprovalProofBody; remember_tool?: boolean }
  | { type: 'deny'; message?: string }
  | { type: 'deny'; interrupt: true; message?: string }
  | { type: 'handback' }
  | { type: 'answer'; answers: Record<string, string> }

export function submitDecision(id: string, body: DecisionBody): Promise<DecisionResult> {
  return request({
    method: 'POST',
    path: `/requests/${id}/decision`,
    body,
    schema: decisionResultSchema,
  }).then((r) => r.data)
}

// —— API Token 与 hook 配置（api.md 第 6 节） ——

export function listTokens(): Promise<TokenItem[]> {
  return request({ method: 'GET', path: '/tokens', schema: z.array(tokenItemSchema) }).then((r) => r.data)
}

// createToken 创建接入码（票 31）：purpose 是用途封闭词汇（hooks|agent），
// 缺省 hooks 也显式送进请求体——服务端有同样的缺省，但显式更清楚；
// policy 是 hook 专属的值守/事件策略，远程助手码没有这个概念（调用方
// 传 {} 表示不带策略字段）。
export function createToken(name: string, policy: TokenPolicyPatch = {}, purpose: TokenPurpose = 'hooks'): Promise<TokenCreated> {
  return request({ method: 'POST', path: '/tokens', body: { name, purpose, ...policy }, schema: tokenCreatedSchema }).then((r) => r.data)
}

// patchToken 部分更新一条 Token 的值守策略（api.md 第 6 节）；回应是
// 更新后的完整列表条目。
export function patchToken(id: string, patch: TokenPolicyPatch): Promise<TokenItem> {
  return request({ method: 'PATCH', path: `/tokens/${id}`, body: patch, schema: tokenItemSchema }).then((r) => r.data)
}

export function revokeToken(id: string): Promise<void> {
  return request({ method: 'DELETE', path: `/tokens/${id}`, schema: voidSchema }).then(() => undefined)
}

// getHookConfig 拉 hook 配置模板。extras 是附加提醒事件的路径键（票
// P2-02）：页面勾选 stop-failure / notification 时带上，模板才包含它们。
export function getHookConfig(extras: string[] = []): Promise<HookConfig> {
  const qs = extras.length > 0 ? `?extras=${extras.join(',')}` : ''
  return request({ method: 'GET', path: `/tokens/hook-config${qs}`, schema: hookConfigSchema }).then((r) => r.data)
}

// —— 会话与指令（api.md 第 8 节，票 14 落地列表/详情/时间线）。 ——

export interface SessionListQuery {
  state?: string
  page?: number
  limit?: number
}

export function listClaudeSessions(query: SessionListQuery = {}): Promise<SessionSummary[]> {
  const params = new URLSearchParams()
  if (query.state) params.set('state', query.state)
  if (query.page) params.set('page', String(query.page))
  if (query.limit) params.set('limit', String(query.limit))
  const qs = params.toString()
  return request({
    method: 'GET',
    path: `/sessions${qs === '' ? '' : `?${qs}`}`,
    schema: sessionsListSchema,
  }).then((r) => r.data.items)
}

export function getClaudeSession(id: string): Promise<SessionDetail> {
  return request({ method: 'GET', path: `/sessions/${id}`, schema: sessionDetailSchema }).then((r) => r.data)
}

export function listSessionEvents(id: string, page = 1, limit = 20): Promise<SessionEvent[]> {
  return request({
    method: 'GET',
    path: `/sessions/${id}/events?page=${page}&limit=${limit}`,
    schema: sessionEventsListSchema,
  }).then((r) => r.data.items)
}

export function listInstructions(sessionID: string): Promise<Instruction[]> {
  return request({
    method: 'GET',
    path: `/sessions/${sessionID}/instructions`,
    schema: z.array(instructionSchema),
  }).then((r) => r.data)
}

export function createInstruction(
  sessionID: string,
  body: string,
  onStop = true,
  onPrompt = false,
): Promise<Instruction> {
  return request({
    method: 'POST',
    path: `/sessions/${sessionID}/instructions`,
    body: { body, on_stop: onStop, on_prompt: onPrompt },
    schema: instructionSchema,
  }).then((r) => r.data)
}

export function cancelInstruction(instructionID: string): Promise<void> {
  return request({ method: 'DELETE', path: `/instructions/${instructionID}`, schema: voidSchema }).then(() => undefined)
}

// —— 远程会话消息（remote-agent 票 04，spec 3.5/5）。REST 增量拉 + 轻量
// agent.message 信号（事件只带 max_seq，正文一律经这里回拉）；POST 的
// 服务端落地与 WS 下发是票 02 范围，客户端先按契约就位。 ——

// listSessionMessages 拉一页消息：after 传本地已有最大 seq（首页传 0），
// limit 契约定 100；has_more=true 时调用方循环续拉，直到拉平。
export function listSessionMessages(sessionID: string, after: number, limit = 100): Promise<MessagesPage> {
  return request({
    method: 'GET',
    path: `/sessions/${sessionID}/messages?after=${after}&limit=${limit}`,
    schema: messagesPageSchema,
  }).then((r) => r.data)
}

// sendSessionMessage 给远程会话发一条消息：回合中发送由服务端并入当前轮
// （steering，UI 负责标注）；回应无正文——新消息经 agent.message 事件
// 回流后按 seq 增量拉取，前端不做本地插值。
export function sendSessionMessage(
  sessionID: string,
  text: string,
  auth?: CommandAuthBody,
  model?: string,
  effort?: string,
): Promise<void> {
  // 票 58：会话行上的取值随消息一起发（远程助手重启后的自动续开要靠它
  // 拿参数）；空值/“默认”都不带键，与旧请求体字节一致。
  const body: Record<string, unknown> = { text }
  if (auth !== undefined) body.auth = auth
  const outgoingModel = model === undefined || model === 'default' ? '' : model
  if (outgoingModel !== '') body.model = outgoingModel
  if (effort !== undefined && effort !== '') body.effort = effort
  return request({
    method: 'POST',
    path: `/sessions/${sessionID}/messages`,
    body,
    schema: voidSchema,
  }).then(() => undefined)
}

// SwitchSessionModelInput 是 POST /sessions/{id}/model 的请求体（票 58）。
// “默认”项不产生 model/effort 键（空 = 让远程助手用它配置的默认模型）。
export interface SwitchSessionModelInput {
  model?: string
  effort?: string
  auth?: CommandAuthBody
}

// switchSessionModel 切换一个远程对话的模型/推理强度（票 58）：服务器同步
// 等远程助手应答（≤10 秒），200 回应与 GET /sessions/{id} 同形——调用方用
// 它刷新详情（头部取值与后续签名都以此为准）。409 agent_offline/conflict、
// 504 agent_offline、403 forbidden 的文案由服务端给白话。
export function switchSessionModel(
  sessionID: string,
  input: SwitchSessionModelInput,
): Promise<SessionDetail> {
  const body: Record<string, unknown> = {}
  if (input.auth !== undefined) body.auth = input.auth
  const outgoingModel = input.model === undefined || input.model === 'default' ? '' : input.model
  if (outgoingModel !== '') body.model = outgoingModel
  if (input.effort !== undefined && input.effort !== '') body.effort = input.effort
  return request({
    method: 'POST',
    path: `/sessions/${sessionID}/model`,
    body,
    schema: sessionDetailSchema,
  }).then((r) => r.data)
}

// interruptSession 打断远程会话的当前生成（remote-agent 票 21，spec 决策 33）：
// 进程保留——claude 停下当前动作并回 result，状态经轮次事件收敛回已完成，
// 会话可继续；与“停止会话”（杀进程）不同路。幂等：已 idle 再点无害。
export function interruptSession(sessionID: string): Promise<void> {
  return request({
    method: 'POST',
    path: `/sessions/${sessionID}/interrupt`,
    schema: voidSchema,
  }).then(() => undefined)
}

// stopSession 结束远程会话（remote-agent 票 60，spec 决策 67）：进程退出、
// 行收敛“已结束”、释放并发名额；之后给该对话发消息会自动重新打开。止损
// 通道：免邮箱安全验证、不限流、不要求签名。幂等：行上没有存活进程（远程
// 助手重启留下的空闲行）时按已结束收敛，重复点击无害。
export function stopSession(sessionID: string): Promise<void> {
  return request({
    method: 'POST',
    path: `/sessions/${sessionID}/stop`,
    schema: voidSchema,
  }).then(() => undefined)
}

// —— 远程代理面板（remote-agent 票 05，spec 3.11）——
// 后端端点由后续票实现（路径/形状以此处注释为准）：代理面板与新建远程
// 会话的四个接口都挂在 /agent 前缀下，与代理 WS 通道（ADR-0013）同一
// 鉴权域（登录态访问；代理侧才用 API token）。

// AgentCreateInput 是新建远程会话的请求体：在线代理、其白名单内的目录
// 与首条消息（消息必填——发送即开出会话的第一轮）。
export interface AgentCreateInput {
  agent_id: string
  folder: string
  text: string
  // 票 58：模型与推理强度（可选）。model 是 --model 原样值或保留值
  // default；effort ∈ low|medium|high|max。缺省 = 不带参数（CLI 默认）。
  model?: string
  effort?: string
  // auth 是已配对设备的指令签名信封（票 24，可选）：服务器只验形状、原路
  // 透传到 session.start 帧，验签在本机代理。
  auth?: CommandAuthBody
}

// CommandAuthBody 与 security/signing.ts 的 CommandAuth 同形（避免 api 层
// 反向依赖 security 模块的运行时实现）。
export interface CommandAuthBody {
  device_id: string
  ts: number
  nonce: string
  sig: string
}

// ApprovalProofBody 是 allow 决策的批准证明（票 24，可选）。
export interface ApprovalProofBody {
  device_id: string
  nonce: string
  expires_at: number
  sig: string
}

// listAgentProxies 拉代理面板数据（在线状态、白名单、运行中会话数）。
// 404 表示服务端没有代理通道（旧版本）：返回 null 而不是抛错，调用方
// 据此整块隐藏面板（票 13 推送开关的降级模式）；其余错误照常抛 ApiError。
export function listAgentProxies(): Promise<AgentProxy[] | null> {
  return request({ method: 'GET', path: '/agent/proxies', schema: z.array(agentProxySchema) })
    .then((r) => r.data)
    .catch((err: unknown) => {
      if (err instanceof ApiError && err.status === 404) return null
      throw err
    })
}

// createAgentSession 新建远程会话：服务端经代理通道下发 session.start
// （cwd∈白名单由代理校验）。回应只带 claude_session_id，前端跳该会话的
// “对话”页签。409 agent_offline（代理离线）/白名单不符等错误由调用方
// toast 展示服务端消息。
export function createAgentSession(input: AgentCreateInput): Promise<AgentSessionCreated> {
  return request({ method: 'POST', path: '/agent/sessions', body: input, schema: agentSessionCreatedSchema }).then(
    (r) => r.data,
  )
}

// AGENT_PAGE_LIMIT 是侧栏分页的默认页大小（票 45）：文件夹展开时一次取
// 50 条，滚动到底再取下一页；新建对话的子目录列举同档。
export const AGENT_PAGE_LIMIT = 50

// PageQuery 是分页端点的查询参数（票 45，票 43 契约）：偏移、页大小，
// 以及可续开查询的子树开关（subtree=false 只取该目录自己的对话）。
export interface PageQuery {
  offset?: number
  limit?: number
  subtree?: boolean
}

// pageParams 拼分页参数：新前端一律带 offset/limit（不带分页参数的旧形态
// 只给未刷新的旧前端，这里不依赖）。
function pageParams(query: PageQuery): { offset: number; limit: number } {
  return {
    offset: query.offset ?? 0,
    limit: query.limit ?? AGENT_PAGE_LIMIT,
  }
}

// listAgentFolders 拉轻量文件夹索引（票 45，GET /agent/folders）：白名单
// 子树里有对话记录的目录与会话数，按路径排序。侧栏打开时取一次，展开
// 文件夹才取该目录自己的会话；代理离线 409 由调用方显示离线提示。
export function listAgentFolders(agentId: string): Promise<AgentFolder[]> {
  const params = new URLSearchParams({ agent_id: agentId })
  return request({
    method: 'GET',
    path: `/agent/folders?${params.toString()}`,
    schema: z.array(agentFolderSchema),
  }).then((r) => r.data)
}

// listResumableSessions 拉某代理某目录下的可续开会话（ADR-0014：代理扫描
// 本地 transcripts，白名单外不扫）。票 45 起分页取：subtree=false 只取该
// 目录自己的对话，回应是 {items,total,offset,limit}；interactive=true 的
// 条目续开时必须分叉。
export function listResumableSessions(
  agentId: string,
  folder: string,
  query: PageQuery = {},
): Promise<ResumablePage> {
  const { offset, limit } = pageParams(query)
  const params = new URLSearchParams({
    agent_id: agentId,
    folder,
    offset: String(offset),
    limit: String(limit),
    subtree: query.subtree === true ? '1' : '0',
  })
  return request({
    method: 'GET',
    path: `/agent/resumable?${params.toString()}`,
    schema: resumablePageSchema,
  }).then((r) => r.data)
}

// listAgentDirs 拉某代理某个白名单根的直属子目录（票 12，spec 决策 17）：
// 服务端经代理 WS 下发 dir.list 并等待 dir.report。folder 必须恰好是上报
// 白名单根之一（根下第一层的列举语义）；path 是完整路径，前端选它当新建
// 会话的 folder。票 45 起分页取（offset/limit），回应是
// {items,total,offset,limit}。校验/超时口径与 listResumableSessions 一致
// （409 离线或非根目录、504 代理未响应）。
export function listAgentDirs(agentId: string, folder: string, query: PageQuery = {}): Promise<AgentDirPage> {
  const { offset, limit } = pageParams(query)
  const params = new URLSearchParams({
    agent_id: agentId,
    folder,
    offset: String(offset),
    limit: String(limit),
  })
  return request({
    method: 'GET',
    path: `/agent/dirs?${params.toString()}`,
    schema: agentDirPageSchema,
  }).then((r) => r.data)
}

// AgentResumeMode 续开模式（票 19 方案 C）：'fork' 分叉成新对话（默认安全
// 档，与原对话互不同步）；'takeover' 原地接管原对话（单线历史——接管后必须
// 保证这台电脑上不再同时续开，两个程序写同一份记录可能损坏）。
export type AgentResumeMode = 'fork' | 'takeover'

// AgentResumeInput 续开请求体（POST /agent/sessions/resume）：folder 是可续
// 开条目归属的本地目录（票 19，来自扫描结果）——源对话没有 Hermes 行时服务
// 端用它补 cwd，有行的对话该字段被忽略。mode 显式指定续开模式；缺省按旧
// fork 布尔回退归一（fork=true 分叉 / false 原地接管）。
export interface AgentResumeInput {
  agent_id: string
  session_id: string
  fork?: boolean
  folder?: string
  mode?: AgentResumeMode
  // 票 58：取值可选；缺省沿用目标行已有取值（既有行）或空（新行）。
  model?: string
  effort?: string
  auth?: CommandAuthBody
}

// resumeAgentSession 续开一个可续开会话：默认分叉（服务端下发 session.resume
// 带 --fork-session）；mode='takeover' 原地接管（单线）。回应带实际会话行
// ID（分叉后是新 ID），前端按它跳转。
export function resumeAgentSession(input: AgentResumeInput): Promise<AgentSessionCreated> {
  return request({
    method: 'POST',
    path: '/agent/sessions/resume',
    body: input,
    schema: agentSessionCreatedSchema,
  }).then((r) => r.data)
}

// stopAllAgentSessions 停止全部远程对话（票 23）：服务端给当前用户名下
// 全部活跃远程对话下发停止（在线的才计入）；回应 stopped 是已送达条数。
// 安全操作：服务端不限流，随时可达。
export function stopAllAgentSessions(): Promise<{ stopped: number }> {
  return request({
    method: 'POST',
    path: '/agent/sessions/stop-all',
    schema: z.object({ stopped: z.number() }),
  }).then((r) => r.data)
}

// —— 提醒（api.md 第 7 节，票 13 落地） ——

export function listNotices(page: number, limit: number): Promise<NoticeItem[]> {
  return request({
    method: 'GET',
    path: `/notices?page=${page}&limit=${limit}`,
    schema: noticesListSchema,
  }).then((r) => r.data.items)
}

// getNotice 取单条提醒详情（票 01）：条目与列表同形，正文已解密。
export function getNotice(id: string): Promise<NoticeItem> {
  return request({ method: 'GET', path: `/notices/${id}`, schema: noticeItemSchema }).then((r) => r.data)
}

export function markNoticeRead(id: string): Promise<void> {
  return request({ method: 'POST', path: `/notices/${id}/read`, schema: voidSchema }).then(() => undefined)
}

// endNoticeHold 结束一次值守挂起（ADR-0011）：挂起中的 Stop 立即放行，
// Claude 结束本轮；只对一轮工作结束的提醒有效。
export function endNoticeHold(id: string): Promise<void> {
  return request({ method: 'POST', path: `/notices/${id}/end`, schema: voidSchema }).then(() => undefined)
}

// —— 设置与浏览器推送（api.md 第 10 节，票 13 落地） ——

export function getSettings(): Promise<UserSettings> {
  return request({ method: 'GET', path: '/settings', schema: userSettingsSchema }).then((r) => r.data)
}

export function patchSettings(update: SettingsUpdate): Promise<UserSettings> {
  return request({ method: 'PATCH', path: '/settings', body: update, schema: userSettingsSchema }).then((r) => r.data)
}

// getVapidKey 取 VAPID 公钥；服务端未配置推送时返回 null（前端据此
// 降级隐藏登记入口，不报错——api.md 第 10 节的 404 语义）。
export function getVapidKey(): Promise<string | null> {
  return request({ method: 'GET', path: '/push/vapid-key', schema: vapidKeySchema })
    .then((r) => r.data.public_key)
    .catch((err: unknown) => {
      if (err instanceof ApiError && err.status === 404) return null
      throw err
    })
}

export interface PushSubscribeInput {
  endpoint: string
  keys: { p256dh: string; auth: string }
}

export function subscribePush(input: PushSubscribeInput): Promise<void> {
  return request({
    method: 'POST',
    path: '/push/subscriptions',
    body: input,
    schema: z.object({}).passthrough(),
  }).then(() => undefined)
}

export function deletePushSubscription(endpoint: string): Promise<void> {
  return request({
    method: 'DELETE',
    path: '/push/subscriptions',
    body: { endpoint },
    schema: voidSchema,
  }).then(() => undefined)
}

// —— 管理员（api.md 第 11 节，票 14）。普通用户 403，由调用方按
// role 渲染入口；接口错误统一走 ApiError。 ——

export interface AdminUsersQuery {
  q?: string
  status?: string
  page?: number
  limit?: number
}

export function listAdminUsers(query: AdminUsersQuery = {}): Promise<{ items: AdminUser[]; total?: number }> {
  const params = new URLSearchParams()
  if (query.q) params.set('q', query.q)
  if (query.status) params.set('status', query.status)
  if (query.page) params.set('page', String(query.page))
  if (query.limit) params.set('limit', String(query.limit))
  const qs = params.toString()
  return request({
    method: 'GET',
    path: `/admin/users${qs === '' ? '' : `?${qs}`}`,
    schema: adminUsersListSchema,
  }).then((r) => ({ items: r.data.items, total: r.meta?.total }))
}

export function setAdminUserStatus(id: string, status: 'active' | 'disabled'): Promise<AdminUser> {
  return request({
    method: 'PATCH',
    path: `/admin/users/${id}`,
    body: { status },
    schema: adminUserSchema,
  }).then((r) => r.data)
}

export function sendResetEmail(id: string): Promise<void> {
  return request({ method: 'POST', path: `/admin/users/${id}/reset-email`, schema: voidSchema }).then(
    () => undefined,
  )
}

export interface AdminQuotaPatch {
  max_tokens?: number | null
  max_holds?: number | null
}

export function patchAdminUserQuota(id: string, patch: AdminQuotaPatch): Promise<AdminUser> {
  return request({
    method: 'PATCH',
    path: `/admin/users/${id}/quota`,
    body: patch,
    schema: adminUserSchema,
  }).then((r) => r.data)
}

export function getAdminSettings(): Promise<AdminSettings> {
  return request({ method: 'GET', path: '/admin/settings', schema: adminSettingsSchema }).then((r) => r.data)
}

export function patchAdminSettings(registrationMode: 'open' | 'closed'): Promise<AdminSettings> {
  return request({
    method: 'PATCH',
    path: '/admin/settings',
    body: { registration_mode: registrationMode },
    schema: adminSettingsSchema,
  }).then((r) => r.data)
}

export function listAdminAudit(page = 1, limit = 20, action = ''): Promise<{ items: AuditItem[]; total?: number }> {
  const actionPart = action === '' ? '' : `&action=${encodeURIComponent(action)}`
  return request({
    method: 'GET',
    path: `/admin/audit?page=${page}&limit=${limit}${actionPart}`,
    schema: auditListSchema,
  }).then((r) => ({ items: r.data.items, total: r.meta?.total }))
}

export function getAdminStats(): Promise<AdminStats> {
  return request({ method: 'GET', path: '/admin/stats', schema: adminStatsSchema }).then((r) => r.data)
}

// —— 设备配对（remote-agent 票 24，security-design §5 B 层）——
// 服务器只转发：配对码不上传（请求体只有设备名、客户端公钥与证明），验
// 证明、写设备清单、发设备上报全在代理本机；设备清单只读，撤销只能在本机。

// AgentPairInput 是配对请求体：三个字段都由网页在本地用配对串里的配对码
// 算出（client_proof），配对码本身不进请求。
export interface AgentPairInput {
  device_name: string
  client_pubkey: string
  client_proof: string
}

// AgentPairResult 是服务器回执：网页核对 sha256(proxy_pubkey) 与配对串里的
// 指纹一致、再验证 proxy_proof，两项都过才保存配对。
export interface AgentPairResult {
  device_id: string
  proxy_pubkey: string
  proxy_proof: string
}

// pairAgentProxy 把浏览器配对到一台在线助手（票 24）；证明不正确/无有效
// 配对码/已锁定都由服务端 409 带可读文案。
export function pairAgentProxy(agentID: string, body: AgentPairInput): Promise<AgentPairResult> {
  return request({
    method: 'POST',
    path: `/agent/proxies/${agentID}/pair`,
    body,
    schema: z.object({ device_id: z.string(), proxy_pubkey: z.string(), proxy_proof: z.string() }),
  }).then((r) => r.data)
}

// listAgentProxyDevices 拉某助手本机登记的已配对设备（只读展示）。
export function listAgentProxyDevices(agentID: string): Promise<PairedDevice[]> {
  return request({
    method: 'GET',
    path: `/agent/proxies/${agentID}/devices`,
    schema: z.array(pairedDeviceSchema),
  }).then((r) => r.data)
}
