// 票 73 统一发话端点契约（计划 §2.1/§2.2/§2.6）：POST /agent/conversations/{id}/say。
// 只 mock 请求层：断言路径、请求体（text/model/effort/local_session_id 与两份
// 签名原样进体）、回应解析（route 封闭词、instruction 可空、缺失/未知 route
// 降级为空串）。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {},
}))

const { sayConversation } = await import('@/api/say')
const {
  sayRouteSchema,
  sayRouteSchemaLoose,
  sayResultSchema,
} = await import('@/api/conversationSchema')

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
  requestMock.mockResolvedValue({ data: { route: 'web_direct', instruction: null } })
})

describe('sayConversation（票 73 统一发话契约）', () => {
  it('POST /agent/conversations/{id}/say：请求体原样（text/model/effort/local_session_id/两份签名）', async () => {
    const sendAuth = { device_id: 'dev-1', ts: 1766233200, nonce: 'n-send', sig: 'c2VuZA==' }
    const interjectAuth = { device_id: 'dev-1', ts: 1766233201, nonce: 'n-interject', sig: 'aW50ZXJqZWN0' }
    const result = await sayConversation('conv-1', {
      text: '继续干活',
      model: 'opus',
      effort: 'low',
      local_session_id: 'local-1',
      send_auth: sendAuth,
      interject_auth: interjectAuth,
    })
    expect(requestMock).toHaveBeenCalledWith({
      method: 'POST',
      path: '/agent/conversations/conv-1/say',
      body: {
        text: '继续干活',
        model: 'opus',
        effort: 'low',
        local_session_id: 'local-1',
        send_auth: sendAuth,
        interject_auth: interjectAuth,
      },
      schema: expect.anything(),
    })
    expect(result).toEqual({ route: 'web_direct', instruction: null })
  })

  it('可选字段可省略：只有 text 时请求体也只有 text', async () => {
    await sayConversation('conv-2', { text: '你好' })
    expect(requestMock.mock.calls[0]![0].body).toEqual({ text: '你好' })
  })

  it('回应解析：四种 route 与 instruction 的 null/对象两种形态', async () => {
    for (const route of ['web_direct', 'web_resume', 'inbox', 'queued'] as const) {
      expect(sayResultSchema.parse({ route, instruction: null })).toEqual({ route, instruction: null })
    }
    expect(sayResultSchema.parse({ route: 'queued', instruction: instructionRow })).toEqual({
      route: 'queued',
      instruction: instructionRow,
    })
  })

  it('缺失/未知 route 降级为空串（不抛错）；缺失 instruction 按 null 收', () => {
    expect(sayResultSchema.parse({})).toEqual({ route: '', instruction: null })
    expect(sayResultSchema.parse({ route: 'some_future_route', instruction: null })).toEqual({
      route: '',
      instruction: null,
    })
    expect(sayResultSchema.parse({ route: 'inbox' })).toEqual({ route: 'inbox', instruction: null })
  })

  it('route 封闭词 schema：四词通过、未知词拒绝；宽松 schema 把未知词降为空串', () => {
    for (const route of ['web_direct', 'web_resume', 'inbox', 'queued']) {
      expect(sayRouteSchema.safeParse(route).success).toBe(true)
    }
    expect(sayRouteSchema.safeParse('unknown').success).toBe(false)
    expect(sayRouteSchemaLoose.parse('unknown')).toBe('')
    expect(sayRouteSchemaLoose.parse(undefined)).toBe('')
    expect(sayRouteSchemaLoose.parse('web_resume')).toBe('web_resume')
  })
})
