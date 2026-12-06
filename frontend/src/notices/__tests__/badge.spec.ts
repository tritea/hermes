// PWA 未读角标（票 P2-04）：特性检测、未读计数与 store 联动。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { applyAppBadge } from '@/notices/badge'
import { useNoticesStore } from '@/stores/notices'
import type { NoticeItem } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
}))

const listNotices = vi.mocked(endpoints.listNotices)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)

function noticeRow(id: string, read: boolean): NoticeItem {
  return {
    id,
    kind: 'turn_finished',
    title: 'hermes',
    body: '',
    read_at: read ? '2026-01-01T00:00:00Z' : null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: 's-1',
    hold_ended_at: null,
  }
}

describe('applyAppBadge', () => {
  it('有未读时 setAppBadge，清零时 clearAppBadge', () => {
    const nav = { setAppBadge: vi.fn().mockResolvedValue(undefined), clearAppBadge: vi.fn().mockResolvedValue(undefined) }
    applyAppBadge(3, nav)
    expect(nav.setAppBadge).toHaveBeenCalledWith(3)
    applyAppBadge(0, nav)
    expect(nav.clearAppBadge).toHaveBeenCalledTimes(1)
  })

  it('浏览器不支持时静默，不抛错', () => {
    expect(() => applyAppBadge(2, {})).not.toThrow()
    expect(() => applyAppBadge(2, undefined)).not.toThrow()
  })
})

describe('notices store 角标联动', () => {
  const setAppBadge = vi.fn().mockResolvedValue(undefined)
  const clearAppBadge = vi.fn().mockResolvedValue(undefined)

  beforeEach(() => {
    setActivePinia(createPinia())
    listNotices.mockReset()
    markNoticeRead.mockReset()
    setAppBadge.mockClear()
    clearAppBadge.mockClear()
    Object.defineProperty(window.navigator, 'setAppBadge', { value: setAppBadge, configurable: true })
    Object.defineProperty(window.navigator, 'clearAppBadge', { value: clearAppBadge, configurable: true })
    listNotices.mockResolvedValue([noticeRow('n1', false), noticeRow('n2', true)])
    markNoticeRead.mockResolvedValue(undefined)
  })

  afterEach(() => {
    // 删掉替身，避免影响同进程的其他用例。
    delete (window.navigator as unknown as Record<string, unknown>).setAppBadge
    delete (window.navigator as unknown as Record<string, unknown>).clearAppBadge
  })

  it('load 后按未读数写角标；markRead 与 reset 同步更新', async () => {
    const store = useNoticesStore()
    await store.load()
    expect(setAppBadge).toHaveBeenLastCalledWith(1)

    await store.markRead('n1')
    expect(clearAppBadge).toHaveBeenCalled()

    store.applyEvent({ seq: 3, type: 'notice.created', ref_id: 'n3', payload: { title: '新提醒' }, created_at: '2026-01-02T00:00:00Z' })
    expect(setAppBadge).toHaveBeenLastCalledWith(1)

    store.reset()
    expect(clearAppBadge).toHaveBeenCalledTimes(2)
  })
})