// Token 明文 draft store 用例：set/take 一次性消费、刷新前的内存语义。
import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useTokenDraftStore } from '@/stores/tokenDraft'

const created = {
  id: 't1',
  name: '工作笔记本',
  token: 'hermes_pub12_secret40charsxxxxxxxxxxxxxxxxx',
  created_at: '2026-01-01T00:00:00Z',
}

describe('tokenDraft store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('take 取出后即清除：明文只消费一次', () => {
    const store = useTokenDraftStore()
    store.set(created)

    expect(store.take('t1')).toEqual(created)
    expect(store.take('t1')).toBeNull()
  })

  it('未知的 id 返回 null（刷新或直接进入 done 页）', () => {
    const store = useTokenDraftStore()
    expect(store.take('missing')).toBeNull()
  })

  it('多条 draft 互不影响；reset 清空', () => {
    const store = useTokenDraftStore()
    const other = { ...created, id: 't2', token: 'hermes_o_p' }
    store.set(created)
    store.set(other)

    store.take('t1')
    expect(store.take('t2')).toEqual(other)

    store.set(created)
    store.reset()
    expect(store.take('t1')).toBeNull()
  })

  it('set 附带用途：完成页据此区分文案（票 31）', () => {
    const store = useTokenDraftStore()
    store.set(created, 'agent')
    expect(store.take('t1')?.purpose).toBe('agent')

    // 创建页没传用途（旧调用）按 hooks 展示。
    store.set({ ...created, id: 't2' })
    expect(store.take('t2')?.purpose).toBeUndefined()
  })
})
