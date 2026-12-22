// 票 73：对话页统一发话编排（计划 §1.3/§1.5/§3 F1 第 6、8 步）——统一
// say(text)：先建跟随行（缺网页行时）、构造 send_auth 与 interject_auth 两份
// 签名、请求体带 local_session_id、按回应 route 返回 SayOutcome（指令路径
// 回调 onInstruction 并静默重拉详情，web_resume 等 view_only 变假）；旧服务端
// conversation=null 走 legacy 分支（旧 messages / interject 接口）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import type { AgentProxy, Instruction, SessionDetail, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import type { ProxySigningState } from '@/security/sessionSigning'

vi.mock('@/api/endpoints', () => ({
  sendSessionMessage: vi.fn(),
  getClaudeSession: vi.fn(),
  interruptSession: vi.fn(),
}))
vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))
vi.mock('@/api/say', () => ({ sayConversation: vi.fn() }))
vi.mock('@/components/interjectSend', () => {
  class InterjectBlockedError extends Error {
    constructor(public readonly needsHTTPS: boolean) {
      super(needsHTTPS ? 'interject_needs_https' : 'interject_needs_pairing')
      this.name = 'InterjectBlockedError'
    }
  }
  return { sendInterjection: vi.fn(), InterjectBlockedError }
})

const commandAuthMock = vi.hoisted(() => vi.fn())
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
})

const { ApiError } = await import('@/api/client')
const { sendSessionMessage, getClaudeSession, interruptSession } = await import('@/api/endpoints')
const { followLocalSession } = await import('@/api/agentFollow')
const { sayConversation } = await import('@/api/say')
const { sendInterjection, InterjectBlockedError } = await import('@/components/interjectSend')
import { useChatComposerMode } from '@/views/useChatComposerMode'
import type { ChatComposerModeDeps } from '@/views/useChatComposerMode'

const sendMock = vi.mocked(sendSessionMessage)
const getDetailMock = vi.mocked(getClaudeSession)
const followMock = vi.mocked(followLocalSession)
const sayMock = vi.mocked(sayConversation)
const interjectMock = vi.mocked(sendInterjection)
const interruptMock = vi.mocked(interruptSession)

const SIGNED: ProxySigningState = { proxyFP: 'fp', requireSigned: 'all', paired: true, blocked: false, needsHTTPS: false }
const UNSIGNED: ProxySigningState = { proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }

const SEND_AUTH = { device_id: 'dev-1', ts: 111, nonce: 'n-message.send', sig: 'sig-message.send' }
const INTERJECT_AUTH = { device_id: 'dev-1', ts: 222, nonce: 'n-instruction.interject', sig: 'sig-instruction.interject' }

function instructionRow(overrides: Partial<Instruction> = {}): Instruction {
  return {
    id: 'ins-1',
    body: '记得跑一遍测试',
    status: 'queued',
    created_via: 'web',
    on_stop: true,
    on_prompt: false,
    created_at: '2026-12-20T10:00:00Z',
    delivered_at: null,
    delivered_via: '',
    ...overrides,
  }
}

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
  const onInstruction = vi.fn()
  const refreshDetail = vi.fn()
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
      onInstruction,
      refreshDetail,
      ...extra,
    })
  })
  return { api, toast, onFollowed, applyDetail, onInstruction, refreshDetail, scope }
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
  sayMock.mockReset()
  sayMock.mockResolvedValue({ route: 'web_direct', instruction: null })
  interjectMock.mockReset()
  interjectMock.mockResolvedValue(instructionRow())
  interruptMock.mockReset()
  interruptMock.mockResolvedValue(undefined)
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('useChatComposerMode（票 73 统一发话）', () => {
  it('统一 say：两份签名按 §1.3 构造，请求体带 local_session_id，回应 route 原样返回', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { model: 'opus', effort: 'low' },
      conversation({ id: 'conv-1', driver: { state: 'web_running', agent_online: true, updated_at: '' } }),
    ))
    commandAuthMock.mockImplementation(async (_state, action: string) =>
      action === 'message.send' ? SEND_AUTH : INTERJECT_AUTH,
    )
    sayMock.mockResolvedValue({ route: 'web_direct', instruction: null })
    const { api, onInstruction, refreshDetail, scope } = mountComposer(detail, SIGNED)

    const outcome = await api.say('  继续干活  ')
    expect(outcome).toEqual({ ok: true, route: 'web_direct' })
    expect(commandAuthMock).toHaveBeenNthCalledWith(1, SIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'web-1',
      text: '继续干活',
      model: 'opus',
      effort: 'low',
    })
    expect(commandAuthMock).toHaveBeenNthCalledWith(2, SIGNED, 'instruction.interject', {
      session_row_id: 'local-1',
      text: '继续干活',
    })
    expect(sayMock).toHaveBeenCalledWith('conv-1', {
      text: '继续干活',
      model: 'opus',
      effort: 'low',
      local_session_id: 'local-1',
      send_auth: SEND_AUTH,
      interject_auth: INTERJECT_AUTH,
    })
    expect(followMock).not.toHaveBeenCalled()
    expect(onInstruction).not.toHaveBeenCalled()
    expect(refreshDetail).not.toHaveBeenCalled()
    expect(api.sending.value).toBe(false)
    scope.stop()
  })

  it('没有本机行：不签 interject_auth、请求体不带 local_session_id；web_resume 等 view_only 变假写回详情', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      {},
      conversation({
        local_session_id: null,
        row_ids: ['web-1'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    ))
    commandAuthMock.mockResolvedValue(SEND_AUTH)
    sayMock.mockResolvedValue({ route: 'web_resume', instruction: null })
    const { api, applyDetail, scope } = mountComposer(detail, SIGNED)

    const outcome = await api.say('你好')
    expect(outcome).toEqual({ ok: true, route: 'web_resume' })
    expect(commandAuthMock).toHaveBeenCalledTimes(1)
    expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'web-1',
      text: '你好',
    })
    expect(sayMock).toHaveBeenCalledWith('web-1', { text: '你好', send_auth: SEND_AUTH })
    await flush()
    expect(getDetailMock).toHaveBeenCalledWith('web-1')
    expect(applyDetail).toHaveBeenCalledWith(expect.objectContaining({ view_only: false }))
    scope.stop()
  })

  it('未配对且不要求签名：两份 auth 都省略，请求体只有正文与 local_session_id', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      {},
      conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '' } }),
    ))
    commandAuthMock.mockResolvedValue(undefined)
    sayMock.mockResolvedValue({ route: 'web_direct', instruction: null })
    const { api, scope } = mountComposer(detail, UNSIGNED)

    const outcome = await api.say('你好')
    expect(outcome).toEqual({ ok: true, route: 'web_direct' })
    expect(sayMock).toHaveBeenCalledWith('web-1', { text: '你好', local_session_id: 'local-1' })
    scope.stop()
  })

  it('没有网页行：先 followLocalSession 建跟随行、并入成员行并回调 onFollowed，再签 send_auth 绑跟随行', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { source: 'hook', id: 'local-1' },
      conversation({
        id: 'conv-1',
        web_session_id: null,
        local_session_id: 'local-1',
        row_ids: ['local-1'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    ))
    commandAuthMock.mockImplementation(async (_state, action: string) =>
      action === 'message.send' ? SEND_AUTH : INTERJECT_AUTH,
    )
    sayMock.mockResolvedValue({ route: 'web_resume', instruction: null })
    const { api, onFollowed, applyDetail, scope } = mountComposer(detail, SIGNED)

    const outcome = await api.say('从网页接着聊')
    expect(outcome).toEqual({ ok: true, route: 'web_resume' })
    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', local_session_id: 'local-1' })
    expect(onFollowed).toHaveBeenCalledWith('follow-1')
    expect(api.permSessionIDs.value).toContain('follow-1')
    expect(api.rowIDs.value.has('follow-1')).toBe(true)
    expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'follow-1',
      text: '从网页接着聊',
    })
    expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'instruction.interject', {
      session_row_id: 'local-1',
      text: '从网页接着聊',
    })
    expect(sayMock).toHaveBeenCalledWith('conv-1', {
      text: '从网页接着聊',
      local_session_id: 'local-1',
      send_auth: SEND_AUTH,
      interject_auth: INTERJECT_AUTH,
    })
    await flush()
    expect(getDetailMock).toHaveBeenCalledWith('follow-1')
    expect(applyDetail).toHaveBeenCalled()
    scope.stop()
  })

  it.each(['local_running', 'local_waiting'] as const)(
    '无网页行但有本机行（%s，含子代理/撤销接入码）：不调 follow，直接 say，只带 interject_auth',
    async (driverState) => {
      const detail = ref<SessionDetail | null>(detailOf(
        { source: 'hook', id: 'local-1' },
        conversation({
          id: 'conv-local',
          web_session_id: null,
          local_session_id: 'local-1',
          row_ids: ['local-1'],
          driver: { state: driverState, agent_online: true, updated_at: '' },
        }),
      ))
      commandAuthMock.mockImplementation(async (_state, action: string) =>
        action === 'instruction.interject' ? INTERJECT_AUTH : SEND_AUTH,
      )
      const queued = instructionRow()
      sayMock.mockResolvedValue({ route: 'queued', instruction: queued })
      const { api, onInstruction, scope } = mountComposer(detail, SIGNED)

      const outcome = await api.say('记得跑')
      expect(outcome).toEqual({ ok: true, route: 'queued', instruction: queued })
      expect(followMock, '走指令路径不需要网页行，不去 follow').not.toHaveBeenCalled()
      expect(commandAuthMock).toHaveBeenCalledTimes(1)
      expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'instruction.interject', {
        session_row_id: 'local-1',
        text: '记得跑',
      })
      expect(sayMock).toHaveBeenCalledWith('conv-local', {
        text: '记得跑',
        local_session_id: 'local-1',
        interject_auth: INTERJECT_AUTH,
      })
      expect(onInstruction).toHaveBeenCalledWith(queued)
      scope.stop()
    },
  )

  it('local_running 且没有本机行、没有网页行：仍先 follow 建跟随行再 say', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { source: 'hook', id: 'local-1' },
      conversation({
        id: 'conv-local',
        web_session_id: null,
        local_session_id: null,
        row_ids: [],
        driver: { state: 'local_running', agent_online: true, updated_at: '' },
      }),
    ))
    commandAuthMock.mockResolvedValue(SEND_AUTH)
    sayMock.mockResolvedValue({ route: 'web_resume', instruction: null })
    const { api, scope } = mountComposer(detail, SIGNED)

    expect(await api.say('续开')).toEqual({ ok: true, route: 'web_resume' })
    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', local_session_id: 'local-1' })
    expect(commandAuthMock).toHaveBeenCalledWith(SIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'follow-1',
      text: '续开',
    })
    expect(sayMock).toHaveBeenCalledWith('conv-local', { text: '续开', send_auth: SEND_AUTH })
    scope.stop()
  })

  it('电脑条目没有网页行：follow 用 session_key + cwd 定位', async () => {
    const detail = ref<SessionDetail | null>(detailOf(
      { source: 'agent', id: 'web-page', view_only: true, session_key: 'key-1', cwd: 'C:/work' },
      conversation({ web_session_id: null, local_session_id: null, row_ids: [], driver: { state: 'none', agent_online: true, updated_at: '' } }),
    ))
    sayMock.mockResolvedValue({ route: 'web_resume', instruction: null })
    const { api, scope } = mountComposer(detail)

    expect((await api.say('继续')).ok).toBe(true)
    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', session_key: 'key-1', cwd: 'C:/work' })
    scope.stop()
  })

  it.each([
    ['inbox', instructionRow({ status: 'delivered', delivered_via: 'inbox', delivered_at: '2026-12-20T10:05:00Z' })],
    ['queued', instructionRow()],
  ] as const)('指令路径 route=%s：instruction 交给 onInstruction 并触发详情静默重拉', async (route, instruction) => {
    const detail = ref<SessionDetail | null>(detailOf(
      {},
      conversation({ driver: { state: 'local_running', agent_online: true, updated_at: '' } }),
    ))
    sayMock.mockResolvedValue({ route, instruction })
    const { api, onInstruction, refreshDetail, scope } = mountComposer(detail)

    const outcome = await api.say('记得跑测试')
    expect(outcome).toEqual({ ok: true, route, instruction })
    expect(onInstruction).toHaveBeenCalledWith(instruction)
    expect(refreshDetail).toHaveBeenCalledTimes(1)
    expect(api.sending.value).toBe(false)
    scope.stop()
  })

  it('空正文 / 详情为空 / 发送失败：返回 ok=false 且不抛错；失败 toast 服务端白话', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, toast, refreshDetail, scope } = mountComposer(detail)
    expect(await api.say('   ')).toEqual({ ok: false, route: '' })
    expect(sayMock).not.toHaveBeenCalled()

    sayMock.mockRejectedValueOnce(new ApiError(409, 'conflict', '这条对话刚更新过，请重新发送'))
    expect(await api.say('再试')).toEqual({ ok: false, route: '' })
    expect(toast).toHaveBeenCalledWith('这条对话刚更新过，请重新发送')
    // 409 conflict（本机行/模型已变）：静默刷新详情，重试不再撞旧错。
    expect(refreshDetail).toHaveBeenCalledTimes(1)
    expect(api.sending.value).toBe(false)

    detail.value = null
    expect(await api.say('没人')).toEqual({ ok: false, route: '' })
    scope.stop()
  })

  it('409 conflict 经 sendWithEcho：toast、刷新详情，草稿保留（回显由面板标失败）', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    sayMock.mockRejectedValueOnce(new ApiError(409, 'conflict', '这条对话刚更新过，请重新发送'))
    const sendWithEcho = vi.fn((text: string, send: (t: string) => Promise<{ ok: boolean; route: string }>) => send(text))
    const { api, toast, refreshDetail, scope } = mountComposer(detail, UNSIGNED, {
      sendWithEcho: sendWithEcho as unknown as ChatComposerModeDeps['sendWithEcho'],
    })
    api.draft.value = '再试一次'
    await api.submit()
    expect(toast).toHaveBeenCalledWith('这条对话刚更新过，请重新发送')
    expect(refreshDetail).toHaveBeenCalledTimes(1)
    expect(api.draft.value, '失败保留草稿').toBe('再试一次')
    expect(api.sending.value).toBe(false)
    scope.stop()
  })

  it('其它 HTTP 错误（非 409 conflict）：toast，不刷新详情', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    sayMock.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '电脑上的远程助手不在线'))
    const { api, refreshDetail, scope } = mountComposer(detail)
    expect(await api.say('再试')).toEqual({ ok: false, route: '' })
    expect(refreshDetail).not.toHaveBeenCalled()
    scope.stop()
  })

  it('submit 走 sendWithEcho 发送通道：成功清空草稿，失败保留草稿', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const sendWithEcho = vi.fn()
      .mockResolvedValueOnce({ ok: true, route: 'web_direct' })
      .mockResolvedValueOnce({ ok: false, route: '' })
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

  it('旧服务端 conversation=null：代理行走旧 messages 接口，不发新端点、无 route', async () => {
    const detail = ref<SessionDetail | null>(detailOf({ source: 'agent', id: 'web-1' }, null))
    const { api, scope } = mountComposer(detail)
    const outcome = await api.say('你好')
    expect(outcome).toEqual({ ok: true, route: '' })
    expect(sayMock).not.toHaveBeenCalled()
    expect(commandAuthMock).toHaveBeenCalledWith(UNSIGNED, 'message.send', {
      cwd: 'C:/work',
      session_row_id: 'web-1',
      text: '你好',
    })
    expect(sendMock).toHaveBeenCalledWith('web-1', '你好')
    scope.stop()
  })

  it('旧服务端 conversation=null：本机行可插话走既有 sendInterjection，指令并入气泡并按结果给 route', async () => {
    const detail = ref<SessionDetail | null>(detailOf({
      source: 'hook',
      id: 'local-1',
      interject: { enabled: true, local_session_id: 'local-1', state: 'running', hold_until: null, hold_notice_id: null },
    }, null))
    const queued = instructionRow()
    interjectMock.mockResolvedValue(queued)
    const { api, onInstruction, scope } = mountComposer(detail)

    const outcome = await api.say('留下')
    expect(outcome).toEqual({ ok: true, route: 'queued', instruction: queued })
    expect(sendInterjection).toHaveBeenCalledWith({
      localSessionID: 'local-1',
      agentID: 'ag-1',
      proxies: expect.any(Array),
      text: '留下',
    })
    expect(onInstruction).toHaveBeenCalledWith(queued)
    expect(sayMock).not.toHaveBeenCalled()

    const inbox = instructionRow({ status: 'delivered', delivered_via: 'inbox', delivered_at: '2026-12-20T10:05:00Z' })
    interjectMock.mockResolvedValue(inbox)
    expect(await api.say('马上看到')).toEqual({ ok: true, route: 'inbox', instruction: inbox })
    scope.stop()
  })

  it('旧服务端 conversation=null：未配对被阻时 toast 配对提示，不发请求', async () => {
    const detail = ref<SessionDetail | null>(detailOf({
      source: 'hook',
      id: 'local-1',
      interject: { enabled: true, local_session_id: 'local-1', state: 'running', hold_until: null, hold_notice_id: null },
    }, null))
    interjectMock.mockRejectedValue(new InterjectBlockedError(false))
    const { api, toast, scope } = mountComposer(detail)
    expect(await api.say('留下')).toEqual({ ok: false, route: '' })
    expect(toast).toHaveBeenCalledWith('sessions.chatNeedsPairing')
    scope.stop()
  })

  it('旧服务端 conversation=null：没有插话块的本机行走旧 continue_web（先 follow 再发）', async () => {
    const detail = ref<SessionDetail | null>(detailOf({ source: 'hook', id: 'local-1', interject: null }, null))
    const { api, onFollowed, scope } = mountComposer(detail)
    expect(await api.say('继续')).toEqual({ ok: true, route: '' })
    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', local_session_id: 'local-1' })
    expect(sendMock).toHaveBeenCalledWith('follow-1', '继续')
    expect(onFollowed).toHaveBeenCalledWith('follow-1')
    await flush()
    scope.stop()
  })

  it('composerMode（deprecated）仍按旧形态计算；isCurrentRow 按成员行集合匹配事件', () => {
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

    detail.value = detailOf()
    const ev = (type: StreamEvent['type'], payload: unknown, refID = ''): StreamEvent => ({
      seq: 1,
      type,
      ref_id: refID,
      payload,
      created_at: '2026-01-02T00:10:00Z',
    })
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessage, { claude_session_id: 'web-1' }, 'web-1'))).toBe(true)
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessage, { claude_session_id: 'other' }, 'other'))).toBe(false)
    expect(api.isCurrentRow(ev(StreamEventType.AgentMessageRejected, { claude_session_id: 'local-1', code: 'session_active_locally' }))).toBe(true)
    scope.stop()
  })

  it('stop 对网页行发 interrupt', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, scope } = mountComposer(detail)
    await api.stop()
    expect(interruptMock).toHaveBeenCalledWith('web-1')
    scope.stop()
  })
})
