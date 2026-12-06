// 注册页未初始化提示条用例（票 02）：注册关闭时懒查初始化状态，未初始化
// 才显示“尚未初始化”与 /setup 链接；正常访问不发这次请求。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import RegisterView from '@/views/auth/RegisterView.vue'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  register: vi.fn(),
  getSetupStatus: vi.fn(),
}))

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: pushMock, replace: pushMock }),
}))

const register = vi.mocked(endpoints.register)
const getSetupStatus = vi.mocked(endpoints.getSetupStatus)

const RouterLinkStub = { template: '<a><slot /></a>' }

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function mountRegister(): VueWrapper {
  return mountWithApp(RegisterView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

async function fillAndSubmit(wrapper: VueWrapper): Promise<void> {
  await wrapper.find('[data-testid="register-email"] input').setValue('new@example.com')
  await wrapper.find('[data-testid="register-password"] input').setValue('pw-123456')
  await wrapper.find('[data-testid="register-confirm"] input').setValue('pw-123456')
  await wrapper.find('form').trigger('submit')
  await flush()
}

beforeEach(() => {
  setActivePinia(createPinia())
  window.localStorage.clear()
  register.mockReset()
  getSetupStatus.mockReset()
  pushMock.mockReset()
})

describe('RegisterView 未初始化提示', () => {
  it('正常访问不发初始化状态请求', async () => {
    const wrapper = mountRegister()
    await flush()

    expect(getSetupStatus).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="register-setup-banner"]').exists()).toBe(false)
  })

  it('注册关闭且未初始化：显示提示条与 /setup 链接', async () => {
    register.mockRejectedValue(new ApiError(403, 'registration_closed', '注册当前没有开放'))
    getSetupStatus.mockResolvedValue({ initialized: false })
    const wrapper = mountRegister()
    await flush()

    await fillAndSubmit(wrapper)

    expect(getSetupStatus).toHaveBeenCalledTimes(1)
    const banner = wrapper.find('[data-testid="register-setup-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('尚未初始化，请先完成初始化')
    expect(banner.text()).toContain('前往初始化')
  })

  it('register_closed 别名同样触发懒查', async () => {
    register.mockRejectedValue(new ApiError(403, 'register_closed', '注册当前没有开放'))
    getSetupStatus.mockResolvedValue({ initialized: false })
    const wrapper = mountRegister()
    await flush()

    await fillAndSubmit(wrapper)

    expect(getSetupStatus).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="register-setup-banner"]').exists()).toBe(true)
  })

  it('注册关闭但已初始化：不显示提示条', async () => {
    register.mockRejectedValue(new ApiError(403, 'registration_closed', '注册当前没有开放'))
    getSetupStatus.mockResolvedValue({ initialized: true })
    const wrapper = mountRegister()
    await flush()

    await fillAndSubmit(wrapper)

    expect(getSetupStatus).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="register-setup-banner"]').exists()).toBe(false)
  })
})