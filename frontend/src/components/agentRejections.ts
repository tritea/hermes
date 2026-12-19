// 远程助手拒绝的白话原因（remote-agent 票 27）：服务端只发封闭词汇里的
// code，文案全部在这里按 i18n 键取（中文/英文各一份）。未知 code 归入
// internal 兜底——用户至少知道“电脑上出了点问题”，而不是继续假等。

// AGENT_REJECTION_CODES 与服务端 services/agentserver/reject.go 的封闭词汇
// 一一对应（只增不改）。新增 code 时同时补 i18n 的 sessions.chatReject_*。
export const AGENT_REJECTION_CODES = [
  'pairing_required',
  'invalid_signature',
  'invalid_approval',
  'agent_paused',
  'mode_off',
  'rate_limited',
  'session_limit',
  'folder_not_allowed',
  'session_active_locally',
  'unknown_session',
  'spawn_failed',
  // 票 58：模型/推理强度不在这台电脑现在的清单里（改配置后行上的旧值
  // 经自动续开到达用户）。
  'model_not_allowed',
  'internal',
] as const

export type AgentRejectionCode = (typeof AGENT_REJECTION_CODES)[number]

const KNOWN_CODES: ReadonlySet<string> = new Set(AGENT_REJECTION_CODES)

// AgentRejection 是一条拒绝事件的可信载荷（session 行 ID + 原因码）。
export interface AgentRejection {
  sessionID: string
  code: string
}

// rejectionOf 宽松解析一条 agent.message_rejected / agent.session_rejected
// 的载荷：键缺失/类型不对返回 null；未知 code 收敛到 internal。
export function rejectionOf(payload: unknown): AgentRejection | null {
  if (payload === null || typeof payload !== 'object') return null
  const record = payload as Record<string, unknown>
  const sessionID = record.claude_session_id
  if (typeof sessionID !== 'string' || sessionID === '') return null
  const rawCode = typeof record.code === 'string' ? record.code : ''
  return { sessionID, code: KNOWN_CODES.has(rawCode) ? rawCode : 'internal' }
}

// rejectionReasonKey 把原因码映射成 i18n 键：未知码走 internal 兜底。
export function rejectionReasonKey(code: string): string {
  return KNOWN_CODES.has(code) ? `sessions.chatReject_${code}` : 'sessions.chatReject_internal'
}