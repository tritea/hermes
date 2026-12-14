// Token 列表用例（票 03）：行内值守开关 PATCH 与失败回滚、值守状态标记、
// 内联策略面板（四个事件开关、挂起时长、值守开关）保存即 PATCH。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import TokensView from '@/views/TokensView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import type { TokenItem, TokenPolicy } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  listTokens: vi.fn(),
  patchToken: vi.fn(),
  revokeToken: vi.fn(),
}))

const listTokens = vi.mocked(endpoints.listTokens)
const patchToken = vi.mocked(endpoints.patchToken)

const RouterLinkStub = { template: '<a><slot /></a>' }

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

async function flush(times = 3): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function find(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

function mountTokens(): VueWrapper {
  return mountWithApp(TokensView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  listTokens.mockReset()
  patchToken.mockReset()
})

describe('TokensView 用途标记', () => {
  it('purpose=agent 的行显示“代理”标记', async () => {
    listTokens.mockResolvedValue([tokenRow('a1', { purpose: 'agent' }), tokenRow('a2')])
    const wrapper = mountTokens()
    await flush()

    const chips = wrapper.findAll('[data-testid="token-agent-chip"]')
    expect(chips).toHaveLength(1)
    expect(chips[0]?.text()).toBe('远程助手')
    // hooks 行没有代理标记。
    expect(find(wrapper, 'token-agent-chip').exists()).toBe(true)
  })

  it('远程助手行只留吊销：值守开关与策略按钮收起（票 31）', async () => {
    listTokens.mockResolvedValue([tokenRow('ag', { purpose: 'agent' }), tokenRow('hk')])
    const wrapper = mountTokens()
    await flush()

    // agent 行：徽标 + 吊销都在，事件策略/值守对它无意义，不出现。
    expect(find(wrapper, 'token-agent-chip').exists()).toBe(true)
    expect(find(wrapper, 'watch-pub-ag').exists()).toBe(false)
    expect(find(wrapper, 'policy-pub-ag').exists()).toBe(false)
    expect(find(wrapper, 'revoke-pub-ag').exists()).toBe(true)
    // hooks 行行为与现状一致：值守开关、策略、吊销齐全。
    expect(find(wrapper, 'watch-pub-hk').exists()).toBe(true)
    expect(find(wrapper, 'policy-pub-hk').exists()).toBe(true)
    expect(find(wrapper, 'revoke-pub-hk').exists()).toBe(true)
  })
})

describe('TokensView 值守开关', () => {
  it('开着值守的行显示“值守中”标记', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', { watch_mode: true }), tokenRow('t2')])
    const wrapper = mountTokens()
    await flush()

    const chips = wrapper.findAll('[data-testid="token-watch-chip"]')
    expect(chips).toHaveLength(1)
    expect(chips[0]?.text()).toBe('值守中')
  })

  it('点开关调用 PATCH watch_mode 并立即显示标记', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    patchToken.mockResolvedValue(tokenRow('t1', { watch_mode: true }))
    const wrapper = mountTokens()
    await flush()

    await find(wrapper, 'watch-pub-t1').trigger('click')
    await flush()

    expect(patchToken).toHaveBeenCalledWith('t1', { watch_mode: true })
    expect(find(wrapper, 'watch-pub-t1').attributes('aria-checked')).toBe('true')
    expect(find(wrapper, 'token-watch-chip').exists()).toBe(true)
  })

  it('PATCH 失败时开关回滚并有提示', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', { watch_mode: true })])
    patchToken.mockRejectedValue(new Error('network down'))
    const wrapper = mountTokens()
    await flush()

    await find(wrapper, 'watch-pub-t1').trigger('click')
    await flush()

    expect(find(wrapper, 'watch-pub-t1').attributes('aria-checked')).toBe('true')
    expect(document.body.textContent).toContain('值守开关保存失败')
  })
})

describe('TokensView 策略面板', () => {
  it('展开后显示四个事件开关与挂起时长，保存走 PATCH', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    patchToken.mockImplementation((id, patch) => Promise.resolve(tokenRow(id, patch)))
    const wrapper = mountTokens()
    await flush()

    await find(wrapper, 'policy-pub-t1').trigger('click')
    await flush()

    expect(find(wrapper, 'policy-event-permission-request').exists()).toBe(true)
    expect(find(wrapper, 'policy-event-stop').exists()).toBe(true)
    expect(find(wrapper, 'policy-event-user-prompt-submit').exists()).toBe(true)
    expect(find(wrapper, 'policy-event-session-end').exists()).toBe(true)
    expect(wrapper.find('[data-testid="policy-hold"] input').exists()).toBe(true)

    await find(wrapper, 'policy-event-stop').trigger('click')
    await flush()
    await find(wrapper, 'policy-save').trigger('click')
    await flush()

    expect(patchToken).toHaveBeenCalledTimes(1)
    const [id, patch] = patchToken.mock.calls[0] ?? []
    expect(id).toBe('t1')
    expect(patch).toMatchObject({
      watch_mode: false,
      stop_hold_seconds: 60,
      event_policy: { stop: false },
    })
  })

  it('挂起时长输入合法值后才进入保存负载', async () => {
    listTokens.mockResolvedValue([tokenRow('t1')])
    patchToken.mockImplementation((id, patch) => Promise.resolve(tokenRow(id, patch)))
    const wrapper = mountTokens()
    await flush()

    await find(wrapper, 'policy-pub-t1').trigger('click')
    await flush()
    const input = wrapper.find('[data-testid="policy-hold"] input')
    await input.setValue('120')
    await find(wrapper, 'policy-save').trigger('click')
    await flush()

    expect(patchToken.mock.calls[0]?.[1]).toMatchObject({ stop_hold_seconds: 120 })
  })
})