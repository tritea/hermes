// 票 68：对话页输入框形态与发送编排（规划 §3 C3.1）——由详情算出形态、
// 网页行 ID 与成员行集合；send/continue_web 的发送路径（continue_web 无
// 网页行先建跟随行）、签名载荷、失败 toast 与按成员行集合匹配事件。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import type { AgentProxy, SessionDetail, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import type { ProxySigningState } from '@/security/sessionSigning'

vi.mock('@/api/endpoints', () => ({
  sendSessionMessage: vi.fn(),
  getClaudeSession: vi.fn(),
  interruptSession: vi.fn(),
}))
vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))

const commandAuthMock = vi.hoisted(() => vi.fn())
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
})

const { ApiError } = await import('@/api/client')
const { sendSessionMessage, getClaudeSession } = await import('@/api/endpoints')
const { followLocalSession } = await import('@/api/agentFollow')
import { useChatComposerMode } from '@/views/useChatComposerMode'
import type { ChatComposerModeDeps } from '@/views/useChatComposerMode'

const sendMock = vi.mocked(sendSessionMessage)
const getDetailMock = vi.mocked(getClaudeSession)
const followMock = vi.mocked(followLocalSession)

const SIGNED: ProxySigningState = { proxyFP: 'fp', requireSigned: 'all', paired: true, blocked: false, needsHTTPS: false }
const UNSIGNED: ProxySigningState = { proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }

function conversation(overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: 'web-1',
    session_key: 'key-1',
    cwd: 'C:/work',
    project_name: 'work',
    title: '',
    display_name: 'work',
    last_prompt: '',
    short_key: 'c3d4',
    sub_agent: false,
    web_session_id: 'web-1',
    local_session_id: 'local-1',
    view_only: false,
    state: 'running',
    pending_requests: 0,
    driver: { state: 'web_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-1', 'local-1'],
    ...overrides,
  }
}

function detailOf(overrides: Partial<SessionDetail> = {}, conv: Conversation | null = conversation()): SessionDetail {
  return {
    id: 'local-1',
    state: 'running',
    display_name: 'work',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'hook',
    session_key: 'key-1',
    cwd: 'C:/work',
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    view_only: false,
    conversation: conv,
    ...overrides,
  } as SessionDetail
}

function mountComposer(
  detail: Ref<SessionDetail | null>,
  signing: ProxySigningState = UNSIGNED,
  extra: Partial<ChatComposerModeDeps> = {},
) {
  const toast = vi.fn()
  const onFollowed = vi.fn()
  const applyDetail = vi.fn()
  const scope = effectScope()
  let api!: ReturnType<typeof useChatComposerMode>
  scope.run(() => {
    api = useChatComposerMode({
      detail: () => detail.value,
      sessionID: () => 'local-1',
      proxies: () => [{ agent_id: 'ag-1', online: true, folders: ['C:/work'] } as AgentProxy],
      signing: () => signing,
      followTarget: () => ({ state: 'ready', agentId: 'ag-1', online: true }),
      t: (key: string) => key,
      toast,
      onFollowed,
      applyDetail,
      ...extra,
    })
  })
  return { api, toast, onFollowed, applyDetail, scope }
}

async function flush(): Promise<void> {
  await nextTick()
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

beforeEach(() => {
  sendMock.mockReset()
  sendMock.mockResolvedValue(undefined)
  getDetailMock.mockReset()
  getDetailMock.mockResolvedValue({ ...detailOf(), view_only: false } as SessionDetail)
  followMock.mockReset()
  followMock.mockResolvedValue({ follow_session_id: 'follow-1', online: true })
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('useChatComposerMode（票 68）', () => {
  it('由详情算出输入框形态、网页行 ID、成员行集合与行匹配', () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, scope } = mountComposer(detail)
    expect(api.composerMode.value).toBe('send')
    expect(api.webSessionID.value).toBe('web-1')
    expect(api.permSessionIDs.value).toEqual(['web-1', 'local-1'])
    expect([...api.rowIDs.value]).toEqual(['web-1', 'local-1'])

    detail.value = detailOf({}, conversation({ driver: { state: 'local_running', agent_online: true, updated_at: '' } }))
    expect(api.composerMode.value).toBe('interject')

    detail.value = detailOf({}, conversation({ driver: { state: 'none', agent_online: true, updated_at: '' } }))
    expect(api.composerMode.value).toBe('continue_web')

    detail.value = detailOf({}, conversation({ web_session_id: null, agent_id: null, driver: { state: 'none', agent_online: false, updated_at: '' } }))
    expect(api.composerMode.value).toBe('none')
    scope.stop()
  })

  it('isCurrentRow 按成员行集合匹配消息、提醒、审批与拒绝事件', () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, scope } = mountComposer(detail)
    const ev = (type: StreamEvent['type'], payload: unknown, refID = ''): StreamEvent => ({
      seq: 1,
      type,
      ref_id: refID,
      payload,
      created_at: '2026-01-02T00:10:00Z',
    })
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessage, { claude_session_id: 'web-1' }, 'web-1'))).toBe(true)
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessage, { claude_session_id: 'other' }, 'other'))).toBe(false)
    expect(api.isCurrentRow(ev(StreamEventType.NoticeCreated, { session: { id: 'local-1' } }, 'n-1'))).toBe(true)
    expect(api.isCurrentRow(ev(StreamEventType.RequestCreated, {
      id: 'r-1', kind: 'permission', status: 'pending', tool_name: 'Bash', summary: '', created_at: '2026-01-02T00:10:00Z',
      session: { id: 'local-1', project_name: 'work', cwd: 'C:/work', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
      token: { id: 't-1', name: 'hooks' }, wait_until: null, seconds_left: 0,
    }))).toBe(true)
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessageRejected, { claude_session_id: 'local-1', code: 'session_active_locally' }))).toBe(true)
    expect(api.isCurrentRow(ev(StreamEventType.AgentSessionRejected, { claude_session_id: 'other', code: 'internal' }))).toBe(false)
    scope.stop()
  })

  it('send 形态：直接对网页行发消息，签名载荷按票 58 构造', async () => {
    const detail = ref<SessionDetail | null>(detailOf({ model: 'opus', effort: 'low' }, conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '' } })))
    const auth = { device_id: 'd', ts: 1, nonce: 'n', sig: 's' }
    commandAuthMock.mockResolvedValue(auth)
    const { api, scope } = mountComposer(detail, SIGNED)
    const ok = await api.sendOrContinue('  继续干活  ')
    expect(ok).toBe(true)
    expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'web-1',
      text: '继续干活',
      model: 'opus',
      effort: 'low',
    })
    expect(sendMock).toHaveBeenCalledWith('web-1', '继续干活', auth, 'opus', 'low')
    expect(followMock).not.toHaveBeenCalled()
    scope.stop()
  })

  it('send 形态无签名无模型：请求体只有正文', async () => {
    const detail = ref<SessionDetail | null>(detailOf({}, conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '' } })))
    const { api, scope } = mountComposer(detail)
    expect(await api.sendOrContinue('你好')).toBe(true)
    expect(sendMock).toHaveBeenCalledWith('web-1', '你好')
    scope.stop()
  })

  it('continue_web 无网页行：先建跟随行，立即并入成员行集合，再往新网页行发消息', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { source: 'hook', id: 'local-1' },
      conversation({
        web_session_id: null,
        local_session_id: 'local-1',
        row_ids: ['local-1'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    ))
    const { api, onFollowed, scope } = mountComposer(detail)
    expect(await api.sendOrContinue('从网页接着聊')).toBe(true)
    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', local_session_id: 'local-1' })
    expect(sendMock).toHaveBeenCalledWith('follow-1', '从网页接着聊')
    expect(onFollowed).toHaveBeenCalledWith('follow-1')
    expect(api.permSessionIDs.value).toContain('follow-1')
    expect(api.rowIDs.value.has('follow-1')).toBe(true)
    expect(api.isCurrentRow({
      seq: 1,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'follow-1',
      payload: { claude_session_id: 'follow-1', code: 'session_active_locally' },
      created_at: '2026-01-02T00:10:00Z',
    })).toBe(true)
    await flush()
    scope.stop()
  })

  it('submit 走 sendWithEcho 发送通道：成功清空草稿，失败保留草稿', async () => {
    const detail = ref<SessionDetail | null>(detailOf({}, conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '' } })))
    const sendWithEcho = vi.fn()
      .mockResolvedValueOnce(true)
      .mockResolvedValueOnce(false)
    const { api, scope } = mountComposer(detail, UNSIGNED, { sendWithEcho })
    api.draft.value = '第一条'
    await api.submit()
    expect(sendWithEcho).toHaveBeenCalledWith('第一条', expect.any(Function))
    expect(api.draft.value).toBe('')
    api.draft.value = '第二条'
    await api.submit()
    expect(api.draft.value).toBe('第二条')
    scope.stop()
  })

  it('旧服务端 conversation=null：按旧字段推导形态（代理行直发、hook 行留话/继续）', () => {
    const detail = ref<SessionDetail | null>(detailOf({ source: 'agent', view_only: false }, null))
    const { api, scope } = mountComposer(detail)
    expect(api.composerMode.value).toBe('send')

    detail.value = detailOf({
      source: 'hook',
      interject: { enabled: true, local_session_id: 'local-1', state: 'running', hold_until: null, hold_notice_id: null },
    }, null)
    expect(api.composerMode.value).toBe('interject')

    detail.value = detailOf({ source: 'hook', interject: null }, null)
    expect(api.composerMode.value).toBe('continue_web')

    detail.value = detailOf({
      source: 'agent',
      view_only: true,
      interject: { enabled: true, local_session_id: 'local-1', state: 'running', hold_until: null, hold_notice_id: null },
    }, null)
    expect(api.composerMode.value).toBe('interject')
    expect(api.webSessionID.value).toBe('')
    scope.stop()
  })

  it('continue_web 已有网页行：不建跟随行，直接发', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { source: 'agent', id: 'web-1', view_only: true },
      conversation({ driver: { state: 'none', agent_online: true, updated_at: '' } }),
    ))
    const { api, scope } = mountComposer(detail)
    expect(await api.sendOrContinue('继续')).toBe(true)
    expect(followMock).not.toHaveBeenCalled()
    expect(sendMock).toHaveBeenCalledWith('web-1', '继续')
    await flush()
    scope.stop()
  })

  it('interject/none 形态不发请求；空正文不发请求', async () => {
    const detail = ref<SessionDetail | null>(detailOf({}, conversation({ driver: { state: 'local_running', agent_online: true, updated_at: '' } })))
    const { api, scope } = mountComposer(detail)
    expect(await api.sendOrContinue('留下')).toBe(false)
    expect(await api.sendOrContinue('   ')).toBe(false)
    detail.value = detailOf({}, conversation({ web_session_id: null, agent_id: null, driver: { state: 'none', agent_online: false, updated_at: '' } }))
    expect(await api.sendOrContinue('没人')).toBe(false)
    expect(sendMock).not.toHaveBeenCalled()
    scope.stop()
  })

  it('发送失败：toast 服务端白话，返回 false', async () => {
    const detail = ref<SessionDetail | null>(detailOf({}, conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '' } })))
    sendMock.mockRejectedValue(new ApiError(409, 'agent_offline', '电脑上的远程助手不在线'))
    const { api, toast, scope } = mountComposer(detail)
    expect(await api.sendOrContinue('再试')).toBe(false)
    expect(toast).toHaveBeenCalledWith('电脑上的远程助手不在线')
    scope.stop()
  })
})