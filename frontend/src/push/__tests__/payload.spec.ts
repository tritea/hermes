// Service Worker 处理逻辑用例（票 13 验收：Vitest 覆盖处理逻辑）：
// push 载荷解析（封闭三键、缺 title 忽略、畸形 JSON 忽略）与
// notificationclick 的去向（载荷深链优先、缺省回收件箱）。
import { describe, expect, it } from 'vitest'
import { notificationTarget, parsePushPayload } from '@/push/payload'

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
