// 收件箱 / 提醒详情 / 会话详情共用的留话组合式函数用例（票 70 及审查
// 修复 1、3）：挂载拉详情与助手各一次；行 ID 取自
// interject.local_session_id；发送的 agent_id 来自 pickFollowAgent；
// 加载中/加载失败的状态与发送前重试；切换会话时旧请求不覆盖新结果；
// 支持页面传入已有详情而不重复请求详情；服务器 409 toast 原话且返回
// false（页面保留草稿）；未配对 blocked 给配对提示。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { AgentProxy, Instruction, SessionDetail } from '@/api/schema'
import type { HoldInterjectDeps } from '@/notices/useHoldInterject'

vi.mock('@/api/client', () => ({
  request: vi.fn(),
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {
    status: number
    code: string
    constructor(status: number, code: string, message: string) {
      super(message)
      this.status = status
      this.code = code
    }
  },
}))

const sendInterjectionMock = vi.hoisted(() => vi.fn())
const getClaudeSessionMock = vi.hoisted(() => vi.fn())
const listAgentProxiesMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/agentInterject', () => ({ interject: vi.fn() }))
vi.mock('@/api/endpoints', () => ({
  getClaudeSession: getClaudeSessionMock,
  listAgentProxies: listAgentProxiesMock,
}))
vi.mock('@/components/interjectSend', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/interjectSend')>()
  return { ...actual, sendInterjection: sendInterjectionMock }
})

const { ApiError } = await import('@/api/client')
const { InterjectBlockedError } = await import('@/components/interjectSend')
const { useHoldInterject } = await import('@/notices/useHoldInterject')

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'row-page-1',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 0,
    created_at: '2026-12-20T09:00:00Z',
    interject: {
      enabled: true,
      local_session_id: 'row-local-7',
      state: 'running',
      hold_until: '2026-12-20T10:05:00Z',
      hold_notice_id: 'notice-1',
    },
    ...overrides,
  } as SessionDetail
}

const proxies: AgentProxy[] = [
  { agent_id: 'ag-other', name: '另一台', online: true, folders: ['/other'], running_sessions: 0 },
  { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x'], running_sessions: 0, require_signed: 'all' },
]

const instructionRow: Instruction = {
  id: 'ins-1',
  body: '把测试跑完',
  status: 'queued',
  created_via: 'web',
  on_stop: true,
  on_prompt: false,
  created_at: '2026-12-20T10:00:00Z',
  delivered_at: null,
  delivered_via: '',
}

async function flush(): Promise<void> {
  await nextTick()
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function mountHold(
  sessionID: string | (() => string) = 'row-page-1',
  extra: Partial<HoldInterjectDeps> = {},
) {
  const toast = vi.fn()
  const getter = typeof sessionID === 'function' ? sessionID : () => sessionID
  const scope = effectScope()
  let hold!: ReturnType<typeof useHoldInterject>
  scope.run(() => {
    hold = useHoldInterject({ sessionID: getter, t: (key: string) => key, toast, ...extra })
  })
  return { hold, toast, scope }
}

beforeEach(() => {
  sendInterjectionMock.mockReset()
  sendInterjectionMock.mockResolvedValue(instructionRow)
  getClaudeSessionMock.mockReset()
  getClaudeSessionMock.mockResolvedValue(detailRow())
  listAgentProxiesMock.mockReset()
  listAgentProxiesMock.mockResolvedValue(proxies)
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('useHoldInterject（票 70）', () => {
  it('挂载时拉会话详情与远程助手列表各一次', async () => {
    const { hold, scope } = mountHold('row-page-1')
    await flush()
    expect(getClaudeSessionMock).toHaveBeenCalledTimes(1)
    expect(getClaudeSessionMock).toHaveBeenCalledWith('row-page-1')
    expect(listAgentProxiesMock).toHaveBeenCalledTimes(1)
    expect(hold.available.value).toBe(true)
    expect(hold.disabled.value).toBe(false)
    expect(hold.noteKey.value).toBe('')
    scope.stop()
  })

  it('localSessionID 取自 interject.local_session_id，不是页面行 ID', async () => {
    const { hold, scope } = mountHold('row-page-1')
    await flush()
    expect(hold.localSessionID.value).toBe('row-local-7')
    expect(hold.localSessionID.value).not.toBe('row-page-1')
    scope.stop()
  })

  it('加载中：说明键是 loading、禁用；失败后进入 loadFailed 状态（不报没装 hook）', async () => {
    const detail = deferred<SessionDetail>()
    const proxyList = deferred<AgentProxy[]>()
    getClaudeSessionMock.mockReturnValue(detail.promise)
    listAgentProxiesMock.mockReturnValue(proxyList.promise)
    const { hold, scope } = mountHold('row-page-1')
    expect(hold.noteKey.value).toBe('holdInterject.loading')
    expect(hold.disabled.value).toBe(true)

    detail.reject(new Error('network down'))
    proxyList.resolve(proxies)
    await flush()
    expect(hold.noteKey.value).toBe('holdInterject.loadFailed')
    expect(hold.noteKey.value).not.toBe('chatInterject.noHook')
    scope.stop()
  })

  it('加载失败后点发送：先重拉一次，重拉成功才发出去', async () => {
    getClaudeSessionMock.mockRejectedValueOnce(new Error('network down')).mockResolvedValue(detailRow())
    const { hold, toast, scope } = mountHold('row-page-1')
    await flush()
    expect(hold.noteKey.value).toBe('holdInterject.loadFailed')
    expect(hold.disabled.value).toBe(false)

    const ok = await hold.send('  把测试跑完  ')
    expect(ok).toBe(true)
    expect(getClaudeSessionMock).toHaveBeenCalledTimes(3) // 首拉失败 + 发送前重拉 + 成功后刷新
    expect(listAgentProxiesMock.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(sendInterjectionMock).toHaveBeenCalledWith(
      expect.objectContaining({ localSessionID: 'row-local-7', agentID: 'ag-1', text: '把测试跑完' }),
    )
    expect(toast).not.toHaveBeenCalled()
    scope.stop()
  })

  it('加载失败后点发送：重拉仍失败则 toast 加载失败提示，不发请求', async () => {
    getClaudeSessionMock.mockRejectedValue(new Error('still down'))
    const { hold, toast, scope } = mountHold('row-page-1')
    await flush()
    const ok = await hold.send('一句话')
    expect(ok).toBe(false)
    expect(toast).toHaveBeenCalledWith('holdInterject.loadFailed')
    expect(sendInterjectionMock).not.toHaveBeenCalled()
    scope.stop()
  })

  it('切换会话时旧请求晚到不覆盖新结果', async () => {
    const detailA = deferred<SessionDetail>()
    const detailB = deferred<SessionDetail>()
    const proxiesA = deferred<AgentProxy[]>()
    const proxiesB = deferred<AgentProxy[]>()
    const id = ref('row-page-1')
    getClaudeSessionMock.mockImplementation((sessionID: string) =>
      sessionID === 'row-page-1' ? detailA.promise : detailB.promise,
    )
    listAgentProxiesMock.mockImplementationOnce(() => proxiesA.promise).mockImplementationOnce(() => proxiesB.promise)
    const { hold, scope } = mountHold(() => id.value)

    id.value = 'row-page-2'
    await nextTick()
    detailB.resolve(
      detailRow({
        id: 'row-page-2',
        cwd: '/b/x',
        interject: {
          enabled: true,
          local_session_id: 'row-local-b',
          state: 'running',
          hold_until: null,
          hold_notice_id: null,
        },
      }),
    )
    proxiesB.resolve([{ agent_id: 'ag-b', name: 'B', online: true, folders: ['/b'], running_sessions: 0 }])
    await flush()
    expect(hold.localSessionID.value).toBe('row-local-b')
    expect(hold.noteKey.value).toBe('')

    detailA.resolve(
      detailRow({
        id: 'row-page-1',
        cwd: '/a/x',
        interject: {
          enabled: true,
          local_session_id: 'row-local-a',
          state: 'running',
          hold_until: null,
          hold_notice_id: null,
        },
      }),
    )
    proxiesA.resolve([{ agent_id: 'ag-a', name: 'A', online: true, folders: ['/a'], running_sessions: 0 }])
    await flush()
    expect(hold.localSessionID.value).toBe('row-local-b')
    expect(hold.noteKey.value).toBe('')

    await hold.send('一句话')
    expect(sendInterjectionMock).toHaveBeenCalledWith(
      expect.objectContaining({ localSessionID: 'row-local-b', agentID: 'ag-b' }),
    )
    scope.stop()
  })

  it('页面传入已有详情时不重复请求详情，改用传入的详情状态', async () => {
    const detail = ref<SessionDetail | null>(null)
    const { hold, scope } = mountHold('row-page-1', { detail: () => detail.value })
    await flush()
    expect(getClaudeSessionMock).not.toHaveBeenCalled()
    expect(listAgentProxiesMock).toHaveBeenCalledTimes(1)
    expect(hold.available.value).toBe(false)

    detail.value = detailRow()
    await flush()
    expect(hold.available.value).toBe(true)
    expect(hold.localSessionID.value).toBe('row-local-7')
    expect(hold.noteKey.value).toBe('')
    scope.stop()
  })

  it('send 用的 agent_id 来自 pickFollowAgent，行 ID 用 local_session_id；成功后重拉', async () => {
    const { hold, toast, scope } = mountHold()
    await flush()
    const ok = await hold.send('  把测试跑完  ')
    expect(ok).toBe(true)
    expect(sendInterjectionMock).toHaveBeenCalledWith({
      localSessionID: 'row-local-7',
      agentID: 'ag-1',
      proxies,
      text: '把测试跑完',
    })
    expect(toast).not.toHaveBeenCalled()
    await flush()
    expect(getClaudeSessionMock).toHaveBeenCalledTimes(2)
    scope.stop()
  })

  it('服务器 409：toast 原话、返回 false（页面据此保留草稿）', async () => {
    sendInterjectionMock.mockRejectedValue(new ApiError(409, 'conflict', '这条对话已有一条插话在途，请稍等'))
    const { hold, toast, scope } = mountHold()
    await flush()
    const ok = await hold.send('一句话')
    expect(ok).toBe(false)
    expect(toast).toHaveBeenCalledWith('这条对话已有一条插话在途，请稍等')
    scope.stop()
  })

  it('未配对且要求签名（blocked）：toast 配对/HTTPS 提示，返回 false', async () => {
    sendInterjectionMock.mockRejectedValue(new InterjectBlockedError(true))
    const { hold, toast, scope } = mountHold()
    await flush()
    expect(await hold.send('一句话')).toBe(false)
    expect(toast).toHaveBeenCalledWith('sessions.chatNeedsHTTPS')

    sendInterjectionMock.mockRejectedValue(new InterjectBlockedError(false))
    expect(await hold.send('一句话')).toBe(false)
    expect(toast).toHaveBeenLastCalledWith('sessions.chatNeedsPairing')
    scope.stop()
  })
})