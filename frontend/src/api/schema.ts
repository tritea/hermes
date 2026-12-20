// 响应包络与各资源视图的 Zod schema（tech-doc 第 5 节）：所有外部数据先过
// schema 才交给 store 或页面。类型是 api.md 的封闭词汇，但解析按普通
// 字符串收——服务端新增类型时旧前端只是忽略它，不能让解析失败把
// 长轮询打进退避循环；分发时按已知类型走各自分支。
import { z } from 'zod'
import { conversationSchema } from '@/api/conversationSchema'

export const envelopeSchema = z.object({
  success: z.boolean(),
  data: z.unknown(),
  error: z
    .object({ code: z.string(), message: z.string() })
    .nullable(),
  meta: z.unknown().nullable(),
})

export const streamEventSchema = z.object({
  // seq 对 agent.delta 可缺省（票 07 契约）：流式增量是 bus-only 的易失
  // 信号，不落库、不占事件 seq 序列、游标不推进——服务端透传条目没有
  // seq，前端也不做 seq 去重（终稿由 agent.message 权威补全）。
  seq: z.number().optional(),
  type: z.string(),
  ref_id: z.string(),
  payload: z.unknown(),
  created_at: z.iso.datetime(),
})

export const eventsPageSchema = z.object({
  events: z.array(streamEventSchema),
  cursor: z.number(),
})

// 列表分页元信息（api.md 第 1 节）：只取用到的三个字段，其余忽略。
export const pageMetaSchema = z.object({
  total: z.number().optional(),
  page: z.number().optional(),
  limit: z.number().optional(),
})

export type Envelope = z.infer<typeof envelopeSchema>
export type StreamEvent = z.infer<typeof streamEventSchema>
export type EventsPage = z.infer<typeof eventsPageSchema>
export type PageMeta = z.infer<typeof pageMetaSchema>

// 事件类型的封闭词汇（api.md 第 9 节），分发给 store 时用。
export const StreamEventType = {
  RequestCreated: 'request.created',
  RequestUpdated: 'request.updated',
  NoticeCreated: 'notice.created',
  NoticeUpdated: 'notice.updated',
  SessionUpdated: 'session.updated',
  InstructionUpdated: 'instruction.updated',
  // 远程会话的轻量消息信号（remote-agent 票 04，spec 3.5/5）：载荷只有
  // claude_session_id 与 max_seq，不含正文——客户端按 seq 回拉增量。
  AgentMessage: 'agent.message',
  // 流式增量片段（remote-agent 票 08）：text 是增量，事件不落库；终稿仍走
  // agent.message 回拉。载荷 {claude_session_id, stream_id, block_index,
  // text}，前端按 (stream_id||'noid')+':'+block_index 累积成流式气泡。
  AgentDelta: 'agent.delta',
  // 远程助手拒绝的可见结果（remote-agent 票 27）：载荷
  // {claude_session_id, code}。message_rejected 让等待回执的回显转“未送达”，
  // session_rejected 让会话状态收敛“已结束”并提示原因。
  AgentMessageRejected: 'agent.message_rejected',
  AgentSessionRejected: 'agent.session_rejected',
  // 服务端主动结束（remote-agent 票 35）：代理断线时服务器把该接入码名下
  // 未结束的行标 ended 后逐行发布本事件，载荷只有 {claude_session_id}
  // （行 ID，与 session_rejected 同形但无 code——不是拒绝语义，不 toast）。
  // 打开中的工作台据此静默重拉详情与列表，收敛“已结束”。
  AgentSessionEnded: 'agent.session_ended',
} as const

// —— 认证与用户（api.md 第 5 节） ——

export const userSettingsSchema = z.object({
  notify_email: z.boolean(),
  notify_push: z.boolean(),
  notify_hourly_cap: z.number(),
  grace_seconds: z.number(),
  wait_seconds: z.number(),
  followup_seconds: z.number(),
  deny_on_timeout: z.boolean(),
  deny_message: z.string(),
  instruction_ttl_hours: z.number(),
  locale: z.string(),
  // 通知策略（票 P2-03）：旧服务端缺键时按"关闭/默认"收。
  quiet_start: z.string().default(''),
  quiet_end: z.string().default(''),
  quiet_tz: z.string().default('Asia/Shanghai'),
  muted_token_ids: z.array(z.string()).default([]),
  near_timeout_reminder: z.boolean().default(true),
  // 快捷文案模板（票 P2-04）：旧服务端缺键时按空列表收。
  reject_templates: z.array(z.string()).default([]),
  instruction_templates: z.array(z.string()).default([]),
  // 一轮结束提醒的在场阈值（票 14）：旧服务端缺键时按默认 10 分钟收。
  turn_notice_idle_minutes: z.number().default(10),
})

export const userSchema = z.object({
  id: z.string(),
  email: z.string(),
  role: z.string(),
  status: z.string(),
  email_verified: z.boolean(),
  created_at: z.iso.datetime(),
  settings: userSettingsSchema,
})

// 登录/续期/验证后的发行回应：verify-email 不带 expires_in（api.md 第 5 节）。
export const issuedLoginSchema = z.object({
  access_token: z.string(),
  refresh_token: z.string(),
  expires_in: z.number().optional(),
  user: userSchema,
})

// 高危操作邮箱二次验证状态（票 26）：required 表示服务端是否启用守卫；
// unlocked 是当前登录是否已通过验证；时间与 retry_after 用于弹窗里的
// 锁定倒计时（服务端未锁定时都是 null/0）。
export const stepUpStatusSchema = z.object({
  required: z.boolean(),
  unlocked: z.boolean(),
  expires_at: z.string().nullable(),
  locked_until: z.string().nullable(),
  retry_after: z.number(),
})

export type StepUpStatus = z.infer<typeof stepUpStatusSchema>

// 异地登录验证挑战（票 25）：登录返回 403 region_verification_required 时
// meta 里的信息。from_region 为空表示该账号还没有可信地区（首次异地登录）。
export const regionChallengeMetaSchema = z.object({
  challenge_token: z.string(),
  from_region: z.string().default(''),
  to_region: z.string().default(''),
  cooldown_seconds: z.number().default(60),
  expires_in: z.number().default(600),
})

export type RegionChallengeMeta = z.infer<typeof regionChallengeMetaSchema>

// —— 首次初始化（票 01 契约） ——

// SMTP 配置视图：status 只带出配置项，口令永远不回传（configured 表示
// 服务端已有口令）。已初始化时服务端可能整体省略 smtp。
export const setupSmtpViewSchema = z.object({
  configured: z.boolean(),
  host: z.string(),
  port: z.number(),
  username: z.string(),
  from: z.string(),
  encryption: z.string(),
})

export const setupStatusSchema = z.object({
  initialized: z.boolean(),
  registration_mode_default: z.string().optional(),
  // 已初始化时服务端可能省略 smtp，序列化实现也可能给出 null。
  smtp: setupSmtpViewSchema.nullish(),
})

export type SetupSmtpView = z.infer<typeof setupSmtpViewSchema>
export type SetupStatus = z.infer<typeof setupStatusSchema>

// —— 请求与决策（api.md 第 7 节） ——

// kind/status 解析按普通字符串收：封闭词汇之外的值只影响展示分支，
// 不允许让整页解析失败。
// 会话短标识三元组（票 02）：title 是用户自定义的会话标题（空串表示
// 没有）、short_key 取标识末 4 位、sub_agent 标记子代理行；旧服务端
// 缺键按空值收。
export const requestSessionSchema = z.object({
  id: z.string(),
  project_name: z.string(),
  cwd: z.string(),
  state: z.string(),
  title: z.string().default(''),
  short_key: z.string().default(''),
  sub_agent: z.boolean().default(false),
})

export const requestTokenSchema = z.object({
  id: z.string(),
  name: z.string(),
  // purpose 是来源接入码的用途（票 28）：agent=远程助手会话，hooks=本机
  // 上报。旧服务端/旧测试夹具不给该键时为 undefined（不显示“本对话内
  // 不再询问”）。
  purpose: z.string().optional(),
})

// 列表与详情共用的摘要视图；详情在其上追加 risk_flags/content/decision。
// content_available 是历史列表的附加标注（P2-01）：正文超保留期被置空后
// 为 false，页面据此如实标注；旧服务端不给该键时按 undefined 收。
export const requestSummarySchema = z.object({
  id: z.string(),
  kind: z.string(),
  status: z.string(),
  hook_event: z.string().optional(),
  tool_name: z.string(),
  summary: z.string(),
  created_at: z.iso.datetime(),
  session: requestSessionSchema,
  token: requestTokenSchema,
  wait_until: z.iso.datetime().nullable().optional(),
  seconds_left: z.number(),
  content_available: z.boolean().optional(),
  // 票 27：代理本机风险分级（green/yellow/red）与原因；只随 pending 请求
  // 的内存挑战存在，旧服务端/已结束请求缺键。
  agent_risk: z.string().default('').optional(),
  agent_risk_reasons: z.array(z.string()).default([]).optional(),
})

// agent_challenge 是代理随 permission.request 发来的签名挑战（票 24 方向 2）：
// 网页用本地保存的代理公钥验 proxy_sig，失败即禁用批准按钮。
export const agentChallengeSchema = z.object({
  proxy_fp: z.string().default(''),
  risk: z.string().default(''),
  risk_reasons: z.array(z.string()).default([]).optional(),
  tool_use_id: z.string().default(''),
  nonce: z.string().default(''),
  expires_at: z.number().default(0),
  proxy_sig: z.string().default(''),
})

export const requestDetailSchema = requestSummarySchema.extend({
  risk_flags: z.array(z.string()),
  agent_challenge: agentChallengeSchema.nullish(),
  content: z.unknown().nullable().optional(),
  decision: z
    .object({
      type: z.string(),
      via: z.string(),
      message: z.string().optional(),
      answers: z.record(z.string(), z.string()).optional(),
    })
    .nullable()
    .optional(),
  response_status: z.string().optional(),
})

export const requestsListSchema = z.object({
  items: z.array(requestSummarySchema),
})

// 请求统计（api.md 第 7 节 GET /requests/stats，P2-01）。分布是有序
// 分桶数组；turn_count 是 Stop 入口事件数的近似轮次，服务端恒带
// turn_count_approx=true，页面必须如实标注。
export const requestStatBucketSchema = z.object({
  key: z.string(),
  count: z.number(),
})

export const requestStatsSchema = z.object({
  total: z.number(),
  pending: z.number(),
  decided: z.number(),
  by_status: z.record(z.string(), z.number()),
  by_decision_type: z.record(z.string(), z.number()),
  by_decision_via: z.record(z.string(), z.number()),
  avg_wait_seconds: z.number(),
  median_wait_seconds: z.number(),
  wait_samples: z.number(),
  timeout_count: z.number(),
  timeout_rate: z.number(),
  local_handled_count: z.number(),
  local_handled_rate: z.number(),
  risk_count: z.number(),
  risk_rate: z.number(),
  by_token: z.array(requestStatBucketSchema),
  by_project: z.array(requestStatBucketSchema),
  by_tool: z.array(requestStatBucketSchema),
  turn_count: z.number(),
  turn_count_approx: z.boolean(),
})

export type RequestStatBucket = z.infer<typeof requestStatBucketSchema>
export type RequestStats = z.infer<typeof requestStatsSchema>

export const decisionResultSchema = z.object({
  status: z.string(),
  response_status: z.string(),
})

// 提问类正文（api.md 第 7 节 content）：questions 来自 Claude Code 的
// AskUserQuestion 载荷，服务端原样保留 questions 字段。options[].label
// 是提交 answers 时的合法值；description 可选。解析失败时页面退回
// 原样 JSON 展示，不让整页失败。
export const questionOptionSchema = z.object({
  label: z.string(),
  description: z.string().optional(),
})

export const questionItemSchema = z.object({
  question: z.string(),
  options: z.array(questionOptionSchema),
  multiSelect: z.boolean().optional().default(false),
})

export const questionContentSchema = z.object({
  questions: z.array(questionItemSchema).min(1),
})

export const planContentSchema = z.object({
  plan: z.string(),
})

// —— API Token 与 hook 配置（api.md 第 6 节） ——

// 事件接入（ADR-0007）：四个固定的 Hook 事件键，回应里总是齐全。
export const eventKeys = ['permission-request', 'stop', 'user-prompt-submit', 'session-end'] as const
export type EventKey = (typeof eventKeys)[number]

export const eventPolicySchema = z.object({
  'permission-request': z.boolean(),
  stop: z.boolean(),
  'user-prompt-submit': z.boolean(),
  'session-end': z.boolean(),
})
export type EventPolicy = z.infer<typeof eventPolicySchema>

export const tokenItemSchema = z.object({
  id: z.string(),
  name: z.string(),
  public_id: z.string(),
  // 用途封闭词汇（票 01）：hooks 是本机 hook 上报，agent 是远程代理接入。
  // .default 容忍旧缓存载荷缺键，按 hooks 收。
  purpose: z.enum(['hooks', 'agent']).default('hooks'),
  watch_mode: z.boolean(),
  event_policy: eventPolicySchema,
  stop_hold_seconds: z.number(),
  created_at: z.iso.datetime(),
  last_used_at: z.iso.datetime().nullable(),
  revoked_at: z.iso.datetime().nullable(),
})

export const tokenCreatedSchema = z.object({
  id: z.string(),
  name: z.string(),
  token: z.string(),
  created_at: z.iso.datetime(),
})

// TokenPurpose 是创建请求体的用途取值（票 31）：与 tokenItemSchema 的
// purpose 同一封闭词汇，创建页选择器与接口函数共用。
export type TokenPurpose = 'hooks' | 'agent'

export const hookConfigSchema = z.object({
  public_url: z.string(),
  events: z.array(
    z.object({ key: z.string(), label: z.string(), required: z.boolean() }),
  ),
  hooks: z.record(
    z.string(),
    z.array(
      z.object({
        hooks: z.array(
          z.object({
            type: z.string(),
            url: z.string(),
            headers: z.record(z.string(), z.string()),
            timeout: z.number(),
          }),
        ),
      }),
    ),
  ),
  timeouts: z.record(z.string(), z.number()),
  // extras 说明两个附加提醒事件的边界（只提醒、不决策，票 P2-02）。
  instructions: z.object({ user: z.string(), project: z.string(), extras: z.string() }),
})

// —— 指令（api.md 第 8 节，InstructionView 形态） ——

export const instructionSchema = z.object({
  id: z.string(),
  body: z.string(),
  status: z.string(),
  created_via: z.string(),
  // 送达时机（ADR-0008）：旧服务端缺键时按默认"下一轮结束"收。
  on_stop: z.boolean().default(true),
  on_prompt: z.boolean().default(false),
  created_at: z.iso.datetime(),
  delivered_at: z.iso.datetime().nullable(),
  delivered_via: z.string(),
})

// —— 插话详情块（票 67，api.md 第 8 节 InterjectView 形态）——

// interjectSchema 是会话详情里的插话块：enabled=true 表示页面行能插话
// （只读形态且同会话键解析出了 hook 上报的本机行）；enabled=false 表示
// 这台电脑还没装 hook（local_session_id/state 为 null）。state 是本机行
// 校正后的状态；hold_until 只在值守挂起未到期时给；hold_notice_id 是
// “结束等待”用的那条挂起提醒。旧服务端缺键按 null 收（解析不失败）。
export const interjectSchema = z.object({
  enabled: z.boolean(),
  local_session_id: z.string().nullable(),
  state: z.string().nullable(),
  hold_until: z.string().nullable(),
  hold_notice_id: z.string().nullable(),
})

// —— 会话（api.md 第 8 节，票 14 定稿）——

export const sessionSummarySchema = z.object({
  id: z.string(),
  project_name: z.string().optional(),
  // 用户自定义的会话标题（票 P2-02）：空串表示没有，展示回退项目名。
  title: z.string().optional(),
  cwd: z.string().optional(),
  state: z.string().optional(),
  // 远程对话当前使用的模型与推理强度（票 58）：model 是 --model 原样值或
  // default/空；effort 是 low|medium|high|max 或空（不指定）。旧服务端缺键
  // 按空串收——签名载荷随之不带该键，与今天的字节一致。
  model: z.string().optional(),
  effort: z.string().default('').optional(),
  token_name: z.string().optional(),
  last_event_at: z.string().nullable().optional(),
  created_at: z.string().optional(),
  // 短标识三元组（票 02）：display_name 是标题优先的展示名（后端恒带），
  // short_key 取标识末 4 位，sub_agent 标记子代理行。旧服务端缺键按
  // 空值收，解析不失败。
  display_name: z.string(),
  short_key: z.string().default(''),
  sub_agent: z.boolean().default(false),
  // 待处理请求计数（票 06，spec 4.4）：该会话仍处 pending 的请求行数，
  // 列表用它显示“N 条待处理”、只在大于 0 时显示。default 在内层：旧服务端
  // 缺键时解析结果仍是 0（不是 undefined），解析不失败；外层 optional 只
  // 放宽静态类型，存量手写 fixture 才能省略这个键。
  pending_requests: z.number().default(0).optional(),
  // 会话来源（remote-agent 票 04）：agent = 远程代理托管的会话，列表用它
  // 做“远程”标记（票 15 起对话工作台不再按来源 gate，来源只决定 composer
  // 形态）。default 在内层 + optional 在外层（与 pending_requests 同一模
  // 式）：旧服务端缺键解析成 'hook'，存量手写 fixture 才能省略这个键。
  source: z.enum(['hook', 'agent']).default('hook').optional(),
  // claude 会话键（票 15，spec 决策 21）：工作台对 hook 会话的分叉续开按
  // 它调 POST /agent/sessions/resume（服务端按会话键反查源行，ADR-0014）。
  // 旧服务端缺键按空串收——分叉卡在缺键时禁用，不出坏请求。
  session_key: z.string().default('').optional(),
})

// 会话详情：列表条目加排队指令数与首见/结束时间点（api.md 第 8 节）。
export const sessionDetailSchema = sessionSummarySchema.extend({
  queued_instructions: z.number(),
  first_seen_at: z.string().optional(),
  ended_at: z.string().nullable().optional(),
  // 票 65：只读跟随行（view_only=true，电脑条目或本机行看进展建的行）与
  // 关联的跟随行 ID（仅本机行：其跟随行 ID；没有则 null）。旧服务端缺键按
  // false / null 收，存量手写 fixture 才能省略。
  view_only: z.boolean().default(false).optional(),
  follow_session_id: z.string().nullable().default(null).optional(),
  // 票 67：插话块（只读形态才有值；非只读的代理行服务端回 null，旧服务端
  // 缺键同样按 null 收——没有输入框的既有行为不变）。
  interject: interjectSchema.nullable().default(null).optional(),
  // 票 68：统一对话块（§2.3；老服务端缺键/无归属助手按 null 收，存量
  // fixture 不补也能通过）。
  conversation: conversationSchema.nullable().default(null).optional(),
})

export const sessionsListSchema = z.object({
  items: z.array(sessionSummarySchema),
})

// 事件时间线条目：只含元数据（api.md 第 8 节）——事件名、处理结果、
// HTTP 状态、延迟与请求 ID，不含载荷内容。
export const sessionEventSchema = z.object({
  id: z.string(),
  event: z.string(),
  outcome: z.string(),
  http_status: z.number(),
  latency_ms: z.number(),
  request_id: z.string(),
  created_at: z.string(),
})

export const sessionEventsListSchema = z.object({
  items: z.array(sessionEventSchema),
})

// —— 远程会话消息（remote-agent 票 04，spec 3.5）——

// agent_messages 行（spec 3 决策 4：文本记录级加密在服务端，前端拿到的是
// 已解密正文）。role 与 content_type 是封闭词汇（role ∈ user/assistant/
// system；content_type ∈ text，image 预留），但解析按普通字符串收——
// schema.ts 头注的同一约定：服务端新增取值时旧前端把该条消息降级成占位
// 卡即可，不能让解析失败把整个消息流拉取打挂。
export const agentMessageSchema = z.object({
  seq: z.number(),
  // 票 56：消息行 ID（36 位 uuid，api.md 第 6 节的回应键）——实时图片按
  // message_id 定位取图（ADR-0015）。旧服务端缺键时可选：消息流不因缺
  // id 失败，取图侧对缺 id 的消息另有兜底定位（api/images）。
  id: z.string().optional(),
  role: z.string(),
  content_type: z.string(),
  text: z.string(),
  created_at: z.string(),
  // 票 33：消息来源标注（封闭词汇只增不改；空=实时会话流，
  // local_window=本机旧窗口写入、由代理监视补传的消息，渲染“本机窗口”
  // 徽标）。旧服务端不回该键时缺省空串，存量解析不受影响。
  origin: z.string().default('').optional(),
})

// GET /sessions/{id}/messages 的一页：after=本地最大 seq 增量拉，页大小
// 契约 limit=100；has_more=true 时调用方循环续拉。
export const messagesPageSchema = z.object({
  messages: z.array(agentMessageSchema),
  has_more: z.boolean(),
})

// —— 远程代理面板（remote-agent 票 05，spec 3.11）——
// 后端端点由后续票实现（契约见 endpoints.ts 注释）；字段缺省容错沿用
// “default 内层 + optional 外层”模式：旧服务端缺键解析成缺省值，存量
// 手写 fixture 才能省略这些键。

// 可选模型清单的一项（票 58，计划 §2.3）：id 是 --model 的原样值，label
// 是展示名（助手按本机配置解析的真实模型名；解析不到时回退 id）。
export const offeredModelSchema = z.object({
  id: z.string(),
  label: z.string().default(''),
})

// 代理行（GET /agent/proxies）：一条 purpose=agent 的接入 + 代理连接
// 上报的白名单与运行状态。name 是代理展示名（token public_id）。
export const agentProxySchema = z.object({
  agent_id: z.string(),
  name: z.string().default('').optional(),
  online: z.boolean().default(false).optional(),
  folders: z.array(z.string()).default([]).optional(),
  running_sessions: z.number().default(0).optional(),
  // 票 24：代理上报的本机指纹与签名门禁档位（网页据此提示配对/禁用发送）。
  proxy_fp: z.string().default('').optional(),
  require_signed: z.string().default('').optional(),
  // 票 27：本机急停状态（网页助手卡片显示“已暂停”、对话禁用发送）。
  paused: z.boolean().default(false).optional(),
  // 票 58：该助手能用的模型与推理强度（顺序即展示顺序），以及新对话的
  // 缺省取值。旧服务端/老助手没有这些键：清单按空收，网页不出下拉/芯片。
  models: z.array(offeredModelSchema).default([]).optional(),
  efforts: z.array(z.string()).default([]).optional(),
  default_model: z.string().default('').optional(),
  default_effort: z.string().default('').optional(),
})

// 可续开条目（GET /agent/resumable）：代理对白名单目录下本地 transcripts
// 的扫描结果（ADR-0014）。interactive=true 表示本地交互会话——续开将
// --fork-session 分叉出新会话 ID，列表里与原会话并存。folder 是归属子目录
// （票 13，spec 决策 18）：子树扫描后每条 transcript 有自己的归属目录，
// 前端按它标归属；旧服务端缺键按空串收。
export const resumableSessionSchema = z.object({
  session_id: z.string(),
  display_name: z.string().default('').optional(),
  summary: z.string().default('').optional(),
  created_at: z.string().default('').optional(),
  interactive: z.boolean().default(false).optional(),
  folder: z.string().default('').optional(),
  // 票 68（§2.2）：该会话键对应对话的规范行 ID；null = 只在电脑上。
  conversation_id: z.string().nullable().default(null).optional(),
})

// 新建/续开的回应（POST /agent/sessions、POST /agent/sessions/resume）：
// 只带会话行 ID；代理创建的会话原地续开时与请求的 session_id 相同，
// 分叉续开时是新会话 ID，前端一律以回应为准做跳转。
export const agentSessionCreatedSchema = z.object({
  claude_session_id: z.string(),
})

// 白名单根下的直属子目录（GET /agent/dirs，票 12）：path 是完整路径，
// 前端选它当新建会话的 folder（白名单根放行其子树，spec 决策 17）。
export const agentDirSchema = z.object({
  name: z.string(),
  path: z.string(),
})

// —— 票 45：聊天式侧栏的分页与文件夹索引（票 43 契约）——
// 文件夹索引（GET /agent/folders?agent_id=）：有对话记录的目录与会话数，
// 按路径排序；轻量索引，文件夹展开才取该目录自身的会话。
export const agentFolderSchema = z.object({
  folder: z.string(),
  count: z.number().default(0),
})

// 分页回应（票 43）：可续开会话与子目录列举都改成对象形状
// {items, total, offset, limit}；不带分页参数的旧调用仍拿数组（给未刷新
// 的旧前端），新前端一律带分页参数、只按对象解析。
export const resumablePageSchema = z.object({
  items: z.array(resumableSessionSchema),
  total: z.number().default(0),
  offset: z.number().default(0),
  limit: z.number().default(0),
  // 票 68（§2.2）：stale=代理离线、回的是最后一次扫描快照；scanned_at 是
  // 那次扫描时刻。旧服务端缺键按 false / 空串收。
  stale: z.boolean().default(false).optional(),
  scanned_at: z.string().default('').optional(),
})

export const agentDirPageSchema = z.object({
  items: z.array(agentDirSchema),
  total: z.number().default(0),
  offset: z.number().default(0),
  limit: z.number().default(0),
})

// —— 管理员（api.md 第 11 节，票 14） ——

export const adminUserSchema = z.object({
  id: z.string(),
  email: z.string(),
  role: z.string(),
  status: z.string(),
  created_at: z.string(),
  last_login_at: z.string().nullable(),
  max_tokens: z.number().nullable().optional(),
  max_holds: z.number().nullable().optional(),
})

export const adminUsersListSchema = z.object({
  items: z.array(adminUserSchema),
})

export const adminSettingsSchema = z.object({
  registration_mode: z.string(),
})

export const adminStatsSchema = z.object({
  users: z.number(),
  requests: z.number(),
  pending_holds: z.number(),
})

// 审计条目只有元数据（ADR-0005）：动作、目标、IP 与时间，不含 meta。
export const auditItemSchema = z.object({
  action: z.string(),
  target_type: z.string(),
  target_id: z.string(),
  ip: z.string(),
  created_at: z.string(),
})

export const auditListSchema = z.object({
  items: z.array(auditItemSchema),
})

// —— 提醒（api.md 第 9 节 notice.created 的载荷） ——

// 提醒携带的会话摘要块（票 03，spec 4.5）：与 REST 条目的 session 块、
// notice.created 载荷同形。exists=false 表示会话行已被到期清理（块里
// 只带 id）；块内字段缺键按空值收。
export const noticeSessionSchema = z.object({
  id: z.string(),
  display_name: z.string().default(''),
  short_key: z.string().default(''),
  sub_agent: z.boolean().default(false),
  exists: z.boolean().default(false),
})

export type NoticeSession = z.infer<typeof noticeSessionSchema>

// 载荷形态由票 11/13 落地，这里按“提醒的摘要视图”宽松收：能拿到标题就
// 展示标题，其余字段存在才渲染。TODO(11/13)：形态定稿后收紧此 schema。
// session 块可选（票 03）：旧载荷没有该键时容忍，按 undefined 收。
// read_at 可选（票 08）：notice.created 不带该键，notice.updated 按需带。
export const noticePayloadSchema = z.object({
  id: z.string().optional(),
  kind: z.string().optional(),
  title: z.string().optional(),
  body: z.string().optional(),
  session_id: z.string().optional(),
  session: noticeSessionSchema.optional(),
  read_at: z.string().nullable().optional(),
  // 值守挂起因超时结束时非空（ADR-0007、票 02）；旧载荷缺键按空收。
  hold_ended_at: z.string().nullable().optional(),
  created_at: z.string().optional(),
})

export type User = z.infer<typeof userSchema>
export type UserSettings = z.infer<typeof userSettingsSchema>
export type IssuedLogin = z.infer<typeof issuedLoginSchema>
export type RequestSummary = z.infer<typeof requestSummarySchema>
export type RequestDetail = z.infer<typeof requestDetailSchema>
export type DecisionResult = z.infer<typeof decisionResultSchema>
export type QuestionContent = z.infer<typeof questionContentSchema>
export type QuestionItem = z.infer<typeof questionItemSchema>
export type QuestionOption = z.infer<typeof questionOptionSchema>
export type PlanContent = z.infer<typeof planContentSchema>
export type TokenItem = z.infer<typeof tokenItemSchema>
export type TokenCreated = z.infer<typeof tokenCreatedSchema>

// TokenPolicy 是前端编辑用的可写策略视图；PATCH 时只带改动的字段。
export interface TokenPolicy {
  watch_mode: boolean
  event_policy: EventPolicy
  stop_hold_seconds: number
}
export type TokenPolicyPatch = Partial<TokenPolicy>

// defaultTokenPolicy 与创建接口的缺省一致（ADR-0007）：值守关闭、全部
// 事件接入、挂起 60 秒。
export function defaultTokenPolicy(): TokenPolicy {
  return {
    watch_mode: false,
    event_policy: {
      'permission-request': true,
      stop: true,
      'user-prompt-submit': true,
      'session-end': true,
    },
    stop_hold_seconds: 300,
  }
}

// tokenPolicyOf 从列表条目取出可编辑副本，避免编辑面板直接改 store 行。
export function tokenPolicyOf(item: TokenItem): TokenPolicy {
  return {
    watch_mode: item.watch_mode,
    event_policy: { ...item.event_policy },
    stop_hold_seconds: item.stop_hold_seconds,
  }
}
export type HookConfig = z.infer<typeof hookConfigSchema>
export type Instruction = z.infer<typeof instructionSchema>
export type InterjectGate = z.infer<typeof interjectSchema>
export type SessionSummary = z.infer<typeof sessionSummarySchema>
export type SessionDetail = z.infer<typeof sessionDetailSchema>
export type SessionEvent = z.infer<typeof sessionEventSchema>
export type AgentMessage = z.infer<typeof agentMessageSchema>
export type MessagesPage = z.infer<typeof messagesPageSchema>
export const pairedDeviceSchema = z.object({
  device_id: z.string(),
  name: z.string().default(''),
  created_at: z.string().default(''),
  last_used_at: z.string().default('').optional(),
})
export type PairedDevice = z.infer<typeof pairedDeviceSchema>
export type AgentChallenge = z.infer<typeof agentChallengeSchema>
export type OfferedModel = z.infer<typeof offeredModelSchema>
export type AgentProxy = z.infer<typeof agentProxySchema>
export type ResumableSession = z.infer<typeof resumableSessionSchema>
export type AgentSessionCreated = z.infer<typeof agentSessionCreatedSchema>
export type AgentDir = z.infer<typeof agentDirSchema>
export type AgentFolder = z.infer<typeof agentFolderSchema>
export type ResumablePage = z.infer<typeof resumablePageSchema>
export type AgentDirPage = z.infer<typeof agentDirPageSchema>
export type AdminUser = z.infer<typeof adminUserSchema>
export type AdminSettings = z.infer<typeof adminSettingsSchema>
export type AdminStats = z.infer<typeof adminStatsSchema>
export type AuditItem = z.infer<typeof auditItemSchema>
export type NoticePayload = z.infer<typeof noticePayloadSchema>

// —— 提醒列表（api.md 第 7 节 GET /notices，票 13 落地） ——

// REST 列表条目：body 是解密后的正文（到期清理置空后为空串）。
// session 块可选（票 03）：旧服务端没有该键时容忍，按 undefined 收。
export const noticeItemSchema = z.object({
  id: z.string(),
  kind: z.string(),
  title: z.string(),
  body: z.string(),
  read_at: z.string().nullable(),
  created_at: z.string(),
  session_id: z.string(),
  session: noticeSessionSchema.optional(),
  // 非空表示这次值守挂起因超时结束（“等待已结束”）；旧响应缺键按空收。
  hold_ended_at: z.string().nullable().optional(),
})

export const noticesListSchema = z.object({
  items: z.array(noticeItemSchema),
})

export type NoticeItem = z.infer<typeof noticeItemSchema>

// —— 设置与浏览器推送（api.md 第 10 节，票 13 落地） ——

// PATCH /settings 的请求体：指针语义在 API 里是“给不给键”，这里用
// Partial 即可——只带要改的键。
export type SettingsUpdate = Partial<Omit<UserSettings, never>>

export const vapidKeySchema = z.object({
  public_key: z.string(),
})

export type VapidKey = z.infer<typeof vapidKeySchema>

