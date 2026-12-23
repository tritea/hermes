// 票 78 的 verify 请求体契约：不勾（缺省 0）不带 remember_days 键——请求
// 体与现状字节一致；勾 N 天带 remember_days。只 mock 请求层，断言拼出的
// 请求体。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {
    constructor(
      public status: number,
      public code: string,
      message: string,
    ) {
      super(message)
    }
  },
}))

const { verifyStepUpCode } = await import('@/api/endpoints')

function bodyOf(callIndex = 0): Record<string, unknown> {
  return requestMock.mock.calls[callIndex]![0].body as Record<string, unknown>
}

beforeEach(() => {
  requestMock.mockReset()
  requestMock.mockResolvedValue({
    data: { required: true, unlocked: true, expires_at: null, locked_until: null, retry_after: 0 },
  })
})

describe('step-up verify 请求体（票 78）', () => {
  it('不勾（缺省 0）不带 remember_days 键，请求体与现状一致', async () => {
    await verifyStepUpCode('123456')
    expect(bodyOf()).toEqual({ code: '123456' })
    expect('remember_days' in bodyOf()).toBe(false)

    await verifyStepUpCode('123456', 0)
    expect(bodyOf(1)).toEqual({ code: '123456' })
    expect('remember_days' in bodyOf(1)).toBe(false)
  })

  it('勾 7 天带 remember_days: 7', async () => {
    await verifyStepUpCode('123456', 7)
    expect(bodyOf()).toEqual({ code: '123456', remember_days: 7 })
  })

  it('勾 1 天带 remember_days: 1', async () => {
    await verifyStepUpCode('654321', 1)
    expect(bodyOf()).toEqual({ code: '654321', remember_days: 1 })
  })
})
