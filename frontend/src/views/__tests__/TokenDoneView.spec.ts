// 一次性完成页用例（票 31）：hooks 码沿用现有 hook 配置流程；远程助手码
// 显示专用提示、收起 hook 专属区块，也不再去拉 hook 配置模板。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import TokenDoneView from '@/views/TokenDoneView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import type { HookConfig, TokenCreated } from '@/api/schema'
import { useTokenDraftStore } from '@/stores/tokenDraft'

vi.mock('@/api/endpoints', () => ({
  getHookConfig: vi.fn(),
}))

const getHookConfig = vi.mocked(endpoints.getHookConfig)

const routeMock = { params: { id: 't1' } }
const routerMock = vi.fn()
vi.mock('vue-router', () => ({
  useRoute: () => routeMock,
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

function hookConfig(): HookConfig {
  return {
    public_url: 'https://hermes.example.com',
    events: [{ key: 'stop', label: '工作结束', required: true }],
    hooks: {
      Stop: [
        {
          hooks: [
            { type: 'command', url: 'https://hermes.example.com/hook', headers: { Authorization: 'Bearer __TOKEN__' }, timeout: 300 },
          ],
        },
      ],
    },
    timeouts: { Stop: 300 },
    instructions: { user: '用户级说明', project: '项目级说明', extras: '附加说明' },
  }
}

function find(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

function mountDone(): VueWrapper {
  return mountWithApp(TokenDoneView) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  getHookConfig.mockReset()
  routerMock.mockReset()
})

describe('TokenDoneView 用途区分（票 31）', () => {
  it('hooks 码：沿用现有提示与 hook 配置模板', async () => {
    getHookConfig.mockResolvedValue(hookConfig())
    useTokenDraftStore().set(created(), 'hooks')
    const wrapper = mountDone()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(find(wrapper, 'token-plaintext').text()).toContain('hermes_pub12')
    expect(find(wrapper, 'token-agent-hint').exists()).toBe(false)
    // hook 流程照旧：用户/项目配置说明、附加提醒事件与模板都在。
    expect(wrapper.text()).toContain('用户级说明')
    expect(wrapper.text()).toContain('项目级说明')
    expect(find(wrapper, 'hook-config-extras').exists()).toBe(true)
    expect(find(wrapper, 'hook-config').text()).toContain('hermes_pub12_secret40chars')
  })

  it('远程助手码：显示专用提示，收起 hook 专属区块，不拉配置模板', async () => {
    useTokenDraftStore().set(created(), 'agent')
    const wrapper = mountDone()
    await new Promise((resolve) => setTimeout(resolve, 0))

    const hint = find(wrapper, 'token-agent-hint')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('远程助手')
    expect(hint.text()).toContain('设备配对')
    // hook 专属：说明、附加提醒事件、配置模板与模板拉取都不出现。
    expect(wrapper.text()).not.toContain('用户级说明')
    expect(find(wrapper, 'hook-config-extras').exists()).toBe(false)
    expect(find(wrapper, 'hook-config').exists()).toBe(false)
    expect(getHookConfig).not.toHaveBeenCalled()
  })

  it('草稿缺失：显示不可再查看的空态', async () => {
    const wrapper = mountDone()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(find(wrapper, 'token-draft-missing').exists()).toBe(true)
  })
})
