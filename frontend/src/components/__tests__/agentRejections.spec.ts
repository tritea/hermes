// 票 27：远程助手拒绝原因的白话映射（封闭词汇 + internal 兜底）。
import { describe, expect, it } from 'vitest'
import { AGENT_REJECTION_CODES, rejectionOf, rejectionReasonKey } from '@/components/agentRejections'

describe('agentRejections（票 27）', () => {
  it('解析合法载荷', () => {
    expect(rejectionOf({ claude_session_id: 'row-1', code: 'agent_paused' })).toEqual({
      sessionID: 'row-1',
      code: 'agent_paused',
    })
  })

  it('缺键/类型不对返回 null（坏载荷不触发 UI）', () => {
    expect(rejectionOf(null)).toBeNull()
    expect(rejectionOf({ code: 'agent_paused' })).toBeNull()
    expect(rejectionOf({ claude_session_id: 42, code: 'agent_paused' })).toBeNull()
  })

  it('未知 code 收敛到 internal', () => {
    expect(rejectionOf({ claude_session_id: 'row-1', code: 'send_failed' })).toEqual({
      sessionID: 'row-1',
      code: 'internal',
    })
  })

  it('每个封闭词汇都有 i18n 键', () => {
    for (const code of AGENT_REJECTION_CODES) {
      expect(rejectionReasonKey(code)).toBe(`sessions.chatReject_${code}`)
    }
    expect(rejectionReasonKey('not_a_code')).toBe('sessions.chatReject_internal')
  })
})