// 插话（票 67，ADR-0018；票 70 起为唯一入口）：给对话留一句话，创建一条
// “下一轮结束”送达的指令。网页与脚本给电脑上的对话留话的唯一入口：门禁与
// 发消息同一道——配对设备签名经电脑上的远程助手本机验签（服务器先发一帧
// instruction.interject，代理过入口门后才回执，服务器此时才入队）。
// session_id 是页面上的行 ID（本机行或只读跟随行都行，服务器按会话键解析
// 本机行）；agent_id 与“看进展”同一个选法（pickFollowAgent）。
import { z } from 'zod'
import { request } from '@/api/client'
import { instructionSchema } from '@/api/schema'
import type { Instruction } from '@/api/schema'

// CommandAuthBody 与 security/signing.ts 的 CommandAuth 同形（与 endpoints.ts
// 的同名接口一致，避免 api 层反向依赖 security 模块）。
export interface InterjectAuthBody {
  device_id: string
  ts: number
  nonce: string
  sig: string
}

export interface InterjectInput {
  session_id: string
  agent_id: string
  text: string
  // auth 是已配对设备的指令签名信封：动作 instruction.interject，载荷
  // {session_row_id, text}（键序固定，security/commandPayload.ts 构造）。
  auth?: InterjectAuthBody
}

export const interjectRequestSchema = z.object({
  session_id: z.string().min(1),
  agent_id: z.string().min(1),
  text: z.string().min(1),
  auth: z
    .object({
      device_id: z.string(),
      ts: z.number(),
      nonce: z.string(),
      sig: z.string(),
    })
    .optional(),
})

// 201 回应与指令列表条目同形（InstructionView）。两种形态（票 69 计划 §2.2）：
// 排队——status=queued、on_stop=true、delivered_via=""（票 67 原样，代理没
// 写进收件箱退回时也是它）；已送达——status=delivered、delivered_via="inbox"、
// delivered_at 非空（远程助手把话写进了电脑上的会话收件箱，立即送达）。
// delivered_via 封闭词表：""（未送达）、turn_end（一轮结束带给）、followup
// （挂起中续做）、inbox（立即送达）。退回原因 fallback_reason（hook_only/
// no_inbox/folder/owned/connect_failed/write_failed/timeout/internal）只进
// 服务器审计（帧与审计用，计划 §2.1/§2.2），HTTP 回应不带，网页看不到；
// 退回时网页见到的就是排队形态。
export const interjectResultSchema = instructionSchema

// interject 留一句话：成功返回排队中的指令对象；错误原样抛 ApiError
// （400 validation_failed / 403 pairing_required·invalid_signature·
// step_up_required / 404 not_found / 409 conflict·agent_offline /
// 429 rate_limited / 504 agent_offline——文案由服务端给白话，页面按
// message 直接展示）。
export function interject(input: InterjectInput): Promise<Instruction> {
  return request({
    method: 'POST',
    path: '/agent/sessions/interject',
    body: input,
    schema: interjectResultSchema,
  }).then((r) => r.data)
}
