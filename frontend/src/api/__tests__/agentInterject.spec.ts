// 票 67 插话端点契约（规划 §1.1）：POST /agent/sessions/interject。
// 只 mock 请求层：断言路径、请求体（含可选 auth）与回应 schema 解析
// （与 agentFollow.spec 同一手法）。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {},
}))

const { interject, interjectRequestSchema, interjectResultSchema } = await import('@/api/agentInterject')

// 201 回应与收件箱建指令同形（InstructionView）。
const instructionRow = {
  id: 'ins-1',
  body: '记得跑一遍测试',
  status: 'queued',
  created_via: 'web',
  on_stop: true,
  on_prompt: false,
  created_at: '2026-12-20T10:00:00Z',
  delivered_at: null,
  delivered_via: '',
}

beforeEach(() => {
  requestMock.mockReset()
  requestMock.mockResolvedValue({ data: instructionRow })
})

describe('agentInterject（票 67 插话契约）', () => {
  it('不带 auth：POST /agent/sessions/interject，体为 session_id + agent_id + text；回应解出排队指令', async () => {
    const result = await interject({ session_id: 'row-page-1', agent_id: 'ag-1', text: '记得跑一遍测试' })
    expect(requestMock).toHaveBeenCalledWith({
      method: 'POST',
      path: '/agent/sessions/interject',
      body: { session_id: 'row-page-1', agent_id: 'ag-1', text: '记得跑一遍测试' },
      schema: expect.anything(),
    })
    expect(result).toEqual(instructionRow)
    expect(result.status).toBe('queued')
    expect(result.on_stop).toBe(true)
    expect(result.on_prompt).toBe(false)
  })

  it('带 auth：签名信封原样进请求体', async () => {
    const auth = { device_id: 'dev-1', ts: 1766233200, nonce: 'n-1', sig: 'c2ln' }
    await interject({ session_id: 'row-page-1', agent_id: 'ag-1', text: '一句话', auth })
    expect(requestMock.mock.calls[0]![0].body).toEqual({
      session_id: 'row-page-1',
      agent_id: 'ag-1',
      text: '一句话',
      auth,
    })
  })

  it('请求 schema 提前收口：空 session_id/agent_id/text 拒绝；auth 形状不全拒绝', () => {
    expect(interjectRequestSchema.safeParse({ session_id: '', agent_id: 'ag-1', text: 'x' }).success).toBe(false)
    expect(interjectRequestSchema.safeParse({ session_id: 'r', agent_id: '', text: 'x' }).success).toBe(false)
    expect(interjectRequestSchema.safeParse({ session_id: 'r', agent_id: 'a', text: '' }).success).toBe(false)
    expect(
      interjectRequestSchema.safeParse({ session_id: 'r', agent_id: 'a', text: 'x', auth: { device_id: 'd' } }).success,
    ).toBe(false)
    expect(
      interjectRequestSchema.safeParse({
        session_id: 'r',
        agent_id: 'a',
        text: 'x',
        auth: { device_id: 'd', ts: 1, nonce: 'n', sig: 's' },
      }).success,
    ).toBe(true)
  })

  it('回应 schema：旧服务端缺 on_stop/on_prompt 按默认收；坏回应解析失败', () => {
    expect(
      interjectResultSchema.parse({ ...instructionRow, on_stop: undefined, on_prompt: undefined }),
    ).toEqual(expect.objectContaining({ on_stop: true, on_prompt: false }))
    expect(interjectResultSchema.safeParse({ id: 'ins-2' }).success).toBe(false)
  })
})
