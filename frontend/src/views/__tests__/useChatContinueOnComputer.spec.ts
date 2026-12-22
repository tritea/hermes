// 票 68：“在电脑上继续”与“复制一份继续”（规划 §3 C3.2）——前者只在
// 网页上在跑时结束网页进程并提示重新打开；后者按分叉续开新对话并跳转。
// 确认弹窗、签名判定、失败 toast 与可续开判定。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import type { ProxySigningState } from '@/security/sessionSigning'

const showConfirmDialogMock = vi.hoisted(() => vi.fn())
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showConfirmDialog: showConfirmDialogMock }
})

vi.mock('@/api/endpoints', () => ({
  stopSession: vi.fn(),
  resumeAgentSession: vi.fn(),
}))

const signingStateMock = vi.hoisted(() => vi.fn())
const commandAuthMock = vi.hoisted(() => vi.fn())
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, proxySigningStateOf: signingStateMock, commandAuth: commandAuthMock }
})

const { ApiError } = await import('@/api/client')
const { stopSession, resumeAgentSession } = await import('@/api/endpoints')
import { useChatContinueOnComputer } from '@/views/useChatContinueOnComputer'

const stopMock = vi.mocked(stopSession)
const resumeMock = vi.mocked(resumeAgentSession)
const UNBLOCKED: ProxySigningState = { proxyFP: 'fp', requireSigned: 'all', paired: true, blocked: false, needsHTTPS: false }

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
    local_session_id: null,
    view_only: false,
    state: 'running',
    pending_requests: 0,
    driver: { state: 'web_running', agent_online: true, updated_at: '' },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-1'],
    ...overrides,
  }
}

function detailOf(overrides: Partial<SessionDetail> = {}, conv: Conversation | null = conversation()): SessionDetail {
  return {
    id: 'web-1',
    state: 'running',
    display_name: 'work',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'agent',
    session_key: 'key-1',
    cwd: 'C:/work',
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    conversation: conv,
    ...overrides,
  } as SessionDetail
}

function proxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0, ...overrides }
}

function mountContinue(detail: Ref<SessionDetail | null>, proxies: Ref<AgentProxy[] | null> = ref([proxy()])) {
  const toast = vi.fn()
  const push = vi.fn()
  const scope = effectScope()
  let api!: ReturnType<typeof useChatContinueOnComputer>
  scope.run(() => {
    api = useChatContinueOnComputer({
      detail: () => detail.value,
      sessionID: () => detail.value?.id ?? '',
      proxies: () => proxies.value,
      t: (key: string) => key,
      toast,
      router: { push },
    })
  })
  return { api, toast, push, scope }
}

async function flush(): Promise<void> {
  await nextTick()
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

beforeEach(() => {
  showConfirmDialogMock.mockReset()
  stopMock.mockReset()
  stopMock.mockResolvedValue(undefined)
  resumeMock.mockReset()
  resumeMock.mockResolvedValue({ claude_session_id: 'sess-forked' })
  signingStateMock.mockReset()
  signingStateMock.mockResolvedValue(UNBLOCKED)
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('useChatContinueOnComputer（票 68）', () => {
  it('在电脑上继续：确认后结束网页行进程并提示重新打开；取消不发请求', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, toast, scope } = mountContinue(detail)

    showConfirmDialogMock.mockRejectedValueOnce(new Error('cancel'))
    await api.continueOnComputer()
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    expect(stopMock).not.toHaveBeenCalled()
    expect(toast).not.toHaveBeenCalled()

    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await api.continueOnComputer()
    expect(stopMock).toHaveBeenCalledWith('web-1')
    expect(toast).toHaveBeenCalledWith('chatConversation.continueOnComputerDone')
    expect(showConfirmDialogMock.mock.calls[1]![0].title).toBe('chatConversation.continueOnComputer')
    expect(showConfirmDialogMock.mock.calls[1]![0].message).toBe('chatConversation.continueOnComputerWarn')
    scope.stop()
  })

  it('在电脑上继续：结束失败 toast 服务端文案', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    showConfirmDialogMock.mockResolvedValue('confirm')
    stopMock.mockRejectedValue(new ApiError(409, 'agent_offline', '远程助手不在线'))
    const { api, toast, scope } = mountContinue(detail)
    await api.continueOnComputer()
    expect(toast).toHaveBeenCalledWith('远程助手不在线')
    scope.stop()
  })

  it('复制一份继续：按 mode=fork 续开（带签名载荷）并跳新对话', async () => {
    const detail = ref<SessionDetail | null>(detailOf({ model: 'opus', effort: 'low' }))
    const auth = { device_id: 'd', ts: 1, nonce: 'n', sig: 's' }
    commandAuthMock.mockResolvedValue(auth)
    const { api, push, scope } = mountContinue(detail)
    expect(api.canFork.value).toBe(true)
    await api.forkOnComputer()
    expect(commandAuthMock).toHaveBeenCalledWith(UNBLOCKED, 'session.resume', {
      cwd: 'C:/work',
      fork: true,
      session_id: 'key-1',
      model: 'opus',
      effort: 'low',
    })
    expect(resumeMock).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      session_id: 'key-1',
      mode: 'fork',
      folder: 'C:/work',
      model: 'opus',
      effort: 'low',
      auth,
    })
    expect(push).toHaveBeenCalledWith('/chat/sess-forked')
    scope.stop()
  })

  it('复制一份继续：未配对且要求签名时 toast 配对提示，不发请求', async () => {
    signingStateMock.mockResolvedValue({ ...UNBLOCKED, paired: false, blocked: true })
    const detail = ref<SessionDetail | null>(detailOf())
    const { api, toast, scope } = mountContinue(detail)
    await api.forkOnComputer()
    expect(toast).toHaveBeenCalledWith('sessions.chatNeedsPairing')
    expect(resumeMock).not.toHaveBeenCalled()
    scope.stop()
  })

  it('续开失败：toast 服务端消息，不跳转，可重试', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    resumeMock.mockRejectedValue(new ApiError(409, 'agent_offline', '助手离线'))
    const { api, toast, push, scope } = mountContinue(detail)
    await api.forkOnComputer()
    expect(toast).toHaveBeenCalledWith('助手离线')
    expect(push).not.toHaveBeenCalled()
    expect(api.busy.value).toBe(false)
    scope.stop()
  })

  it('可续开判定：助手离线、目录不允许、无会话键或子代理都不可续开', async () => {
    const detail = ref<SessionDetail | null>(detailOf())
    const proxies = ref<AgentProxy[] | null>([proxy()])
    const { api, scope } = mountContinue(detail, proxies)
    expect(api.canFork.value).toBe(true)

    proxies.value = [proxy({ online: false })]
    await flush()
    expect(api.canFork.value).toBe(false)

    proxies.value = [proxy()]
    detail.value = detailOf({ session_key: '' })
    expect(api.canFork.value).toBe(false)

    detail.value = detailOf({ sub_agent: true })
    expect(api.canFork.value).toBe(false)

    detail.value = detailOf({}, conversation({ agent_id: null }))
    proxies.value = [proxy({ folders: ['D:/other'] })]
    expect(api.canFork.value).toBe(false)
    scope.stop()
  })
})