// 票 68 统一对话的数据结构（规划 §2.1 / §2.3）：一条对话的列表条目、
// “谁在驱动”，以及分页回应。单独成文件是因为 schema.ts 已接近 800 行。
// 驱动状态是封闭词汇，与 Go 的 model.ConversationDriver* 常量同一组字面量
// （以 Go 为准，规划 §2.7）。
import { z } from 'zod'

// conversationDriverSchema 四种驱动状态的封闭词汇：local_running（电脑上
// 在跑）、local_waiting（电脑上挂起等用户回话）、web_running（网页这边在
// 跑）、none（都没在跑）。未知取值拒绝——驱动是服务器算出来的，前端不做
// 降级猜测。
export const conversationDriverSchema = z.enum(['local_running', 'local_waiting', 'web_running', 'none'])
export type ConversationDriver = z.infer<typeof conversationDriverSchema>

// driverViewSchema “谁在驱动”块（列表条目与详情的 conversation 块同形）：
// state 是驱动状态；agent_online 是远程助手是否在线；updated_at 是最近更新
// 时间（列表与详情共用）。
export const driverViewSchema = z.object({
  state: conversationDriverSchema,
  agent_online: z.boolean().default(false),
  updated_at: z.string().default(''),
})
export type DriverView = z.infer<typeof driverViewSchema>

// conversationSchema 一条对话：列表条目（§2.1）带齐全部展示字段；详情的
// conversation 块（§2.3）只带 id/agent_id/web_session_id/local_session_id/
// row_ids/driver。两者共用这一个 schema——列表缺少的详情字段按缺省收，详情
// 缺少的展示字段按缺省收，互不丢键（不可改成 strict）。
export const conversationSchema = z.object({
  id: z.string(),
  session_key: z.string().default(''),
  cwd: z.string().default(''),
  project_name: z.string().default(''),
  title: z.string().default(''),
  display_name: z.string().default(''),
  // 票 72：最近一条用户提问（服务端已去换行、去插话固定前缀、超 120 字截断
  // 加“…”）；空串表示没有。旧服务端缺键按空串收。
  last_prompt: z.string().default(''),
  short_key: z.string().default(''),
  sub_agent: z.boolean().default(false),
  web_session_id: z.string().nullable().default(null),
  local_session_id: z.string().nullable().default(null),
  view_only: z.boolean().default(false),
  // state 沿用会话列表的口径按普通字符串收（向前兼容），不用于判断输入框。
  state: z.string().default('idle'),
  pending_requests: z.number().default(0),
  driver: driverViewSchema,
  created_at: z.string().default(''),
  // 详情块（§2.3）：agent_id 是助手的 public_id（没有归属助手时为 null）；
  // row_ids 是成员行 ID 集合（事件按集合匹配）。
  agent_id: z.string().nullable().default(null),
  row_ids: z.array(z.string()).default([]),
})
export type Conversation = z.infer<typeof conversationSchema>

// conversationPageSchema GET /agent/conversations 的回应：{items,total,page,limit}。
export const conversationPageSchema = z.object({
  items: z.array(conversationSchema),
  total: z.number().default(0),
  page: z.number().default(1),
  limit: z.number().default(50),
})
export type ConversationPage = z.infer<typeof conversationPageSchema>