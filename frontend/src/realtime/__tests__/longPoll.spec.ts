// 长轮询循环的单元用例（工单 12）：假计时器驱动的退避、暂停/恢复、
// cursor 续传与 401 停止。fetch 用注入的 mock，文档与网络状态用 jsdom。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { startLongPoll } from '@/realtime/longPoll'
import type { StreamEvent } from '@/api/schema'

function flushTurns(): Promise<void> {
  let turns: Promise<void> = Promise.resolve()
  for (let i = 0; i < 20; i += 1) {
    turns = turns.then(() => Promise.resolve())
  }
  return turns
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function eventsEnvelope(events: StreamEvent[], cursor: number): Response {
  return jsonResponse(200, { success: true, data: { events, cursor }, error: null, meta: null })
}

function event(seq: number, type: string): StreamEvent {
  return { seq, type, ref_id: 'ref-1', payload: { k: 'v' }, created_at: '2026-01-01T00:00:00Z' }
}

// hangUntilAborted 返回一个只在 signal 中止时 reject 的 fetch 实现：
// 模拟挂起中的长轮询（服务端最多 25 秒才回）。
function hangUntilAborted(): ReturnType<typeof vi.fn> {
  return vi.fn((_url: string | URL, init?: RequestInit) => new Promise<Response>((_resolve, reject) => {
    init?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
  }))
}

function setHidden(value: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, value })
}

function setOnline(value: boolean): void {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value })
}

function urlOf(mock: ReturnType<typeof vi.fn>, index: number): string {
  const call = mock.mock.calls[index]
  return typeof call?.[0] === 'string' ? call[0] : String(call?.[0] ?? '')
}

describe('longPoll loop', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    setHidden(false)
    setOnline(true)
  })

  afterEach(() => {
    vi.useRealTimers()
    delete (document as unknown as { hidden?: boolean }).hidden
    delete (navigator as unknown as { onLine?: boolean }).onLine
  })

  it('dispatches events by order and continues with returned cursor', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(eventsEnvelope([event(1, 'request.created'), event(2, 'session.updated')], 2))
      .mockResolvedValueOnce(eventsEnvelope([], 2))
      .mockResolvedValueOnce(eventsEnvelope([event(3, 'notice.created')], 3))
      .mockImplementationOnce((_url: string | URL, init?: RequestInit) => new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
      }))
    const dispatched: Array<{ seq: number; replay: boolean }> = []
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: (ev, replay = false) => dispatched.push({ seq: ev.seq!, replay }),
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    // 事件按返回顺序逐条分发；首次游标从 0 开始，先以 wait=0 追平历史
    // 存量（标 replay），追到空页后再进入 wait=25 的正常长轮询。
    expect(dispatched).toEqual([
      { seq: 1, replay: true },
      { seq: 2, replay: true },
      { seq: 3, replay: false },
    ])
    expect(urlOf(fetchMock, 0)).toContain('cursor=0&wait=0')
    expect(urlOf(fetchMock, 1)).toContain('cursor=2&wait=0')
    // 空页结束补数据：继续用 2 询问；拿到第三页后新请求带 cursor=3。
    expect(urlOf(fetchMock, 2)).toContain('cursor=2&wait=25')
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({ headers: { Authorization: 'Bearer tok' } })

    await flushTurns()
    // 补数据结束后的第一轮正常长轮询就拿到新事件（第三页），下一轮带 cursor=3。
    expect(urlOf(fetchMock, 3)).toContain('cursor=3&wait=25')

    // 最后一轮挂在服务端（模拟 25 秒等待），stop 后不再有新请求。
    expect(fetchMock).toHaveBeenCalledTimes(4)
    handle.stop()
    await handle.done
    expect(fetchMock).toHaveBeenCalledTimes(4)
  })
  it('backs off exponentially from 1s up to 30s after failures', async () => {
    const fetchMock = vi.fn().mockRejectedValue(new TypeError('network down'))
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // 退避序列 1s、2s、4s：不到点不重试，到点立即重试。
    await vi.advanceTimersByTimeAsync(999)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1999)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1)
    expect(fetchMock).toHaveBeenCalledTimes(3)

    // 4s、8s、16s 之后封顶 30s：推进 29s 不动，30s 必动。
    for (const gap of [4, 8, 16]) {
      await vi.advanceTimersByTimeAsync(gap * 1000)
    }
    expect(fetchMock).toHaveBeenCalledTimes(6)
    await vi.advanceTimersByTimeAsync(29_000)
    expect(fetchMock).toHaveBeenCalledTimes(6)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(fetchMock).toHaveBeenCalledTimes(7)
    await vi.advanceTimersByTimeAsync(29_000)
    expect(fetchMock).toHaveBeenCalledTimes(7)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(fetchMock).toHaveBeenCalledTimes(8)

    handle.stop()
    await handle.done
  })

  it('pauses while the page is hidden and resumes on visibilitychange', async () => {
    const fetchMock = hangUntilAborted()
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // 页面隐藏：打断在途请求，循环转入等待，不再发起新请求。
    setHidden(true)
    document.dispatchEvent(new Event('visibilitychange'))
    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // 等待期间时间流逝也不发请求；恢复可见后立即以原 cursor 继续。
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    setHidden(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(urlOf(fetchMock, 1)).toContain('cursor=0&wait=0')

    handle.stop()
    await handle.done
  })

  it('pauses while offline and resumes when the network returns', async () => {
    const fetchMock = hangUntilAborted()
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    setOnline(false)
    window.dispatchEvent(new Event('offline'))
    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    setOnline(true)
    window.dispatchEvent(new Event('online'))
    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(2)

    handle.stop()
    await handle.done
  })

  it('stops on 401 and never issues another request', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse(401, { success: false, data: null, error: { code: 'unauthorized', message: '登录已过期' }, meta: null }),
    )
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fetchMock).toHaveBeenCalledTimes(1)

    handle.stop()
    await handle.done
  })

  it('stops immediately when there is no token', async () => {
    const fetchMock = vi.fn()
    const handle = startLongPoll({
      getToken: () => null,
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await handle.done
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('stop interrupts the in-flight request and settles done', async () => {
    const fetchMock = hangUntilAborted()
    const handle = startLongPoll({
      getToken: () => 'tok',
      dispatch: () => {},
      fetchImpl: fetchMock as unknown as typeof fetch,
    })

    await flushTurns()
    handle.stop()
    await handle.done

    const init = fetchMock.mock.calls[0]?.[1] as RequestInit | undefined
    expect(init?.signal?.aborted).toBe(true)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
