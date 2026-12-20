// 票 65（spec 决策 74/79）：看进展——请远程助手只读跟随电脑上的一条对话。
// 与续开不同：不经 session.resume，不起进程、不占并发名额；门槛只要邮箱
// 安全验证，不带配对设备签名。两种定位二选一：本机对话的行 ID，或可续开
// 列表里电脑条目的会话键 + 目录。
import { z } from 'zod'
import { request } from '@/api/client'

// agentFollowRequestSchema 请求体形态（规划 §1.1）：二选一，两者都给或都
// 不给由服务器回 400，客户端 schema 也提前收口。
export const agentFollowRequestSchema = z.union([
  z.strictObject({ agent_id: z.string().min(1), local_session_id: z.string().min(1) }),
  z.strictObject({ agent_id: z.string().min(1), session_key: z.string().min(1), cwd: z.string().min(1) }),
])

// agentFollowResultSchema 200 回应：跟随行 ID 与远程助手是否在线；离线时
// 行已建、帧未发（恢复在线后由连接时的跟随同步自动补齐）。
export const agentFollowResultSchema = z.object({
  follow_session_id: z.string(),
  online: z.boolean().default(false),
})

export type AgentFollowInput = z.infer<typeof agentFollowRequestSchema>
export type AgentFollowResult = z.infer<typeof agentFollowResultSchema>

// followLocalSession 发起只读跟随：同一目标重复调用幂等（回同一跟随行
// ID）；在线时每次重发 session.follow。错误原样抛 ApiError（400/404/
// 409 agent_offline / 409 conflict / 403/429 邮箱安全验证）。
export function followLocalSession(input: AgentFollowInput): Promise<AgentFollowResult> {
  return request({
    method: 'POST',
    path: '/agent/sessions/follow',
    body: input,
    schema: agentFollowResultSchema,
  }).then((r) => r.data)
}