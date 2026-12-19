// API 客户端的单元用例：401 单飞续期（并发只续一次并各自重试）、续期
// 失败清凭证并广播 auth.lost、包络错误映射、204 无正文、429 retry_after。
// fetch 用 vi.stubGlobal 注入；localStorage 用 jsdom 真实例。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'

// 每个用例重新 import 客户端模块：resetModules 保证 single-flight 的
// 模块级 refreshInFlight 状态互不串扰。
import type { ApiError } from '@/api/client'

function okEnvelope(data: unknown, meta: unknown = null): unknown {
  return { success: true, data, error: null, meta }
}

function errEnvelope(code: string, message: string, meta: unknown = null): unknown {
  return { success: false, data: null, error: { code, message }, meta }
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(typeof body === 'string' ? body : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

interface Call {
  method: string
  url: string
  authorization: string
}

// route 客户端 fetch mock：按 URL 与当前 Authorization 决定回应，并记账。
function stubFetch(handler: (call: Call) => Response | Promise<Response>): { calls: Call[] } {
  const calls: Call[] = []
  const impl = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const headers = new Headers(init?.headers)
    const call: Call = {
      method: init?.method ?? 'GET',
      url: String(input),
      authorization: headers.get('Authorization') ?? '',
    }
    calls.push(call)
    return handler(call)
  }
  vi.stubGlobal('fetch', vi.fn(impl))
  return { calls }
}

async function freshClient(): Promise<typeof import('@/api/client')> {
  vi.resetModules()
  return import('@/api/client')
}

describe('api client', () => {
  beforeEach(() => {
    window.localStorage.clear()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('并发 401 只续期一次，随后各自带新令牌重试', async () => {
    const { calls } = stubFetch((call) => {
      if (call.url.endsWith('/auth/refresh')) {
        return jsonResponse(200, okEnvelope({ access_token: 'a2', refresh_token: 'r2' }))
      }
      if (call.url.endsWith('/requests')) {
        return call.authorization === 'Bearer a1'
          ? jsonResponse(401, errEnvelope('unauthorized', '请先登录'))
          : jsonResponse(200, okEnvelope({ items: [] }, { total: 0, page: 1, limit: 20 }))
      }
      throw new Error(`unexpected ${call.url}`)
    })
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const client = await freshClient()

    const schema = z.unknown()
    const [first, second] = await Promise.all([
      client.request({ method: 'GET', path: '/requests', schema }),
      client.request({ method: 'GET', path: '/requests', schema }),
    ])

    const refreshCalls = calls.filter((c) => c.url.endsWith('/auth/refresh'))
    expect(refreshCalls).toHaveLength(1)
    const retried = calls.filter((c) => c.url.endsWith('/requests') && c.authorization === 'Bearer a2')
    expect(retried).toHaveLength(2)
    expect(storage.getAccessToken()).toBe('a2')
    expect(first.data).toEqual({ items: [] })
    expect(second.meta?.limit).toBe(20)
  })

  it('续期失败：抛 401、清凭证、广播 auth.lost', async () => {
    stubFetch((call) => {
      if (call.url.endsWith('/auth/refresh')) return jsonResponse(401, errEnvelope('unauthorized', '凭证无效'))
      return jsonResponse(401, errEnvelope('unauthorized', '请先登录'))
    })
    // 先 reset 再注册监听：保证监听的是 client 实际引用的那份 authEvents。
    const client = await freshClient()
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const authEvents = await import('@/api/authEvents')
    const lost = vi.fn()
    authEvents.onAuthLost(lost)

    const err = await client
      .request({ method: 'GET', path: '/requests', schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err).not.toBeNull()
    expect(err?.status).toBe(401)
    expect(storage.getAccessToken()).toBeNull()
    expect(lost).toHaveBeenCalledTimes(1)
  })

  it('匿名接口 401 不触发续期', async () => {
    const { calls } = stubFetch(() => jsonResponse(401, errEnvelope('invalid_credentials', '邮箱或密码不正确')))
    const client = await freshClient()

    const err = await client
      .request({
        method: 'POST',
        path: '/auth/login',
        body: { email: 'a@b.c', password: 'x' },
        schema: z.unknown(),
        anonymous: true,
      })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.code).toBe('invalid_credentials')
    expect(calls.some((c) => c.url.endsWith('/auth/refresh'))).toBe(false)
  })

  it('业务错误按 code/message 冒出，409 冲突可被上层分支', async () => {
    stubFetch(() => jsonResponse(409, errEnvelope('request_not_pending', '请求已经结束，不再接受决策')))
    const client = await freshClient()

    const err = await client
      .request({ method: 'POST', path: '/requests/x/decision', body: { type: 'allow' }, schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err).toBeInstanceOf(Error)
    expect(err?.status).toBe(409)
    expect(err?.code).toBe('request_not_pending')
    expect(err?.message).toBe('请求已经结束，不再接受决策')
  })

  it('429 带 meta.retry_after 时解析出秒数', async () => {
    stubFetch(() => jsonResponse(429, errEnvelope('rate_limited', '触发频率限制', { retry_after: 42 })))
    const client = await freshClient()

    const err = await client
      .request({ method: 'GET', path: '/tokens', schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.code).toBe('rate_limited')
    expect(err?.retryAfter).toBe(42)
  })

  it('403 step_up_required 验证通过后自动重试原请求一次', async () => {
    let guardedCalls = 0
    stubFetch((call) => {
      if (call.url.endsWith('/tokens')) {
        guardedCalls += 1
        if (guardedCalls === 1) return jsonResponse(403, errEnvelope('step_up_required', '请先完成邮箱安全验证'))
        return jsonResponse(201, okEnvelope({ id: 't1' }))
      }
      throw new Error(`unexpected ${call.url}`)
    })
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const client = await freshClient()
    // client 与 gate 取自同一次模块注册表：注册的解析器会被 client 看到。
    const gate = await import('@/api/stepUpGate')
    const resolver = vi.fn(async () => true)
    gate.setStepUpResolver(resolver)

    const result = await client.request({ method: 'POST', path: '/tokens', body: { name: 'x' }, schema: z.unknown() })

    expect(resolver).toHaveBeenCalledTimes(1)
    // 验证通过后只重试一次。
    expect(guardedCalls).toBe(2)
    expect(result.data).toEqual({ id: 't1' })
  })

  it('取消邮箱安全验证：原请求以友好消息失败，不重试', async () => {
    let guardedCalls = 0
    stubFetch((call) => {
      if (call.url.endsWith('/tokens')) {
        guardedCalls += 1
        return jsonResponse(403, errEnvelope('step_up_required', '请先完成邮箱安全验证'))
      }
      throw new Error(`unexpected ${call.url}`)
    })
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const client = await freshClient()
    const gate = await import('@/api/stepUpGate')
    gate.setStepUpResolver(async () => false)

    const err = await client
      .request({ method: 'POST', path: '/tokens', body: { name: 'x' }, schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.code).toBe('step_up_required')
    expect(err?.message).toContain('邮箱安全验证')
    // 用户取消后不得自动重试。
    expect(guardedCalls).toBe(1)
  })

  it('验证接口自身的 403 不进入弹窗拦截', async () => {
    stubFetch(() => jsonResponse(403, errEnvelope('step_up_required', '请先完成邮箱安全验证')))
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const client = await freshClient()
    const gate = await import('@/api/stepUpGate')
    const resolver = vi.fn(async () => true)
    gate.setStepUpResolver(resolver)

    const err = await client
      .request({ method: 'POST', path: '/auth/step-up/verify', body: { code: '123456' }, schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.status).toBe(403)
    expect(resolver).not.toHaveBeenCalled()
  })

  it('204 无回应体按成功处理，data 为 null', async () => {
    const { client } = await stubAndImport()
    const result = await client.request({ method: 'DELETE', path: '/tokens/t1', schema: client.voidSchema })
    expect(result.data).toBeNull()
  })

  it('回应不是合法包络时报 internal，不把原文抛给页面', async () => {
    stubFetch(() => jsonResponse(200, '不是 JSON'))
    const client = await freshClient()

    const err = await client
      .request({ method: 'GET', path: '/requests', schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.code).toBe('internal')
  })

  it('网络不可用报 network_error', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('fetch failed')
      }),
    )
    const client = await freshClient()

    const err = await client
      .request({ method: 'GET', path: '/requests', schema: z.unknown() })
      .then(() => null)
      .catch((e: ApiError) => e)

    expect(err?.code).toBe('network_error')
  })
})

// stubAndImport 组合出带 204 通道的客户端与 mock。
async function stubAndImport(): Promise<{ client: typeof import('@/api/client') }> {
  stubFetch((call) => {
    if (call.method === 'DELETE') return new Response(null, { status: 204 })
    throw new Error(`unexpected ${call.url}`)
  })
  const storage = await import('@/api/storage')
  storage.setTokens('a1', 'r1')
  const client = await freshClient()
  return { client }
}

describe('fetchBlob（票 56 起的通用二进制入口）', () => {
  it('带 Authorization 取 blob 并按块上报进度（total 取 Content-Length）', async () => {
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const { fetchBlob } = await freshClient()
    stubFetch((call) => {
      if (call.url.endsWith('/files/blob')) {
        expect(call.authorization).toBe('Bearer a1')
        return new Response(new Uint8Array([1, 2, 3]), {
          status: 200,
          headers: { 'Content-Type': 'image/png', 'Content-Length': '3' },
        })
      }
      throw new Error(`unexpected ${call.url}`)
    })

    const progress: Array<{ received: number; total: number | null }> = []
    const blob = await fetchBlob('/files/blob', { accept: 'image/*', onProgress: (p) => progress.push({ ...p }) })

    expect(blob.size).toBe(3)
    expect(blob.type).toBe('image/png')
    expect(progress.at(-1)).toEqual({ received: 3, total: 3 })
  })

  it('超过 maxBytes 中止读取并抛 413 payload_too_large', async () => {
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const { fetchBlob } = await freshClient()
    stubFetch((call) => {
      if (call.url.endsWith('/files/big')) {
        return new Response(new Uint8Array([9, 9, 9, 9]), { status: 200, headers: { 'Content-Type': 'application/octet-stream' } })
      }
      throw new Error(`unexpected ${call.url}`)
    })

    const err = await fetchBlob('/files/big', { maxBytes: 2 }).catch((e: unknown) => e)
    expect((err as ApiError).status).toBe(413)
    expect((err as ApiError).code).toBe('payload_too_large')
  })
})

describe('fetchBlob 的邮箱安全验证（票 56 审查：与 request() 同一条链路）', () => {
  it('403 step_up_required 验证通过后自动重试一次', async () => {
    let calls = 0
    stubFetch((call) => {
      if (call.url.endsWith('/files/blob')) {
        calls += 1
        if (calls === 1) return jsonResponse(403, errEnvelope('step_up_required', '请先完成邮箱安全验证'))
        return new Response(new Uint8Array([1]), { status: 200, headers: { 'Content-Type': 'image/png' } })
      }
      throw new Error(`unexpected ${call.url}`)
    })
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const { fetchBlob } = await freshClient()
    const gate = await import('@/api/stepUpGate')
    const resolver = vi.fn(async () => true)
    gate.setStepUpResolver(resolver)

    const blob = await fetchBlob('/files/blob')

    expect(resolver).toHaveBeenCalledTimes(1)
    expect(calls).toBe(2)
    expect(blob.size).toBe(1)
  })

  it('取消验证：以友好消息失败，不重试', async () => {
    let calls = 0
    stubFetch((call) => {
      if (call.url.endsWith('/files/blob')) {
        calls += 1
        return jsonResponse(403, errEnvelope('step_up_required', '请先完成邮箱安全验证'))
      }
      throw new Error(`unexpected ${call.url}`)
    })
    const storage = await import('@/api/storage')
    storage.setTokens('a1', 'r1')
    const { fetchBlob } = await freshClient()
    const gate = await import('@/api/stepUpGate')
    gate.setStepUpResolver(vi.fn(async () => false))

    // catch 返回联合类型（Blob | ApiError）：显式收窄成 ApiError 再断言。
    const err = (await fetchBlob('/files/blob').catch((e: unknown) => e)) as ApiError

    expect(err.code).toBe('step_up_required')
    // 用户能看懂的说明与取消通道（不把后端原文弹出来）。
    expect(err.message).toBe('需要先完成邮箱安全验证才能继续')
    expect(calls).toBe(1)
  })
})
