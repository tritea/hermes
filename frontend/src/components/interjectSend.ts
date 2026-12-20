// 共用发话函数（票 70）：把插话的“找助手 → 签名判定 → 签名 → 发请求”收在
// 一处。对话页、收件箱挂起卡片、提醒详情与会话详情都经它留话，所以签名
// 载荷的 session_row_id 与请求体的 session_id 只有一个来源（入参
// localSessionID），调用方没有机会传两个不同的值（票 67 审查修复 4）。
import { interject } from '@/api/agentInterject'
import type { AgentProxy, Instruction } from '@/api/schema'
import { interjectPayload } from '@/security/commandPayload'
import { commandAuth, proxySigningStateOf } from '@/security/sessionSigning'
import { SIGN_ACTION_INTERJECT } from '@/security/signing'

// InterjectBlockedError 表示助手要求签名但浏览器这侧未配对（或非 HTTPS
// 没有 WebCrypto）：页面据此给配对/HTTPS 提示，不发请求。
export class InterjectBlockedError extends Error {
  constructor(public readonly needsHTTPS: boolean) {
    super(needsHTTPS ? 'interject_needs_https' : 'interject_needs_pairing')
    this.name = 'InterjectBlockedError'
  }
}

export interface SendInterjectionInput {
  // localSessionID 是本机行 ID（详情 interject.local_session_id）：签名
  // 载荷与请求体都用它。
  localSessionID: string
  agentID: string
  proxies: readonly AgentProxy[]
  text: string
}

// sendInterjection 留一句话：blocked 抛 InterjectBlockedError；已配对附
// auth；未配对但助手不要求签名不带 auth。ApiError 原样抛出，文案由调用方
// 按 message 展示。
export async function sendInterjection(input: SendInterjectionInput): Promise<Instruction> {
  const proxy = input.proxies.find((item) => item.agent_id === input.agentID)
  const signing = await proxySigningStateOf(proxy)
  if (signing.blocked) throw new InterjectBlockedError(signing.needsHTTPS)
  const auth = await commandAuth(
    signing,
    SIGN_ACTION_INTERJECT,
    interjectPayload({ session_row_id: input.localSessionID, text: input.text }),
  )
  return interject({
    session_id: input.localSessionID,
    agent_id: input.agentID,
    text: input.text,
    ...(auth !== undefined ? { auth } : {}),
  })
}