// 测试用的“可取消队列”调度替身：把 window 的 rAF 与 setTimeout 换成带句柄
// 的队列，对应的 cancel 会按真实浏览器语义把回调标记作废（不可变更新），
// flush 只放行未被取消的回调——“卸载后取消未决补拍”这类断言才成立。
// 时序完全确定：回调只在 flushFrames / flushTimeouts 里执行。
import { vi } from 'vitest'

interface QueuedCallback<T> {
  readonly id: number
  readonly cb: T
  readonly cancelled: boolean
}

export interface QueuedTimers {
  flushFrames(): void
  flushTimeouts(): void
  readonly cancelRafSpy: ReturnType<typeof vi.fn>
  readonly clearTimeoutSpy: ReturnType<typeof vi.fn>
  restore(): void
}

export function installQueuedTimers(): QueuedTimers {
  let nextId = 1
  let frames: Array<QueuedCallback<FrameRequestCallback>> = []
  let timeouts: Array<QueuedCallback<() => void>> = []

  const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
    const id = nextId
    nextId += 1
    frames = [...frames, { id, cb, cancelled: false }]
    return id
  })
  const cancelRafSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation((id: number) => {
    frames = frames.map((e) => (e.id === id ? { ...e, cancelled: true } : e))
  })
  // clearTimeout 的形参在 DOM 与 Node 类型里不同一（Timeout 联合），替身只
  // 关心数字句柄，这里收窄一次。
  const clearTimeoutSpy = vi
    .spyOn(window, 'clearTimeout')
    .mockImplementation(((id: number) => {
      timeouts = timeouts.map((e) => (e.id === id ? { ...e, cancelled: true } : e))
    }) as unknown as typeof clearTimeout)
  const timeoutSpy = vi
    .spyOn(window, 'setTimeout')
    .mockImplementation(((cb: () => void, _ms?: number) => {
      const id = nextId
      nextId += 1
      timeouts = [...timeouts, { id, cb, cancelled: false }]
      return id as unknown as ReturnType<typeof setTimeout>
    }) as typeof setTimeout)

  return {
    flushFrames(): void {
      const due = frames.filter((e) => !e.cancelled)
      frames = frames.filter((e) => e.cancelled)
      for (const e of due) e.cb(0)
    },
    flushTimeouts(): void {
      const due = timeouts.filter((e) => !e.cancelled)
      timeouts = timeouts.filter((e) => e.cancelled)
      for (const e of due) e.cb()
    },
    cancelRafSpy,
    clearTimeoutSpy,
    restore(): void {
      rafSpy.mockRestore()
      cancelRafSpy.mockRestore()
      timeoutSpy.mockRestore()
      clearTimeoutSpy.mockRestore()
    },
  }
}
