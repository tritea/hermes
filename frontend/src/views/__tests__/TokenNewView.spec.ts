// 创建页用例（票 31）：用途选择默认本机上报、选远程助手收起 hook 专属
// 策略表单、提交把用途带进 POST /tokens 并随草稿带进完成页。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import TokenNewView from '@/views/TokenNewView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import { defaultTokenPolicy } from '@/api/schema'
import type { TokenCreated } from '@/api/schema'
import { useTokenDraftStore } from '@/stores/tokenDraft'

vi.mock('@/api/endpoints', () => ({
  createToken: vi.fn(),
}))

const createToken = vi.mocked(endpoints.createToken)

const routerMock = vi.fn()
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: routerMock, replace: routerMock }),
}))

function created(overrides: Partial<TokenCreated> = {}): TokenCreated {
  return {
    id: 't1',
    name: '远程本机',
    token: 'hermes_pub12_secret40charsxxxxxxxxxxxxxxxxx',
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

async function flush(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function find(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

function mountNew(): VueWrapper {
  return mountWithApp(TokenNewView) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  createToken.mockReset()
  routerMock.mockReset()
})

describe('TokenNewView 用途选择（票 31）', () => {
  it('默认选本机上报：策略表单可见，远程助手未选中', () => {
    const wrapper = mountNew()

    expect(find(wrapper, 'purpose-hooks').classes()).toContain('token-new__purpose-option--active')
    expect(find(wrapper, 'purpose-agent').classes()).not.toContain('token-new__purpose-option--active')
    // hooks 是现状：值守/事件策略表单照常展示。
    expect(find(wrapper, 'policy-watch').exists()).toBe(true)
    expect(find(wrapper, 'policy-event-stop').exists()).toBe(true)
    expect(find(wrapper, 'policy-hold').exists()).toBe(true)
  })

  it('选远程助手：收起策略表单，显示白话说明', async () => {
    const wrapper = mountNew()

    await find(wrapper, 'purpose-agent').trigger('click')

    expect(find(wrapper, 'purpose-agent').classes()).toContain('token-new__purpose-option--active')
    expect(find(wrapper, 'purpose-hooks').classes()).not.toContain('token-new__purpose-option--active')
    // agent 码没有事件策略/值守概念：hook 专属表单整体收起。
    expect(find(wrapper, 'policy-watch').exists()).toBe(false)
    expect(find(wrapper, 'policy-event-stop').exists()).toBe(false)
    expect(find(wrapper, 'policy-hold').exists()).toBe(false)
    expect(wrapper.text()).toContain('已配对设备签名')
    expect(wrapper.text()).toContain('邮箱二次验证')
  })

  it('默认提交显式带 purpose=hooks 与当前策略', async () => {
    createToken.mockResolvedValue(created())
    const wrapper = mountNew()
    await find(wrapper, 'token-name').find('input').setValue('工作笔记本')
    await wrapper.find('form').trigger('submit')
    await flush()

    expect(createToken).toHaveBeenCalledTimes(1)
    expect(createToken).toHaveBeenCalledWith('工作笔记本', defaultTokenPolicy(), 'hooks')
    expect(routerMock).toHaveBeenCalledWith('/tokens/t1/done')
  })

  it('选远程助手后提交带 purpose=agent，且不送策略字段；草稿带用途给完成页', async () => {
    createToken.mockResolvedValue(created())
    const wrapper = mountNew()
    await find(wrapper, 'purpose-agent').trigger('click')
    await find(wrapper, 'token-name').find('input').setValue('远程本机')
    await wrapper.find('form').trigger('submit')
    await flush()

    expect(createToken).toHaveBeenCalledWith('远程本机', {}, 'agent')
    const draft = useTokenDraftStore().drafts['t1']
    expect(draft?.purpose).toBe('agent')
    expect(draft?.token).toBe('hermes_pub12_secret40charsxxxxxxxxxxxxxxxxx')
  })
})
