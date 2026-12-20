// 共用发话函数用例（票 70）：签名载荷与请求体的行 ID 来自同一个入参
// （票 67 审查修复 4 的同类坑）；未配对且要求签名不发请求；未配对但助手
// 不要求签名不带 auth；ApiError 原样抛出。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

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

vi.mock('@/api/agentInterject', () => ({ interject: vi.fn() }))

const commandAuthMock = vi.hoisted(() => vi.fn())
const signingStateMock = vi.hoisted(() => vi.fn())

vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock, proxySigningStateOf: signingStateMock }
})

const { interject } = await import('@/api/agentInterject')
const { ApiError } = await import('@/api/client')
const { InterjectBlockedError, sendInterjection } = await import('@/components/interjectSend')
import type { AgentProxy, Instruction } from '@/api/schema'

const interjectMock = vi.mocked(interject)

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

const proxies: AgentProxy[] = [
  { agent_id: 'ag-other', name: '另一台', online: true, folders: ['D:/work'], running_sessions: 0 },
  { agent_id: 'ag-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0 },
]

const auth = { device_id: 'dev-1', ts: 1, nonce: 'n', sig: 's' }

beforeEach(() => {
  interjectMock.mockReset()
  interjectMock.mockResolvedValue(instructionRow())
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(auth)
  signingStateMock.mockReset()
  signingStateMock.mockResolvedValue({
    proxyFP: 'fp',
    requireSigned: 'all',
    paired: true,
    blocked: false,
    needsHTTPS: false,
  })
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('sendInterjection（票 70）', () => {
  it('请求体的 session_id 与签名载荷的 session_row_id 同为传入的 localSessionID', async () => {
    const result = await sendInterjection({
      localSessionID: 'row-local-9',
      agentID: 'ag-1',
      proxies,
      text: '记得跑一遍测试',
    })
    expect(signingStateMock).toHaveBeenCalledWith(proxies[1])
    expect(commandAuthMock).toHaveBeenCalledWith(expect.anything(), 'instruction.interject', {
      session_row_id: 'row-local-9',
      text: '记得跑一遍测试',
    })
    expect(interjectMock).toHaveBeenCalledWith({
      session_id: 'row-local-9',
      agent_id: 'ag-1',
      text: '记得跑一遍测试',
      auth,
    })
    const payload = commandAuthMock.mock.calls[0]![2] as { session_row_id: string }
    const body = interjectMock.mock.calls[0]![0]
    expect(body.session_id).toBe(payload.session_row_id)
    expect(body.session_id).toBe('row-local-9')
    expect(result.id).toBe('ins-1')
  })

  it('blocked：抛 InterjectBlockedError（带 needsHTTPS），不签名也不发请求', async () => {
    signingStateMock.mockResolvedValue({
      proxyFP: 'fp',
      requireSigned: 'all',
      paired: false,
      blocked: true,
      needsHTTPS: true,
    })
    await expect(
      sendInterjection({ localSessionID: 'row-local-9', agentID: 'ag-1', proxies, text: '一句话' }),
    ).rejects.toMatchObject({ needsHTTPS: true })
    await expect(
      sendInterjection({ localSessionID: 'row-local-9', agentID: 'ag-1', proxies, text: '一句话' }),
    ).rejects.toBeInstanceOf(InterjectBlockedError)
    expect(commandAuthMock).not.toHaveBeenCalled()
    expect(interjectMock).not.toHaveBeenCalled()
  })

  it('未配对但助手不要求签名：不带 auth 发请求', async () => {
    signingStateMock.mockResolvedValue({
      proxyFP: '',
      requireSigned: '',
      paired: false,
      blocked: false,
      needsHTTPS: false,
    })
    commandAuthMock.mockResolvedValue(undefined)
    await sendInterjection({ localSessionID: 'row-local-9', agentID: 'ag-1', proxies, text: '一句话' })
    expect(interjectMock).toHaveBeenCalledWith({
      session_id: 'row-local-9',
      agent_id: 'ag-1',
      text: '一句话',
    })
    expect('auth' in interjectMock.mock.calls[0]![0]).toBe(false)
  })

  it('服务器拒绝（ApiError）原样抛出', async () => {
    const err = new ApiError(409, 'conflict', '这条对话已有一条插话在途，请稍等')
    interjectMock.mockRejectedValue(err)
    await expect(
      sendInterjection({ localSessionID: 'row-local-9', agentID: 'ag-1', proxies, text: '一句话' }),
    ).rejects.toBe(err)
  })
})