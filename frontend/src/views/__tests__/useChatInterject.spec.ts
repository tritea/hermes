// 插话组合式函数用例（票 67）：列表拉取用 interject.local_session_id、发送
// 请求形态（页面行 ID + agent_id + 签名信封）、未配对 toast 不发请求、
// instruction.updated 原地替换与未知 id 重拉、挂起提醒触发详情重拉、撤销
// 与结束等待。组合式函数在 effectScope 里直连（无组件树）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { Ref } from 'vue'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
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

vi.mock('@/api/agentInterject', () => ({ interject: vi.fn() }))
const interjectSendActual = vi.hoisted(() => ({
  fn: null as null | ((input: import('@/components/interjectSend').SendInterjectionInput) => Promise<unknown>),
}))
const sendInterjectionMock = vi.hoisted(() =>
  vi.fn((input: import('@/components/interjectSend').SendInterjectionInput) => interjectSendActual.fn?.(input)),
)
vi.mock('@/components/interjectSend', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/interjectSend')>()
  interjectSendActual.fn = actual.sendInterjection
  return { ...actual, sendInterjection: sendInterjectionMock }
})
vi.mock('@/api/endpoints', () => ({
  listInstructions: vi.fn(),
  cancelInstruction: vi.fn(),
  endNoticeHold: vi.fn(),
}))

// 签名判定截获：默认已配对放行；未配对用例再覆盖。
const commandAuthMock = vi.hoisted(() => vi.fn(async () => ({ device_id: 'dev-1', ts: 1, nonce: 'n', sig: 's' })))
const signingStateMock = vi.hoisted(() => vi.fn(async () => ({ proxyFP: 'fp', requireSigned: 'all', paired: true, blocked: false, needsHTTPS: false })))

vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock, proxySigningStateOf: signingStateMock }
})

const { interject } = await import('@/api/agentInterject')
const { cancelInstruction, endNoticeHold, listInstructions } = await import('@/api/endpoints')
const { StreamEventType } = await import('@/api/schema')
import type { Instruction, SessionDetail, StreamEvent } from '@/api/schema'
import { useChatInterject } from '@/views/useChatInterject'
import type { ChatInterjectDeps } from '@/views/useChatInterject'

const interjectMock = vi.mocked(interject)
const listInstructionsMock = vi.mocked(listInstructions)
const cancelInstructionMock = vi.mocked(cancelInstruction)
const endNoticeHoldMock = vi.mocked(endNoticeHold)

// instructionRow 造一条指令（本机行指令队列的条目）。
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

// interjectDetail 造一个可插话的只读跟随行详情；本机行 ID 与挂起提醒可换。
function interjectDetail(overrides: { localID?: string; enabled?: boolean; holdNoticeID?: string | null } = {}): SessionDetail {
  const { localID = 'row-local-1', enabled = true, holdNoticeID = 'notice-hold-1' } = overrides
  return {
    id: 'row-follow-1',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'agent',
    view_only: true,
    session_key: 'claude-key-a',
    queued_instructions: 0,
    created_at: '2026-12-20T09:00:00Z',
    interject: {
      enabled,
      local_session_id: enabled ? localID : null,
      state: enabled ? 'running' : null,
      hold_until: holdNoticeID === null ? null : '2026-12-20T10:05:00Z',
      hold_notice_id: enabled ? holdNoticeID : null,
    },
  } as SessionDetail
}

function depsOf(detail: Ref<SessionDetail | null>, refreshDetail = vi.fn()): ChatInterjectDeps {
  return {
    detail: () => detail.value,
    followTarget: () => ({ state: 'ready', agentId: 'ag-1', online: true }),
    proxies: () => [{ agent_id: 'ag-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0 }],
    chatReadOnly: () => true,
    t: (key: string) => key,
    toast: vi.fn(),
    refreshDetail: refreshDetail as unknown as () => Promise<void>,
  }
}

async function flush(): Promise<void> {
  await nextTick()
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

// mountInterject 在 effectScope 里装配组合式函数（watch/computed 需要
// 响应式上下文；无组件树）。
async function mountInterject(detail: Ref<SessionDetail | null>, refreshDetail = vi.fn()) {
  const deps = depsOf(detail, refreshDetail)
  const scope = effectScope()
  let api!: ReturnType<typeof useChatInterject>
  scope.run(() => {
    api = useChatInterject(deps)
  })
  await flush()
  return { api, deps, scope }
}

beforeEach(() => {
  for (const fn of [interjectMock, listInstructionsMock, cancelInstructionMock, endNoticeHoldMock, commandAuthMock]) {
    fn.mockReset()
  }
  sendInterjectionMock.mockClear()
  signingStateMock.mockReset()
  signingStateMock.mockResolvedValue({ proxyFP: 'fp', requireSigned: 'all', paired: true, blocked: false, needsHTTPS: false })
  listInstructionsMock.mockResolvedValue([])
  interjectMock.mockImplementation(async ({ text }) => instructionRow({ body: text }))
  commandAuthMock.mockResolvedValue({ device_id: 'dev-1', ts: 1, nonce: 'n', sig: 's' })
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('useChatInterject（票 67）', () => {
  it('列表拉取用的 ID 是 interject.local_session_id，不是页面行 ID；enabled=false 不拉', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api } = await mountInterject(detail)
    expect(listInstructionsMock).toHaveBeenCalledWith('row-local-1')
    expect(api.localSessionID.value).toBe('row-local-1')

    listInstructionsMock.mockClear()
    detail.value = interjectDetail({ enabled: false })
    await flush()
    expect(listInstructionsMock).not.toHaveBeenCalled()
    expect(api.localSessionID.value).toBe('')
    expect(api.items.value).toEqual([])
  })

  it('send：请求与签名载荷都用本机行 ID（不是页面行 ID）+ agent_id + text + 签名信封；返回的指令并入气泡', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api, deps } = await mountInterject(detail)
    await api.send('  记得跑一遍测试  ')
    expect(commandAuthMock).toHaveBeenCalledWith(expect.anything(), 'instruction.interject', {
      session_row_id: 'row-local-1',
      text: '记得跑一遍测试',
    })
    // 票 67 审查修复 4：请求的 session_id 与签名载荷同一个本机行 ID——两次
    // 解析之间若出现更新的本机行，服务器按页面行重解析会验签失败；发本机行
    // 服务器直接采用。
    expect(interjectMock).toHaveBeenCalledWith({
      session_id: 'row-local-1',
      agent_id: 'ag-1',
      text: '记得跑一遍测试',
      auth: { device_id: 'dev-1', ts: 1, nonce: 'n', sig: 's' },
    })
    expect(api.items.value.map((it) => it.id)).toEqual(['ins-1'])
    // 留话成功：成功序号 +1，父层据此通知输入框清空。
    expect(api.sentSeq.value).toBe(1)
    expect(deps.toast).not.toHaveBeenCalled()
  })

  // 票 69：201 就是最终状态——代理写进了收件箱 → 气泡直接是“已立即送达”
  // （delivered_via=inbox）；没写进去（退回 hook 通道，fallback_reason 只进
  // 服务器审计，网页看不到）→ 201 与票 67 同形，气泡仍按排队中显示。
  it('票 69：201 直接已送达（delivered_via=inbox）→ 气泡立即收下；退回（queued）→ 仍按票 67 排队显示', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api } = await mountInterject(detail)

    interjectMock.mockImplementation(async ({ text }) =>
      instructionRow({ id: 'ins-inbox-1', body: text, status: 'delivered', delivered_via: 'inbox', delivered_at: '2026-12-20T10:00:05Z' }))
    await api.send('马上办')
    expect(api.items.value.map((it) => it.status)).toEqual(['delivered'])
    expect(api.items.value.map((it) => it.deliveredVia)).toEqual(['inbox'])

    interjectMock.mockImplementation(async ({ text }) => instructionRow({ id: 'ins-queued-1', body: text }))
    await api.send('排着')
    expect(api.items.value.map((it) => it.status)).toEqual(['delivered', 'queued'])
    expect(api.items.value[1]!.deliveredVia).toBe('')
  })

  it('send 委托给 sendInterjection，传入的行 ID 是 interject.local_session_id', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api } = await mountInterject(detail)
    await api.send('一句话')
    expect(sendInterjectionMock).toHaveBeenCalledWith({
      localSessionID: 'row-local-1',
      agentID: 'ag-1',
      proxies: expect.any(Array),
      text: '一句话',
    })
  })

  it('未配对且要求签名（blocked）：toast 配对提示，不发请求', async () => {
    signingStateMock.mockResolvedValue({ proxyFP: 'fp', requireSigned: 'all', paired: false, blocked: true, needsHTTPS: false })
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api, deps } = await mountInterject(detail)
    await api.send('一句话')
    expect(deps.toast).toHaveBeenCalledWith('sessions.chatNeedsPairing')
    expect(interjectMock).not.toHaveBeenCalled()
  })

  it('非 HTTPS 的未配对：toast 换 HTTPS 提示', async () => {
    signingStateMock.mockResolvedValue({ proxyFP: 'fp', requireSigned: 'all', paired: false, blocked: true, needsHTTPS: true })
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api, deps } = await mountInterject(detail)
    await api.send('一句话')
    expect(deps.toast).toHaveBeenCalledWith('sessions.chatNeedsHTTPS')
    expect(interjectMock).not.toHaveBeenCalled()
  })

  it('send 失败：toast 服务端白话（有 ApiError.message），气泡不变，成功序号不动（草稿保留）', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api, deps } = await mountInterject(detail)
    const { ApiError } = await import('@/api/client')
    interjectMock.mockRejectedValue(new ApiError(409, 'conflict', '电脑没有回应，请稍后再试'))
    await api.send('一句话')
    expect(deps.toast).toHaveBeenCalledWith('电脑没有回应，请稍后再试')
    expect(api.items.value).toEqual([])
    expect(api.sentSeq.value).toBe(0)
  })

  it('instruction.updated：认识的 id 原地替换；不认识的 id 重拉列表', async () => {
    listInstructionsMock.mockResolvedValue([instructionRow()])
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api } = await mountInterject(detail)
    expect(api.items.value.map((it) => it.status)).toEqual(['queued'])

    api.onStreamEvent({
      seq: 2,
      type: StreamEventType.InstructionUpdated,
      ref_id: 'ins-1',
      payload: instructionRow({ status: 'delivered', delivered_via: 'turn_end', delivered_at: '2026-12-20T10:05:00Z' }),
      created_at: '2026-12-20T10:05:00Z',
    })
    await flush()
    expect(api.items.value.map((it) => it.status)).toEqual(['delivered'])
    expect(api.items.value.map((it) => it.deliveredVia)).toEqual(['turn_end'])
    expect(listInstructionsMock).toHaveBeenCalledTimes(1)

    api.onStreamEvent({
      seq: 3,
      type: StreamEventType.InstructionUpdated,
      ref_id: 'ins-unknown',
      payload: instructionRow({ id: 'ins-unknown' }),
      created_at: '2026-12-20T10:06:00Z',
    })
    await flush()
    expect(listInstructionsMock).toHaveBeenCalledTimes(2)
  })

  it('挂起提醒事件命中本机行或 hold_notice_id → 详情静默重拉；无关提醒不触发', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const refreshDetail = vi.fn()
    const { api } = await mountInterject(detail, refreshDetail)

    api.onStreamEvent({
      seq: 2,
      type: StreamEventType.NoticeCreated,
      ref_id: 'notice-hold-1',
      payload: { kind: 'turn_finished', session: { id: 'row-local-1' } },
      created_at: '2026-12-20T10:00:00Z',
    })
    await flush()
    expect(refreshDetail).toHaveBeenCalledTimes(1)

    api.onStreamEvent({
      seq: 3,
      type: StreamEventType.NoticeUpdated,
      ref_id: 'notice-hold-1',
      payload: { hold_ended_at: '2026-12-20T10:01:00Z' },
      created_at: '2026-12-20T10:01:00Z',
    })
    await flush()
    expect(refreshDetail).toHaveBeenCalledTimes(2)

    api.onStreamEvent({
      seq: 4,
      type: StreamEventType.NoticeUpdated,
      ref_id: 'notice-other',
      payload: { read_at: '2026-12-20T10:01:00Z' },
      created_at: '2026-12-20T10:01:00Z',
    })
    await flush()
    expect(refreshDetail).toHaveBeenCalledTimes(2)
  })

  it('revoke：成功后本地转已撤销；失败 toast 且保持原状态', async () => {
    listInstructionsMock.mockResolvedValue([instructionRow()])
    const detail = ref<SessionDetail | null>(interjectDetail())
    const { api, deps } = await mountInterject(detail)

    await api.revoke('ins-1')
    expect(cancelInstructionMock).toHaveBeenCalledWith('ins-1')
    expect(api.items.value.map((it) => it.status)).toEqual(['cancelled'])

    listInstructionsMock.mockResolvedValue([instructionRow()])
    api.items.value = [{ id: 'ins-2', text: '第二句', status: 'queued', deliveredVia: '', createdAt: '2026-12-20T10:00:00Z', deliverableAt: null }]
    cancelInstructionMock.mockRejectedValue(new Error('network down'))
    await api.revoke('ins-2')
    expect(deps.toast).toHaveBeenCalled()
    expect(api.items.value.map((it) => it.status)).toEqual(['queued'])
  })

  it('endHold：用详情里的 hold_notice_id 调 POST /notices/{id}/end 并重拉详情；无 ID 不发请求', async () => {
    const detail = ref<SessionDetail | null>(interjectDetail())
    const refreshDetail = vi.fn()
    const { api, deps } = await mountInterject(detail, refreshDetail)
    await api.endHold()
    expect(endNoticeHoldMock).toHaveBeenCalledWith('notice-hold-1')
    expect(refreshDetail).toHaveBeenCalled()
    expect(deps.toast).not.toHaveBeenCalled()

    endNoticeHoldMock.mockClear()
    detail.value = interjectDetail({ holdNoticeID: null })
    await flush()
    await api.endHold()
    expect(endNoticeHoldMock).not.toHaveBeenCalled()
  })
})
