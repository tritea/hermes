// Service Worker 处理逻辑用例（票 13 验收：Vitest 覆盖处理逻辑）：
// push 载荷解析（封闭三键、缺 title 忽略、畸形 JSON 忽略）与
// notificationclick 的去向（载荷深链优先、缺省回收件箱）。
import { describe, expect, it, vi } from 'vitest'
import { notificationTarget, parsePushPayload, planNotificationClick } from '@/push/payload'
import type { ClickableWindow } from '@/push/payload'

describe('parsePushPayload', () => {
  it('解析封闭三键载荷', () => {
    expect(parsePushPayload({ title: 'Bash', body: '工作笔记本', url: '/requests/r-1' })).toEqual({
      title: 'Bash',
      body: '工作笔记本',
      url: '/requests/r-1',
    })
  })

  it('缺 title 的载荷忽略（不弹空通知）', () => {
    expect(parsePushPayload({ body: 'x', url: '/' })).toBeUndefined()
    expect(parsePushPayload({ title: '', body: 'x' })).toBeUndefined()
  })

  it('非对象与畸形数据忽略', () => {
    expect(parsePushPayload(undefined)).toBeUndefined()
    expect(parsePushPayload('json')).toBeUndefined()
    expect(parsePushPayload(42)).toBeUndefined()
    expect(parsePushPayload({ title: 42 })).toBeUndefined()
  })

  it('body/url 缺省兜底：正文空串、去向收件箱', () => {
    expect(parsePushPayload({ title: 'hermes' })).toEqual({ title: 'hermes', body: '', url: '/' })
  })
})

describe('notificationTarget', () => {
  it('载荷带请求深链时用它', () => {
    expect(notificationTarget({ title: 'Bash', body: '', url: '/requests/r-9' })).toBe('/requests/r-9')
  })

  it('没有载荷或缺 title 时回收件箱（不可信的 data 不做去向）', () => {
    expect(notificationTarget(undefined)).toBe('/')
    expect(notificationTarget({})).toBe('/')
    expect(notificationTarget({ url: '/requests/r-9' })).toBe('/')
  })
})

describe('planNotificationClick', () => {
  function windowClient() {
    const focus = vi.fn(async () => undefined)
    const navigate = vi.fn(async (_url: string) => undefined)
    const client: ClickableWindow = { focus, navigate }
    return { client, focus, navigate }
  }

  it('已有窗口就在原窗口 focus 并导航到载荷深链', async () => {
    const { client, focus, navigate } = windowClient()
    const plan = planNotificationClick({ title: 'hermes', url: '/sessions/s-1' }, [client])

    expect(plan).toEqual({ kind: 'navigate', client, url: '/sessions/s-1' })
    if (plan.kind === 'navigate') {
      await plan.client.focus()
      await plan.client.navigate?.(plan.url)
    }
    expect(focus).toHaveBeenCalledTimes(1)
    expect(navigate).toHaveBeenCalledWith('/sessions/s-1')
  })

  it('没有窗口时 openWindow', () => {
    expect(planNotificationClick({ title: 'hermes', url: '/requests/r-1' }, [])).toEqual({
      kind: 'open',
      url: '/requests/r-1',
    })
  })

  it('窗口不支持 navigate 时退回 openWindow', () => {
    const noNavigate: ClickableWindow = { focus: vi.fn() }
    expect(planNotificationClick({ title: 'hermes' }, [noNavigate])).toEqual({ kind: 'open', url: '/' })
  })
})

describe('notificationTagOf（票 07：SW 的 tag 由 url 派生）', () => {
  // tagOf 动态取 notificationTagOf：函数落地前这里是 RED（导出缺失），
  // 动态 import 不破坏本文件既有的用例。
  async function tagOf(): Promise<(payload: { url: string }) => string> {
    const mod = (await import('@/push/payload')) as Record<string, unknown>
    expect(typeof mod.notificationTagOf, 'payload.ts 必须导出 notificationTagOf(payload)').toBe('function')
    return mod.notificationTagOf as (payload: { url: string }) => string
  }

  it('tag 是 hermes- 前缀加载荷 url', async () => {
    const fn = await tagOf()
    expect(fn({ url: '/requests/r-1' })).toBe('hermes-/requests/r-1')
    expect(fn({ url: '/notices/n-1' })).toBe('hermes-/notices/n-1')
  })

  it('不同 url 得到不同 tag，同 url 稳定（堆叠与覆盖的前提）', async () => {
    const fn = await tagOf()
    const a = fn({ url: '/requests/r-1' })
    expect(fn({ url: '/notices/n-1' })).not.toBe(a)
    expect(fn({ url: '/requests/r-1' })).toBe(a)
  })
})
