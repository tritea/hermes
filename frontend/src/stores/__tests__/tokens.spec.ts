// Token 列表 store 用例（票 03）：列表拉取、值守开关本地先行与失败回滚、
// 策略保存、全部关闭时逐个 PATCH。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useTokensStore } from '@/stores/tokens'
import * as endpoints from '@/api/endpoints'
import type { TokenItem, TokenPolicy } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  listTokens: vi.fn(),
  patchToken: vi.fn(),
}))

const listTokens = vi.mocked(endpoints.listTokens)
const patchToken = vi.mocked(endpoints.patchToken)

function policy(overrides: Partial<TokenPolicy> = {}): TokenPolicy {
  return {
    watch_mode: false,
    event_policy: {
      'permission-request': true,
      stop: true,
      'user-prompt-submit': true,
      'session-end': true,
    },
    stop_hold_seconds: 60,
    ...overrides,
  }
}

function tokenRow(id: string, overrides: Partial<TokenItem> = {}): TokenItem {
  return {
    id,
    name: `token-${id}`,
    public_id: `pub-${id}`,
    purpose: 'hooks',
    created_at: '2026-01-01T00:00:00Z',
    last_used_at: null,
    revoked_at: null,
    ...policy(),
    ...overrides,
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  listTokens.mockReset()
  patchToken.mockReset()
})

describe('tokens store', () => {
  it('load 拉取列表，watchTokens 只含有效且开着值守的行', async () => {
    listTokens.mockResolvedValue([
      tokenRow('t1', { watch_mode: true }),
      tokenRow('t2'),
      tokenRow('t3', { watch_mode: true, revoked_at: '2026-01-02T00:00:00Z' }),
    ])
    const store = useTokensStore()
    await store.load()

    expect(store.items).toHaveLength(3)
    expect(store.loaded).toBe(true)
    expect(store.watchTokens.map((it) => it.id)).toEqual(['t1'])
  })

  it('已加载过再 load 不重复请求；force 才重新拉', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    const store = useTokensStore()
    await store.load()
    await store.load(true)
    await store.load()

    expect(listTokens).toHaveBeenCalledTimes(2)
  })

  it('setWatchMode 先改本地再 PATCH，成功后用回应替换', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    patchToken.mockResolvedValue(tokenRow('t1', { watch_mode: true }))
    const store = useTokensStore()
    await store.load()

    await store.setWatchMode('t1', true)

    expect(patchToken).toHaveBeenCalledWith('t1', { watch_mode: true })
    expect(store.items[0]?.watch_mode).toBe(true)
  })

  it('setWatchMode 失败时回滚并抛出错误', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', { watch_mode: true })])
    patchToken.mockRejectedValue(new Error('network down'))
    const store = useTokensStore()
    await store.load()

    await expect(store.setWatchMode('t1', false)).rejects.toThrow('network down')

    expect(store.items[0]?.watch_mode).toBe(true)
  })

  it('patchPolicy 保存整张策略并替换行', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    const next = policy({ stop_hold_seconds: 120 })
    patchToken.mockResolvedValue(tokenRow('t1', next))
    const store = useTokensStore()
    await store.load()

    const updated = await store.patchPolicy('t1', next)

    expect(patchToken).toHaveBeenCalledWith('t1', next)
    expect(updated.stop_hold_seconds).toBe(120)
    expect(store.items[0]?.stop_hold_seconds).toBe(120)
  })

  it('disableAllWatch 逐个 PATCH 关闭值守，已关闭的行不动', async () => {
    listTokens.mockResolvedValue([
      tokenRow('t1', { watch_mode: true }),
      tokenRow('t2', { watch_mode: true }),
      tokenRow('t3'),
    ])
    patchToken.mockImplementation((id) => Promise.resolve(tokenRow(id, { watch_mode: false })))
    const store = useTokensStore()
    await store.load()

    await store.disableAllWatch()

    expect(patchToken).toHaveBeenCalledTimes(2)
    expect(patchToken).toHaveBeenCalledWith('t1', { watch_mode: false })
    expect(patchToken).toHaveBeenCalledWith('t2', { watch_mode: false })
    expect(store.watchTokens).toHaveLength(0)
  })
})