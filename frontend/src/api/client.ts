// API 客户端（api.md 第 1 节包络、system-design 第 7 节登录态）：
// 统一带 Authorization 头，回应先过包络 schema 再过调用方的数据 schema；
// 401 时自动续期一次再重试原请求，并发 401 只续期一次（single-flight）。
// 续期失败按彻底掉线处理：清凭证并发出 auth.lost，由路由与实时装配接管。
// 204 无回应体的接口用 voidSchema，data 为 null 由调用方忽略。
import type { ZodType } from 'zod'
import { z } from 'zod'
import { envelopeSchema, pageMetaSchema } from '@/api/schema'
import type { PageMeta } from '@/api/schema'
import { clearTokens, getAccessToken, getRefreshToken, setTokens } from '@/api/storage'
import { emitAuthLost, emitAuthRecovered } from '@/api/authEvents'

export const API_BASE = '/api/v1'

// voidSchema 给 204 的调用方用：回应没有正文，data 为 null。
export const voidSchema = z.unknown()

// refreshInFlight 是进行中的续期 Promise：并发 401 共享同一次续期，
// 只有当它 settle 后仍未恢复才各自按掉线处理。
let refreshInFlight: Promise<boolean> | null = null

// ApiError 是业务失败：带 HTTP 状态、稳定错误码与服务端给用户的消息
// （api.md 第 2 节）。页面按 code 分支（如 request_not_pending），按
// message 直接展示。
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly retryAfter: number | null

  constructor(status: number, code: string, message: string, retryAfter: number | null = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
  }
}

export interface ApiResult<T> {
  data: T
  meta: PageMeta | null
}

export interface RequestOptions<T> {
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE'
  path: string
  schema: ZodType<T>
  body?: unknown
  // anonymous 的接口（注册、登录等）不带也不续期；缺省都要登录。
  anonymous?: boolean
}

// request 发一次 API 调用：401 → single-flight 续期 → 重试一次。
export async function request<T>(options: RequestOptions<T>): Promise<ApiResult<T>> {
  const first = await attempt(options)
  if (first.error !== null && first.error.status !== 401) throw first.error
  if (first.error === null) return { data: first.data as T, meta: first.meta }
  if (options.anonymous) throw first.error
  // 401：续期一次（并发共享），恢复则重试原请求，否则按 401 掉线。
  const recovered = await refreshOnce()
  if (!recovered) {
    clearTokens()
    emitAuthLost()
    throw first.error
  }
  const second = await attempt(options)
  if (second.error !== null) throw second.error
  return { data: second.data as T, meta: second.meta }
}

interface AttemptResult<T> {
  status: number
  data: T | null
  meta: PageMeta | null
  error: ApiError | null
}

// attempt 发一次带凭证的请求并解析包络：网络失败按 0 状态错误，
// 包络不合 schema 按 internal 解析失败处理（api.md 第 2 节）；204 没有
// 回应体，按无内容成功处理。
async function attempt<T>(options: RequestOptions<T>): Promise<AttemptResult<T>> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const token = options.anonymous ? null : getAccessToken()
  if (token !== null) headers.Authorization = `Bearer ${token}`
  let body: string | undefined
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(options.body)
  }
  let res: Response
  try {
    res = await fetch(`${API_BASE}${options.path}`, {
      method: options.method,
      headers,
      body,
    })
  } catch {
    return {
      status: 0,
      data: null,
      meta: null,
      error: new ApiError(0, 'network_error', '网络不可用，请稍后重试'),
    }
  }
  if (res.status === 204) {
    return { status: res.status, data: null, meta: null, error: null }
  }
  const parsed = envelopeSchema.safeParse(await res.json().catch(() => null))
  if (!parsed.success) {
    return {
      status: res.status,
      data: null,
      meta: null,
      error: new ApiError(res.status, 'internal', '服务回应格式异常'),
    }
  }
  const env = parsed.data
  if (!env.success || env.error !== null) {
    const code = env.error?.code ?? 'internal'
    const message = env.error?.message ?? '服务端错误'
    return {
      status: res.status,
      data: null,
      meta: readMeta(env.meta),
      error: new ApiError(res.status, code, message, readRetryAfter(env.meta)),
    }
  }
  const data = options.schema.safeParse(env.data)
  if (!data.success) {
    return {
      status: res.status,
      data: null,
      meta: readMeta(env.meta),
      error: new ApiError(res.status, 'internal', '服务回应格式异常'),
    }
  }
  return { status: res.status, data: data.data, meta: readMeta(env.meta), error: null }
}

// refreshOnce 续期一次：并发调用共享同一个 Promise（single-flight）。
// 成功存新凭证并发出 auth.recovered；彻底失败返回 false。
function refreshOnce(): Promise<boolean> {
  if (refreshInFlight !== null) return refreshInFlight
  const refreshToken = getRefreshToken()
  if (refreshToken === null) return Promise.resolve(false)
  refreshInFlight = doRefresh(refreshToken).finally(() => {
    refreshInFlight = null
  })
  return refreshInFlight
}

async function doRefresh(refreshToken: string): Promise<boolean> {
  let res: Response
  try {
    res = await fetch(`${API_BASE}/auth/refresh`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ refresh_token: refreshToken }),
    })
  } catch {
    return false
  }
  if (!res.ok) return false
  const parsed = envelopeSchema.safeParse(await res.json().catch(() => null))
  if (!parsed.success || !parsed.data.success) return false
  const tokens = parsed.data.data as { access_token?: unknown; refresh_token?: unknown }
  if (typeof tokens.access_token !== 'string' || typeof tokens.refresh_token !== 'string') {
    return false
  }
  setTokens(tokens.access_token, tokens.refresh_token)
  emitAuthRecovered()
  return true
}

// readRetryAfter 取 429 的 meta.retry_after（api.md 第 2 节），没有则 null。
function readRetryAfter(meta: unknown): number | null {
  if (meta !== null && typeof meta === 'object' && 'retry_after' in meta) {
    const value = (meta as { retry_after: unknown }).retry_after
    if (typeof value === 'number') return value
  }
  return null
}

function readMeta(meta: unknown): PageMeta | null {
  const parsed = pageMetaSchema.safeParse(meta)
  return parsed.success ? parsed.data : null
}
