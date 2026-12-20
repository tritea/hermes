// 留话说明文案键的纯函数用例（票 70 审查修复 1）：加载中 / 加载失败两类
// 状态，以及没装 hook、选不到助手、离线、就绪各一例；interject 为 null
// 不再当作“没装 hook”。
import { describe, expect, it } from 'vitest'
import type { InterjectGate } from '@/api/schema'
import type { FollowTarget } from '@/components/chatViewModel'
import { holdInterjectNoteKey } from '@/notices/holdInterjectModel'
import type { HoldInterjectNoteInput } from '@/notices/holdInterjectModel'

function gate(overrides: Partial<InterjectGate> = {}): InterjectGate {
  return {
    enabled: true,
    local_session_id: 'row-local-1',
    state: 'running',
    hold_until: null,
    hold_notice_id: null,
    ...overrides,
  }
}

function target(overrides: Partial<FollowTarget> = {}): FollowTarget {
  return { state: 'ready', agentId: 'ag-1', online: true, ...overrides }
}

function input(overrides: Partial<HoldInterjectNoteInput> = {}): HoldInterjectNoteInput {
  return { status: 'ready', interject: gate(), target: target(), ...overrides }
}

describe('holdInterjectNoteKey（票 70）', () => {
  it('加载中 → loading；加载失败 → loadFailed', () => {
    expect(holdInterjectNoteKey(input({ status: 'loading', interject: null }))).toBe('holdInterject.loading')
    expect(holdInterjectNoteKey(input({ status: 'failed', interject: null }))).toBe('holdInterject.loadFailed')
    expect(holdInterjectNoteKey(input({ status: 'failed' }))).toBe('holdInterject.loadFailed')
  })

  it('interject 为 null（详情还没拿到/没有插话块）→ loadFailed，不是 noHook', () => {
    expect(holdInterjectNoteKey(input({ interject: null }))).toBe('holdInterject.loadFailed')
  })

  it('interject.enabled 不是 true（没装 hook）→ noHook；即使助手列表还在加载/失败也不误报', () => {
    expect(holdInterjectNoteKey(input({ interject: gate({ enabled: false }) }))).toBe('chatInterject.noHook')
    expect(holdInterjectNoteKey(input({ status: 'loading', interject: gate({ enabled: false }) }))).toBe(
      'chatInterject.noHook',
    )
    expect(holdInterjectNoteKey(input({ status: 'failed', interject: gate({ enabled: false }) }))).toBe(
      'chatInterject.noHook',
    )
  })

  it('enabled 但选不到远程助手 → noAgent', () => {
    expect(holdInterjectNoteKey(input({ target: target({ state: 'offline', agentId: '', online: false }) }))).toBe(
      'holdInterject.noAgent',
    )
    expect(holdInterjectNoteKey(input({ target: target({ state: 'ambiguous', agentId: '', online: false }) }))).toBe(
      'holdInterject.noAgent',
    )
    expect(
      holdInterjectNoteKey(input({ target: target({ state: 'notAllowed', agentId: '', online: false }) })),
    ).toBe('holdInterject.noAgent')
  })

  it('目标远程助手离线 → noteOffline', () => {
    expect(holdInterjectNoteKey(input({ target: target({ online: false }) }))).toBe('chatInterject.noteOffline')
  })

  it('就绪且在线 → 空串（页面显示各自的默认提示）', () => {
    expect(holdInterjectNoteKey(input())).toBe('')
  })
})