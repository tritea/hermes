// 对话页输入区禁用与原因键的纯函数用例（票 73 统一输入）：新服务端按
// conversation 块的归属/在线判定；旧服务端（无块）保留旧 composerMode
// 判定与 noHook/离线提示。
import { describe, expect, it } from 'vitest'
import type { ConversationDriver } from '@/api/conversationSchema'
import type { SessionDetail } from '@/api/schema'
import { composerDisabledOf, composerHintOf } from '@/views/useChatHeader'

function detailOf(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'row-1',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'hook',
    session_key: 'key-1',
    cwd: '/work',
    queued_instructions: 0,
    created_at: '2026-01-02T00:00:00Z',
    ...overrides,
  } as SessionDetail
}

function newServer(overrides: {
  state?: ConversationDriver
  agentOnline?: boolean
  agentID?: string | null
  src?: { source: 'agent' | 'hook'; state?: string; view_only?: boolean }
} = {}): SessionDetail {
  const base = detailOf({
    source: overrides.src?.source ?? 'agent',
    state: overrides.src?.state ?? 'running',
    view_only: overrides.src?.view_only ?? false,
  })
  return {
    ...base,
    conversation: {
      id: 'conv-1',
      session_key: 'key-1',
      cwd: '/work',
      project_name: '',
      title: '',
      display_name: 'hermes',
      last_prompt: '',
      short_key: 'c3d4',
      sub_agent: false,
      web_session_id: 'web-1',
      local_session_id: null,
      view_only: false,
      state: 'running',
      pending_requests: 0,
      driver: {
        state: overrides.state ?? 'web_running',
        agent_online: overrides.agentOnline ?? true,
        updated_at: '',
      },
      created_at: '2026-01-02T00:00:00Z',
      agent_id: overrides.agentID === undefined ? 'ag-1' : overrides.agentID,
      row_ids: ['web-1'],
    } as SessionDetail['conversation'],
  }
}

describe('composerDisabledOf（票 73）', () => {
  it('新服务端：签名被阻/暂停/切换在途/离线/无可用助手都禁用；否则可用（本机已结束也不禁）', () => {
    expect(composerDisabledOf(newServer(), false, false, false)).toBe(false)
    expect(composerDisabledOf(newServer(), true, false, false)).toBe(true)
    expect(composerDisabledOf(newServer(), false, true, false)).toBe(true)
    expect(composerDisabledOf(newServer(), false, false, true)).toBe(true)
    expect(composerDisabledOf(newServer({ agentOnline: false }), false, false, false)).toBe(true)
    expect(composerDisabledOf(newServer({ agentID: null }), false, false, false)).toBe(true)

    // 本机行已结束且没有网页行：服务器可选 web_resume，不再禁用。
    const ended = newServer({ state: 'none', src: { source: 'hook', state: 'ended' } })
    expect(composerDisabledOf(ended, false, false, false)).toBe(false)
    const endedNoWeb = { ...ended, conversation: { ...ended.conversation!, web_session_id: null } }
    expect(composerDisabledOf(endedNoWeb, false, false, false)).toBe(false)
  })

  it('旧服务端（无 conversation 块）：沿用旧形态判定（ended 禁用、continue_web 例外、none/noHook 禁用）', () => {
    const legacyEnded = detailOf({ state: 'ended', source: 'hook', conversation: null })
    expect(composerDisabledOf(legacyEnded, false, false, false, 'send')).toBe(true)
    expect(composerDisabledOf(legacyEnded, false, false, false, 'continue_web')).toBe(false)
    expect(composerDisabledOf(detailOf({ source: 'hook', conversation: null, interject: { enabled: false } as never }), false, false, false, 'interject')).toBe(true)
    expect(composerDisabledOf(detailOf({ source: 'hook', conversation: null, interject: { enabled: true } as never }), false, false, false, 'interject')).toBe(false)
    expect(composerDisabledOf(detailOf({ conversation: null }), false, false, false, 'none')).toBe(true)
  })

  it('旧服务端远程助手离线：也纳入禁用（第六个参数 agentOnline）', () => {
    const legacyAgent = detailOf({ source: 'agent', state: 'running', conversation: null })
    expect(composerDisabledOf(legacyAgent, false, false, false, 'send', false)).toBe(true)
    expect(composerDisabledOf(legacyAgent, false, false, false, 'send', true)).toBe(false)
    const legacyHook = detailOf({ source: 'hook', state: 'running', conversation: null, interject: { enabled: true } as never })
    expect(composerDisabledOf(legacyHook, false, false, false, 'interject', false)).toBe(true)
  })
})

describe('composerHintOf（票 73）', () => {
  it('新服务端：只有 noAgent 与离线两种原因；旧形态/没装 hook 不产生提示', () => {
    expect(composerHintOf(newServer(), true, 'interject')).toBe('')
    expect(composerHintOf(newServer({ agentOnline: false }), false, 'send')).toBe('chatConversation.stateOfflineNote')
    expect(composerHintOf(newServer({ agentID: null, agentOnline: false }), false, 'send')).toBe('chatConversation.noAgent')
    // 有 conversation 块时不看旧 interject 块（没装 hook 不再提示）。
    const noHook = { ...newServer(), interject: { enabled: false } as never }
    expect(composerHintOf(noHook, true, 'interject')).toBe('')
  })

  it('旧服务端（无 conversation 块）：none → noAgent；interject 没 hook → noHook；离线 → 离线说明', () => {
    expect(composerHintOf(detailOf({ conversation: null }), true, 'none')).toBe('chatConversation.noAgent')
    expect(composerHintOf(detailOf({ source: 'hook', conversation: null }), true, 'interject')).toBe('chatInterject.noHook')
    expect(composerHintOf(detailOf({ source: 'hook', conversation: null, interject: { enabled: true } as never }), true, 'interject')).toBe('')
    expect(composerHintOf(detailOf({ source: 'agent', conversation: null }), false, 'send')).toBe('chatConversation.stateOfflineNote')
    expect(composerHintOf(detailOf({ source: 'agent', conversation: null }), true, 'send')).toBe('')
  })
})
