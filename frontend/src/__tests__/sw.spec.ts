// Service Worker 用例（票 07，spec 4.6）：tag 由载荷 url 派生
//（hermes-push 固定 tag 会让后到的推送把先前的顶掉；按 url 派生后不同
// 条目各占一条、同条目更新覆盖）。sw.ts 是 self 顶层的 Worker 脚本，
// 这里用最小 mock 装载它：workbox 三件套打桩，self 的 registration /
// addEventListener 捕获 push 处理器，直接派发 push 事件断言
// showNotification 的 options.tag。
// 注意：vitest.config 的 include 只收 src/**/__tests__/*.spec.ts，
// 所以本文件放在 src/__tests__/ 而不是 src/ 下。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const showNotification = vi.fn()
const listeners = new Map<string, (event: unknown) => void>()

vi.mock('workbox-precaching', () => ({
  cleanupOutdatedCaches: vi.fn(),
  createHandlerBoundToURL: vi.fn(() => () => undefined),
  precacheAndRoute: vi.fn(),
}))
vi.mock('workbox-routing', () => ({
  NavigationRoute: class {},
  registerRoute: vi.fn(),
}))
vi.mock('workbox-core', () => ({ clientsClaim: vi.fn() }))

// loadWorker 重新装载 sw.ts（resetModules 后每个用例都拿到新模块）。
async function loadWorker(): Promise<void> {
  await import('@/sw')
}

// pushHandler 取 sw.ts 注册的 push 处理器。
function pushHandler(): (event: unknown) => void {
  const handler = listeners.get('push')
  expect(handler, 'sw.ts 必须注册 push 处理器').toBeDefined()
  return handler as (event: unknown) => void
}

// pushEvent 造一个最小 PushEvent：data.json() 返回载荷。
function pushEvent(payload: unknown): unknown {
  return {
    data: { json: () => payload },
    waitUntil: () => undefined,
  }
}

// notificationOptionsOf 取第 n 次调用 showNotification 的 options。
function notificationOptionsOf(n: number): { body?: string; tag?: string; data?: unknown } {
  const call = showNotification.mock.calls[n]
  expect(call, `showNotification 第 ${n + 1} 次调用必须存在`).toBeDefined()
  return call?.[1] as { body?: string; tag?: string; data?: unknown }
}

beforeEach(() => {
  vi.resetModules()
  listeners.clear()
  showNotification.mockReset()
  const scope = window as unknown as Record<string, unknown>
  scope.skipWaiting = vi.fn(async () => undefined)
  scope.registration = { showNotification }
  scope.__WB_MANIFEST = []
  scope.clients = { matchAll: vi.fn(async () => []), openWindow: vi.fn(async () => undefined) }
  vi.spyOn(window, 'addEventListener').mockImplementation(((type: string, handler: (event: unknown) => void) => {
    listeners.set(type, handler)
  }) as typeof window.addEventListener)
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('sw push 通知（票 07：tag 按 url 派生）', () => {
  it('tag 由载荷 url 派生，深链进通知 data', async () => {
    await loadWorker()
    const handler = pushHandler()
    handler(pushEvent({ title: 'Bash', body: '工作笔记本 · hermes · a1 sw', url: '/requests/r-1' }))
    expect(showNotification).toHaveBeenCalledTimes(1)
    expect(showNotification).toHaveBeenCalledWith(
      'Bash',
      expect.objectContaining({ tag: 'hermes-/requests/r-1', data: { url: '/requests/r-1' } }),
    )
    expect(notificationOptionsOf(0).body).toBe('工作笔记本 · hermes · a1 sw')
  })

  it('不同 url 得到不同 tag（互相不顶掉），同 url 稳定（更新覆盖）', async () => {
    await loadWorker()
    const handler = pushHandler()
    handler(pushEvent({ title: 'Bash', body: '', url: '/requests/r-1' }))
    handler(pushEvent({ title: '一轮工作结束', body: '', url: '/notices/n-1' }))
    handler(pushEvent({ title: 'Bash', body: '', url: '/requests/r-1' }))

    const tags = [0, 1, 2].map((n) => notificationOptionsOf(n).tag)
    expect(tags[0]).toBe('hermes-/requests/r-1')
    expect(tags[1]).toBe('hermes-/notices/n-1')
    expect(tags[2]).toBe(tags[0])
    expect(new Set(tags).size).toBe(2)
  })
})
