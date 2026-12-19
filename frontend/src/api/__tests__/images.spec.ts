// 实时图片取图逻辑的用例（票 56，ADR-0015）：占位 JSON 的解析与本地校验、
// 按消息自带 id 直取（旧数据缺 id 才按 seq 兜底定位一次）、带进度的流式
// 取图、401 续期后重试、错误码原样透出。fetch 在测试里整体打桩（Node 的
// Response 支持流式 body），存储走真实 localStorage（jsdom 自带），先
// setTokens 避免走到续期分支之外。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/api/client'
import { imagePlaceholderOf, isImageMessage, fetchChatImage } from '@/api/images'
import { clearTokens, setTokens } from '@/api/storage'

// placeholderOf 合法占位（plan §2.1 的键序与取值；sha256 任意 64 位小写 hex）。
function placeholderText(overrides: Partial<Record<string, unknown>> = {}): string {
  return JSON.stringify({
    v: 1,
    sid: 'abc-123',
    line: '01234567-89ab-cdef-0123-456789abcdef',
    n: 0,
    w: 640,
    h: 480,
    bytes: 2048,
    type: 'image/png',
    sha256: 'a'.repeat(64),
    ...overrides,
  })
}

// jsonResponse 造一个包络 JSON 回应。
function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

// okEnvelope / errorEnvelope 是包络的两形态。
function okEnvelope(data: unknown): Response {
  return jsonResponse(200, { success: true, data, error: null, meta: null })
}

function errorEnvelope(status: number, code: string, message: string): Response {
  return jsonResponse(status, { success: false, data: null, error: { code, message }, meta: null })
}

// binaryResponse 造一个图片字节回应（Content-Length 驱动进度）。
function binaryResponse(bytes: number[], contentType = 'image/png', withLength = true): Response {
  const headers: Record<string, string> = { 'Content-Type': contentType }
  if (withLength) headers['Content-Length'] = String(bytes.length)
  return new Response(new Uint8Array(bytes), { status: 200, headers })
}

// messagesEnvelope 是兜底定位那一页（after=seq-1&limit=1 恰好命中该条）。
function messagesEnvelope(messages: Array<{ id: string; seq: number; content_type: string }>): Response {
  return okEnvelope({ messages, has_more: false })
}

const fetchMock = vi.fn<typeof fetch>()

beforeEach(() => {
  // 每例重置：失败用例没消费完的 once 回应不能漏进下一例。
  fetchMock.mockReset()
  setTokens('access-1', 'refresh-1')
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  clearTokens()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('imagePlaceholderOf（占位 JSON 解析与本地校验）', () => {
  it('合法占位解析出宽高与定位材料', () => {
    const p = imagePlaceholderOf(placeholderText())
    expect(p).not.toBeNull()
    expect(p?.w).toBe(640)
    expect(p?.h).toBe(480)
    expect(p?.sid).toBe('abc-123')
    expect(p?.type).toBe('image/png')
  })

  it('坏 JSON、版本不对、缺字段都返回 null（网页降级成占位卡）', () => {
    expect(imagePlaceholderOf('不是 JSON')).toBeNull()
    expect(imagePlaceholderOf(placeholderText({ v: 2 }))).toBeNull()
    expect(imagePlaceholderOf(JSON.stringify({ v: 1 }))).toBeNull()
  })

  it('定位材料不合契约的占位不收（sid 词汇、sha256 形态、负数尺寸）', () => {
    expect(imagePlaceholderOf(placeholderText({ sid: '../etc/passwd' }))).toBeNull()
    expect(imagePlaceholderOf(placeholderText({ sha256: 'short' }))).toBeNull()
    expect(imagePlaceholderOf(placeholderText({ w: -1 }))).toBeNull()
    expect(imagePlaceholderOf(placeholderText({ line: 'not-a-uuid' }))).toBeNull()
  })
})

describe('isImageMessage（图片消息识别）', () => {
  it('content_type=image 且占位可解析才是图片消息', () => {
    const msg = { content_type: 'image', text: placeholderText() }
    expect(isImageMessage(msg)).toBe(true)
    expect(isImageMessage({ content_type: 'text', text: placeholderText() })).toBe(false)
    expect(isImageMessage({ content_type: 'image', text: '坏占位' })).toBe(false)
  })
})

describe('fetchChatImage（按消息 id 取图，缺 id 才兜底定位）', () => {
  it('消息自带 id 时直取预览图，不再发定位请求；路径、鉴权头与 blob 都对', async () => {
    fetchMock.mockResolvedValueOnce(binaryResponse([1, 2, 3, 4, 5]))

    const blob = await fetchChatImage('sess-1', { id: 'm-1', seq: 5 }, 'preview')

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/sessions/sess-1/messages/m-1/image?variant=preview',
      expect.objectContaining({ headers: expect.objectContaining({ Authorization: 'Bearer access-1' }) }),
    )
    expect(blob.size).toBe(5)
    expect(blob.type).toBe('image/png')
  })

  it('variant=original 走原图路径；进度按 Content-Length 上报', async () => {
    fetchMock.mockResolvedValueOnce(binaryResponse([9, 8, 7]))

    const progress: Array<{ received: number; total: number | null }> = []
    const blob = await fetchChatImage('sess-1', { id: 'm-2', seq: 2 }, 'original', (p) => progress.push({ ...p }))

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/sessions/sess-1/messages/m-2/image?variant=original',
      expect.anything(),
    )
    expect(blob.size).toBe(3)
    expect(progress.at(-1)).toEqual({ received: 3, total: 3 })
  })

  it('消息缺 id（旧服务端）才按 seq 兜底定位一次', async () => {
    fetchMock
      .mockResolvedValueOnce(messagesEnvelope([{ id: 'm-7', seq: 7, content_type: 'image' }]))
      .mockResolvedValueOnce(binaryResponse([1]))

    const blob = await fetchChatImage('sess-1', { seq: 7 }, 'preview')

    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      '/api/v1/sessions/sess-1/messages?after=6&limit=1',
      expect.anything(),
    )
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      '/api/v1/sessions/sess-1/messages/m-7/image?variant=preview',
      expect.anything(),
    )
    expect(blob.size).toBe(1)
  })

  it('兜底定位不到消息（空页/seq 不符）直接失败，不发取图请求', async () => {
    fetchMock.mockResolvedValueOnce(messagesEnvelope([]))
    await expect(fetchChatImage('sess-1', { seq: 9 }, 'preview')).rejects.toMatchObject({ code: 'not_found' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('错误码原样透出（离线 409 agent_offline）', async () => {
    fetchMock
      .mockResolvedValueOnce(errorEnvelope(409, 'agent_offline', '远程助手不在线'))
      .mockResolvedValueOnce(binaryResponse([1]))

    const err = await fetchChatImage('sess-1', { id: 'm-3', seq: 3 }, 'preview').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).status).toBe(409)
    expect((err as ApiError).code).toBe('agent_offline')
  })

  it('图片请求 401 时续期一次再重试', async () => {
    fetchMock
      .mockResolvedValueOnce(errorEnvelope(401, 'unauthorized', '登录已过期'))
      .mockResolvedValueOnce(
        jsonResponse(200, { success: true, data: { access_token: 'access-2', refresh_token: 'refresh-2' }, error: null, meta: null }),
      )
      .mockResolvedValueOnce(binaryResponse([1]))

    const blob = await fetchChatImage('sess-1', { id: 'm-4', seq: 4 }, 'preview')

    expect(fetchMock).toHaveBeenCalledTimes(3)
    const refreshCall = fetchMock.mock.calls[1]
    expect(refreshCall?.[0]).toBe('/api/v1/auth/refresh')
    expect(blob.size).toBe(1)
    // 重试那一次带的是新 token。
    const retryInit = fetchMock.mock.calls[2]?.[1] as RequestInit
    expect((retryInit.headers as Record<string, string>).Authorization).toBe('Bearer access-2')
  })

  it('无 Content-Length 时进度 total 为 null；script 类媒体类型拒收', async () => {
    fetchMock.mockResolvedValueOnce(binaryResponse([1], 'image/png', false))

    const progress: Array<{ received: number; total: number | null }> = []
    const blob = await fetchChatImage('sess-1', { id: 'm-5', seq: 5 }, 'preview', (p) => progress.push({ ...p }))
    expect(blob.size).toBe(1)
    expect(progress.at(-1)).toEqual({ received: 1, total: null })

    fetchMock.mockResolvedValueOnce(binaryResponse([1], 'image/svg+xml'))
    await expect(fetchChatImage('sess-1', { id: 'm-6', seq: 6 }, 'preview')).rejects.toMatchObject({ code: 'unsupported_media_type' })
  })

  it('媒体类型走白名单：octet-stream 与缺失类型一律拒收，png/jpeg 等放行', async () => {
    fetchMock.mockResolvedValueOnce(binaryResponse([1], 'application/octet-stream'))
    await expect(fetchChatImage('sess-1', { id: 'm-8', seq: 8 }, 'preview')).rejects.toMatchObject({ code: 'unsupported_media_type' })

    // 服务端对非白名单类型回 octet-stream；响应头缺失时 fetchBlob 同样按
    // octet-stream 收——两条路都不能绕过。
    fetchMock.mockResolvedValueOnce(binaryResponse([1], ''))
    await expect(fetchChatImage('sess-1', { id: 'm-9', seq: 9 }, 'preview')).rejects.toMatchObject({ code: 'unsupported_media_type' })

    fetchMock.mockResolvedValueOnce(binaryResponse([1], 'image/jpeg'))
    await expect(fetchChatImage('sess-1', { id: 'm-10', seq: 10 }, 'preview')).resolves.toBeInstanceOf(Blob)
  })
})
