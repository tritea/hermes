// 票 73 消息级标注的文案键映射（计划 §1.4/§2.5）：route → 文案键、指令状态
// 委托既有 interjectionStatusKey、route 分类。纯函数直连。
import { describe, expect, it } from 'vitest'
import {
  instructionNoteKey,
  isInstructionRoute,
  isWebRoute,
  sayRouteNoteKey,
} from '@/components/chatSayRoute'
import type { SayRoute } from '@/api/conversationSchema'

describe('sayRouteNoteKey（route → 文案键）', () => {
  it('四种 route 各自映射到计划 §2.5 的键', () => {
    expect(sayRouteNoteKey('web_direct')).toBe('chatConversation.route.webDirect')
    expect(sayRouteNoteKey('web_resume')).toBe('chatConversation.route.webResume')
    expect(sayRouteNoteKey('inbox')).toBe('chatInterject.deliveredInbox')
    expect(sayRouteNoteKey('queued')).toBe('chatInterject.queued')
  })

  it('空串与未知 route 不渲染标注（空串）', () => {
    expect(sayRouteNoteKey('')).toBe('')
    expect(sayRouteNoteKey('some_future_route' as SayRoute)).toBe('')
  })
})

describe('instructionNoteKey（指令状态委托既有状态机）', () => {
  it('与 interjectionStatusKey 同一套映射：queued/delivered(inbox/turn_end/followup)/cancelled/expired', () => {
    expect(instructionNoteKey({ status: 'queued', deliveredVia: '' })).toBe('chatInterject.queued')
    expect(instructionNoteKey({ status: 'delivered', deliveredVia: 'inbox' })).toBe('chatInterject.deliveredInbox')
    expect(instructionNoteKey({ status: 'delivered', deliveredVia: 'turn_end' })).toBe('chatInterject.deliveredTurnEnd')
    expect(instructionNoteKey({ status: 'delivered', deliveredVia: 'followup' })).toBe('chatInterject.deliveredFollowup')
    expect(instructionNoteKey({ status: 'cancelled', deliveredVia: '' })).toBe('chatInterject.cancelled')
    expect(instructionNoteKey({ status: 'expired', deliveredVia: '' })).toBe('chatInterject.expired')
  })

  it('未知状态回退排队中文案（与既有状态机一致）', () => {
    expect(instructionNoteKey({ status: 'new_state', deliveredVia: '' })).toBe('chatInterject.queued')
  })
})

describe('route 分类', () => {
  it('isInstructionRoute：inbox/queued 为真，其余为假', () => {
    expect(isInstructionRoute('inbox')).toBe(true)
    expect(isInstructionRoute('queued')).toBe(true)
    expect(isInstructionRoute('web_direct')).toBe(false)
    expect(isInstructionRoute('web_resume')).toBe(false)
    expect(isInstructionRoute('')).toBe(false)
  })

  it('isWebRoute：web_direct/web_resume 为真，其余为假', () => {
    expect(isWebRoute('web_direct')).toBe(true)
    expect(isWebRoute('web_resume')).toBe(true)
    expect(isWebRoute('inbox')).toBe(false)
    expect(isWebRoute('queued')).toBe(false)
    expect(isWebRoute('')).toBe(false)
  })
})
