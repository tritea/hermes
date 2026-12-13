// 登录页异地验证流程（票 25）：登录收到 403 region_verification_required
// 后切到验证步骤，白话说明地区变化；验证成功按普通登录入账；锁定与重发
// 倒计时、返回登录都可见。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { IssuedLogin } from '@/api/schema'

const { replaceMock } = vi.hoisted(() => ({ replaceMock: vi.fn() }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ replace: replaceMock }),
}))

vi.mock('@/api/endpoints', () => ({
  changePassword: vi.fn(),
  forgotPassword: vi.fn(),
  login: vi.fn(),
  logout: vi.fn(),
  me: vi.fn(),
  register: vi.fn(),
  resendCode: vi.fn(),
  resetPassword: vi.fn(),
  verifyEmail: vi.fn(),
  verifyRegion: vi.fn(),
  resendRegionCode: vi.fn(),
}))

import LoginView from '@/views/auth/LoginView.vue'
import { login, resendRegionCode, verifyRegion } from '@/api/endpoints'

const mocked = {
  login: vi.mocked(login),
  verifyRegion: vi.mocked(verifyRegion),
  resendRegionCode: vi.mocked(resendRegionCode),
}

const user = {
  id: 'u1',
  email: 'a@b.c',
  role: 'user',
  status: 'active',
  email_verified: true,
  created_at: '2026-01-01T00:00:00Z',
  settings: {
    notify_email: true,
    notify_push: false,
    grace_seconds: 15,
    wait_seconds: 300,
    notify_hourly_cap: 30,
    followup_seconds: 60,
    deny_on_timeout: false,
    deny_message: '',
    instruction_ttl_hours: 72,
    locale: 'zh-CN',
    quiet_start: '',
    quiet_end: '',
    quiet_tz: 'Asia/Shanghai',
    muted_token_ids: [],
    near_timeout_reminder: true,
    reject_templates: [],
    instruction_templates: [],
    turn_notice_idle_minutes: 10,
  },
}

function issued(expiresIn: number): IssuedLogin {
  return { access_token: 'a1', refresh_token: 'r1', expires_in: expiresIn, user }
}

function regionError(overrides: Record<string, unknown> = {}): ApiError {
  return new ApiError(403, 'region_verification_required', '检测到异地登录，请用邮箱验证码确认', null, {
    challenge_token: 'ch-1',
    from_region: '中国·广东·深圳',
    to_region: '中国·北京·北京',
    cooldown_seconds: 60,
    expires_in: 600,
    ...overrides,
  })
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountLogin() {
  return mountWithApp(LoginView, { global: { stubs: { RouterLink: true } } })
}

async function fillLogin(wrapper: ReturnType<typeof mountLogin>): Promise<void> {
  await wrapper.find('[data-testid="login-email"] input').setValue('a@b.c')
  await wrapper.find('[data-testid="login-password"] input').setValue('pw-123456')
  await wrapper.find('form').trigger('submit')
  await flush()
}

beforeEach(() => {
  setActivePinia(createPinia())
  window.localStorage.clear()
  vi.clearAllMocks()
  replaceMock.mockReset()
})

describe('LoginView 异地登录验证', () => {
  it('登录返回 403 后切到验证步骤，验证成功并存下令牌', async () => {
    mocked.login.mockRejectedValue(regionError())
    mocked.verifyRegion.mockResolvedValue(issued(7200))
    const wrapper = mountLogin()

    await fillLogin(wrapper)

    const step = wrapper.find('[data-testid="region-step"]')
    expect(step.exists()).toBe(true)
    expect(wrapper.text()).toContain('检测到登录地变化：中国·广东·深圳 → 中国·北京·北京')
    expect(wrapper.text()).toContain('在其他设备上的登录会全部下线')
    expect(wrapper.find('[data-testid="login-email"]').exists()).toBe(false)

    await wrapper.find('[data-testid="region-code"] input').setValue('123456')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => {
      expect(mocked.verifyRegion).toHaveBeenCalledWith('ch-1', '123456')
      expect(replaceMock).toHaveBeenCalledWith('/')
    })
    await flush()
    expect(window.localStorage.getItem('hermes.access_token')).toBe('a1')
    expect(window.localStorage.getItem('hermes.refresh_token')).toBe('r1')
  })

  it('验证码错误被锁定时显示倒计时并禁用验证按钮', async () => {
    mocked.login.mockRejectedValue(regionError())
    mocked.verifyRegion.mockRejectedValue(new ApiError(429, 'region_locked', '异地登录验证已暂时锁定，请稍后再试', 30))
    const wrapper = mountLogin()

    await fillLogin(wrapper)
    await wrapper.find('[data-testid="region-code"] input').setValue('000000')
    await wrapper.find('form').trigger('submit')

    await vi.waitFor(() => {
      expect(wrapper.find('[data-testid="region-locked"]').exists()).toBe(true)
    })
    expect(wrapper.find('[data-testid="region-locked"]').text()).toContain('30 秒后重试')
    expect(wrapper.find('[data-testid="region-submit"]').attributes('disabled')).toBeDefined()
  })

  it('返回登录恢复口令表单；冷却为 0 时可重发验证码', async () => {
    mocked.login.mockRejectedValue(regionError({ cooldown_seconds: 0 }))
    mocked.resendRegionCode.mockResolvedValue(undefined)
    const wrapper = mountLogin()

    await fillLogin(wrapper)
    expect(wrapper.find('[data-testid="region-step"]').exists()).toBe(true)

    await wrapper.find('[data-testid="region-resend"]').trigger('click')
    await flush()
    expect(mocked.resendRegionCode).toHaveBeenCalledWith('ch-1')

    await wrapper.find('[data-testid="region-back"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="region-step"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="login-email"]').exists()).toBe(true)
  })
})