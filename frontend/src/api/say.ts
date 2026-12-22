// 票 73 统一发话端点（计划 §2.1/§2.6）：POST /agent/conversations/{id}/say。
// 服务器按对话的“谁在驱动”选路（web_direct / web_resume / inbox / queued，
// 封闭词汇以 Go model/say.go 为准），回应 {route, instruction}。
// 请求体带两份设备签名：send_auth 绑 message.send 载荷（cwd/web_session_id/
// text/model/effort），interject_auth 绑 instruction.interject 载荷
// （local_session_id/text）；服务器选路后只把对应一份放进对应帧，另一份忽略。
// 错误原样抛 ApiError（400/403/404/409/429/504，文案由服务端给白话）。
import { request } from '@/api/client'
import { sayResultSchema } from '@/api/conversationSchema'
import type { SayResult } from '@/api/conversationSchema'

// SayAuthBody 与 security/signing.ts 的 CommandAuth 同形（与 agentInterject.ts
// 的 InterjectAuthBody 一致，避免 api 层反向依赖 security 模块）。
export interface SayAuthBody {
  device_id: string
  ts: number
  nonce: string
  sig: string
}

export interface SayInput {
  text: string
  // model/effort 可省略；取值语法同 message.send（空/“默认”不带键）。
  model?: string
  effort?: string
  // local_session_id 是本机行 ID（conversation.local_session_id）；没有本机行
  // 则不带。服务器在指令路径校验它与解析出的本机行一致。
  local_session_id?: string
  // send_auth 是已配对设备的 message.send 签名信封（有网页行时带）。
  send_auth?: SayAuthBody
  // interject_auth 是已配对设备的 instruction.interject 签名信封（有本机行时带）。
  interject_auth?: SayAuthBody
}

// sayConversation 发一句话给一条对话（{id} 是任一成员行 ID，规范行 ID 优先）。
export function sayConversation(id: string, input: SayInput): Promise<SayResult> {
  return request({
    method: 'POST',
    path: `/agent/conversations/${id}/say`,
    body: input,
    schema: sayResultSchema,
  }).then((r) => r.data)
}
