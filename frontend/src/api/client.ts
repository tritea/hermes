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
import { isStepUpError, resolveStepUp, shouldInterceptStepUp } from '@/api/stepUpGate'

export const API_BASE = '/api/v1'

// voidSchema 给 204 的调用方用：回应没有正文，data 为 null。
export const voidSchema = z.unknown()

// refreshInFlight 是进行中的续期 Promise：并发 401 共享同一次续期，
// 只有当它 settle 后仍未恢复才各自按掉线处理。
let refreshInFlight: Promise<boolean> | null = null

// stepUpCancelled 是用户取消或验证失败时的友好错误：保留原状态与错误码，
// 换一句用户能理解的话，避免把后端的 403/429 原文直接弹给用户。
function stepUpCancelled(error: ApiError): ApiError {
  return new ApiError(
    error.status,
    error.code,
    '需要先完成邮箱安全验证才能继续',
    error.retryAfter,
    error.meta,
  )
}

// ApiError 是业务失败：带 HTTP 状态、稳定错误码与服务端给用户的消息
// （api.md 第 2 节）。页面按 code 分支（如 request_not_pending），按
// message 直接展示。
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly retryAfter: number | null
  // meta 是错误回应里的原始附加信息（api.md 第 2 节）：异地登录验证
  // （票 25）的 challenge_token/from_region/to_region 从这里取。
  readonly meta: Record<string, unknown> | null

  constructor(
    status: number,
    code: string,
    message: string,
    retryAfter: number | null = null,
    meta: Record<string, unknown> | null = null,
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
    this.meta = meta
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

// request 发一次 API 调用：401 → single-flight 续期 → 重试一次；
// 403 step_up_required / 429 step_up_locked → 打开邮箱安全验证弹窗，
// 验证通过后自动重试原请求一次（用户不用重填表单或重发消息）。
export async function request<T>(options: RequestOptions<T>): Promise<ApiResult<T>> {
  const first = await attempt(options)
  if (first.error === null) return { data: first.data as T, meta: first.meta }
  if (isStepUpError(first.error) && shouldInterceptStepUp(options.path, options.anonymous)) {
    const unlocked = await resolveStepUp(first.error)
    if (!unlocked) throw stepUpCancelled(first.error)
    const retried = await attempt(options)
    if (retried.error !== null) throw retried.error
    return { data: retried.data as T, meta: retried.meta }
  }
  // 匿名接口（注册、登录等）带回的 401 是业务失败，不触发续期。
  if (options.anonymous) throw first.error
  if (first.error.status !== 401) throw first.error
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

// BlobProgress 是流式读二进制的进度：total 取响应的 Content-Length，
// 服务端没给（分块流式）时为 null，进度条按不定长形态处理。
export interface BlobProgress {
  received: number
  total: number | null
}

export interface FetchBlobOptions {
  // accept 是请求的 Accept 头（CSV 导出与图片取图各自声明）。
  accept?: string
  // onProgress 给出时按读到的块上报进度；不给则一次读完不上报。
  onProgress?: (p: BlobProgress) => void
  // maxBytes 是内存防御上限：超过即中止读取并抛 413 payload_too_large
  // （服务端有自己的上限，这里是客户端的双保险）。
  maxBytes?: number
}

// blobErrorOf 把一次失败回应折成 ApiError：错误回应是包络 JSON，取稳定
// 错误码与说明；解析不出按 internal。
async function blobErrorOf(res: Response): Promise<ApiError> {
  const env = envelopeSchema.safeParse(await res.json().catch(() => null))
  const code = env.success && env.data.error !== null ? env.data.error.code : 'internal'
  const message =
    env.success && env.data.error !== null && env.data.error.message !== ''
      ? env.data.error.message
      : '服务端错误'
  return new ApiError(res.status, code, message)
}

// fetchBlob 拉一个二进制资源为 blob（票 56 起为通用入口）：带 Authorization
// 头，401 按 request() 同一条链路续期一次再重试，403 step_up_required /
// 429 step_up_locked 交验证弹窗、通过后重试一次（与 request() 同一语义）；
// 其余失败抛 ApiError，页面按稳定错误码分支。
export async function fetchBlob(path: string, options: FetchBlobOptions = {}): Promise<Blob> {
  const { accept = '*/*', onProgress, maxBytes } = options
  const fetchOnce = async (): Promise<Response> => {
    const headers: Record<string, string> = { Accept: accept }
    const token = getAccessToken()
    if (token !== null) headers.Authorization = `Bearer ${token}`
    return fetch(`${API_BASE}${path}`, { method: 'GET', headers })
  }
  const fetchWithRefresh = async (): Promise<Response> => {
    const first = await fetchOnce().catch(() => null)
    if (first === null) throw new ApiError(0, 'network_error', '网络不可用，请稍后重试')
    if (first.status !== 401) return first
    const recovered = await refreshOnce()
    if (!recovered) {
      clearTokens()
      emitAuthLost()
      throw new ApiError(first.status, 'unauthorized', '登录已过期，请重新登录')
    }
    const retried = await fetchOnce().catch(() => null)
    if (retried === null) throw new ApiError(0, 'network_error', '网络不可用，请稍后重试')
    return retried
  }
  let res = await fetchWithRefresh()
  if (!res.ok) {
    const error = await blobErrorOf(res)
    // 与 request() 相同：验证接口自身等路径不拦截（shouldInterceptStepUp），
    // 验证通过后重试一次原请求，用户取消/失败给出友好说明。
    if (isStepUpError(error) && shouldInterceptStepUp(path, undefined)) {
      const unlocked = await resolveStepUp(error)
      if (!unlocked) throw stepUpCancelled(error)
      res = await fetchWithRefresh()
      if (!res.ok) throw await blobErrorOf(res)
    } else {
      throw error
    }
  }
  const lengthHeader = res.headers.get('Content-Length')
  const total = lengthHeader !== null && lengthHeader !== '' ? Number(lengthHeader) : null
  const chunks: Uint8Array[] = []
  let received = 0
  if (res.body !== null) {
    const reader = res.body.getReader()
    for (;;) {
      const step = await reader.read()
      if (step.done) break
      if (step.value.length === 0) continue
      received += step.value.length
      if (maxBytes !== undefined && received > maxBytes) {
        await reader.cancel().catch(() => undefined)
        throw new ApiError(413, 'payload_too_large', '内容太大了，处理不了')
      }
      chunks.push(step.value)
      onProgress?.({ received, total })
    }
  }
  return new Blob(chunks as BlobPart[], { type: res.headers.get('Content-Type') ?? 'application/octet-stream' })
}

// requestBlob 拉一个二进制资源（P2-01 的 CSV 导出）：带 Authorization 头，
// 401 时续期一次再重试；成功返回 Blob（调用方负责触发下载），失败抛
// ApiError（错误码取包络，非 JSON 回应按 internal）。进度与上限由
// fetchBlob 的调用方按需声明，这里保持既有行为（一次读完、不上报）。
export function requestBlob(path: string): Promise<Blob> {
  return fetchBlob(path, { accept: 'text/csv, */*' })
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
      error: new ApiError(res.status, code, message, readRetryAfter(env.meta), readRawMeta(env.meta)),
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

// readRawMeta 原样保留错误回应的 meta：页面按稳定键读取（如异地登录的
// challenge_token）。不是对象的 meta 按 null。
function readRawMeta(meta: unknown): Record<string, unknown> | null {
  if (meta !== null && typeof meta === 'object' && !Array.isArray(meta)) {
    return meta as Record<string, unknown>
  }
  return null
}
