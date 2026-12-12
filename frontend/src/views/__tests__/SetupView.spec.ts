// 首次初始化页用例（票 02）：状态两态、客户端校验、成功入账并跳转、
// 初始化码错误的内联提示、已初始化（409）切换完成态、SMTP 带出与按需提交。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SetupView from '@/views/auth/SetupView.vue'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import * as endpoints from '@/api/endpoints'
import type { SetupStatus } from '@/api/schema'
import { useAuthStore } from '@/stores/auth'

vi.mock('@/api/endpoints', () => ({
  getSetupStatus: vi.fn(),
  submitSetup: vi.fn(),
}))

const { replaceMock } = vi.hoisted(() => ({ replaceMock: vi.fn() }))

vi.mock('vue-router', () => ({
  useRouter: () => ({ replace: replaceMock, push: replaceMock }),
}))

const getSetupStatus = vi.mocked(endpoints.getSetupStatus)
const submitSetup = vi.mocked(endpoints.submitSetup)

const RouterLinkStub = { template: '<a><slot /></a>' }

function status(overrides: Partial<SetupStatus> = {}): SetupStatus {
  return {
    initialized: false,
    registration_mode_default: 'open',
    smtp: {
      configured: false,
      host: '',
      port: 0,
      username: '',
      from: '',
      encryption: '',
    },
    ...overrides,
  }
}

function user() {
  return {
    id: 'u-admin',
    email: 'admin@example.com',
    role: 'admin',
    status: 'active',
    email_verified: true,
    created_at: '2026-01-01T00:00:00Z',
    settings: {
      notify_email: false,
      notify_push: false,
      notify_hourly_cap: 30,
      grace_seconds: 15,
      wait_seconds: 300,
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
}

function issued() {
  return { access_token: 'a-setup', refresh_token: 'r-setup', user: user() }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function mountSetup(): VueWrapper {
  return mountWithApp(SetupView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

function field(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"] input`)
}

async function fillAccount(wrapper: VueWrapper): Promise<void> {
  await field(wrapper, 'setup-code').setValue('AB12CD34')
  await field(wrapper, 'setup-email').setValue('admin@example.com')
  await field(wrapper, 'setup-password').setValue('pw-123456')
  await field(wrapper, 'setup-confirm').setValue('pw-123456')
}

async function submit(wrapper: VueWrapper): Promise<void> {
  await wrapper.find('form').trigger('submit')
  await flush()
}

beforeEach(() => {
  setActivePinia(createPinia())
  window.localStorage.clear()
  getSetupStatus.mockReset()
  submitSetup.mockReset()
  replaceMock.mockReset()
})

describe('SetupView 状态', () => {
  it('已初始化时显示完成态与回登录链接，不渲染表单', async () => {
    getSetupStatus.mockResolvedValue({ initialized: true })
    const wrapper = mountSetup()
    await flush()

    expect(wrapper.find('[data-testid="setup-done"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('已完成初始化')
    expect(wrapper.text()).toContain('回到登录')
    expect(wrapper.find('form').exists()).toBe(false)
  })

  it('状态读取失败时显示重试与回登录，不渲染表单', async () => {
    getSetupStatus.mockRejectedValue(new Error('network'))
    const wrapper = mountSetup()
    await flush()

    expect(wrapper.find('[data-testid="setup-load-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="setup-retry"]').exists()).toBe(true)
    expect(wrapper.find('form').exists()).toBe(false)
  })
})

describe('SetupView 客户端校验', () => {
  it('依次校验初始化码、邮箱、口令与确认口令，失败不发请求', async () => {
    getSetupStatus.mockResolvedValue(status())
    const wrapper = mountSetup()
    await flush()

    await submit(wrapper)
    expect(wrapper.find('[data-testid="setup-error"]').text()).toBe('请输入初始化码')

    await field(wrapper, 'setup-code').setValue('AB12CD34')
    await submit(wrapper)
    expect(wrapper.find('[data-testid="setup-error"]').text()).toBe('请输入邮箱')

    await field(wrapper, 'setup-email').setValue('not-an-email')
    await submit(wrapper)
    expect(wrapper.find('[data-testid="setup-error"]').text()).toBe('请输入有效的邮箱地址')

    await field(wrapper, 'setup-email').setValue('admin@example.com')
    await field(wrapper, 'setup-password').setValue('short')
    await field(wrapper, 'setup-confirm').setValue('short')
    await submit(wrapper)
    expect(wrapper.find('[data-testid="setup-error"]').text()).toContain('口令 8 到 128 个字符')

    await field(wrapper, 'setup-password').setValue('pw-123456')
    await field(wrapper, 'setup-confirm').setValue('different')
    await submit(wrapper)
    expect(wrapper.find('[data-testid="setup-error"]').text()).toBe('两次输入的口令不一致')

    expect(submitSetup).not.toHaveBeenCalled()
  })
})

describe('SetupView 提交', () => {
  it('成功时保存令牌、记用户并跳转收件箱；未改动的 SMTP 不提交', async () => {
    getSetupStatus.mockResolvedValue(
      status({
        registration_mode_default: 'closed',
        smtp: {
          configured: true,
          host: 'smtp.x.com',
          port: 587,
          username: 'u@x.com',
          from: 'h@x.com',
          encryption: 'starttls',
        },
      }),
    )
    submitSetup.mockResolvedValue(issued())
    const wrapper = mountSetup()
    await flush()

    await fillAccount(wrapper)
    await submit(wrapper)

    expect(submitSetup).toHaveBeenCalledTimes(1)
    const payload = submitSetup.mock.calls[0]?.[0]
    expect(payload).toEqual({
      code: 'AB12CD34',
      email: 'admin@example.com',
      password: 'pw-123456',
      registration_mode: 'closed',
    })
    expect(payload?.smtp).toBeUndefined()

    const auth = useAuthStore()
    expect(window.localStorage.getItem('hermes.access_token')).toBe('a-setup')
    expect(window.localStorage.getItem('hermes.refresh_token')).toBe('r-setup')
    expect(auth.user?.email).toBe('admin@example.com')
    expect(auth.isAuthed).toBe(true)
    expect(replaceMock).toHaveBeenCalledWith('/')
  })

  it('初始化码错误（403 invalid_setup_code）时显示内联错误，不入账', async () => {
    getSetupStatus.mockResolvedValue(status())
    submitSetup.mockRejectedValue(new ApiError(403, 'invalid_setup_code', '初始化码无效'))
    const wrapper = mountSetup()
    await flush()

    await fillAccount(wrapper)
    await submit(wrapper)

    expect(wrapper.find('[data-testid="setup-error"]').text()).toContain('初始化码不正确')
    expect(window.localStorage.getItem('hermes.access_token')).toBeNull()
    expect(useAuthStore().isAuthed).toBe(false)
    expect(replaceMock).not.toHaveBeenCalled()
  })

  it('已被初始化（409 already_initialized）时切换到完成态', async () => {
    getSetupStatus.mockResolvedValue(status())
    submitSetup.mockRejectedValue(new ApiError(409, 'already_initialized', '已经完成初始化'))
    const wrapper = mountSetup()
    await flush()

    await fillAccount(wrapper)
    await submit(wrapper)

    expect(wrapper.find('[data-testid="setup-done"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('回到登录')
    expect(wrapper.find('form').exists()).toBe(false)
  })

  it('SMTP 从状态带出；口令留空占位提示；改动后校验必填与端口', async () => {
    getSetupStatus.mockResolvedValue(
      status({
        smtp: {
          configured: true,
          host: 'smtp.x.com',
          port: 587,
          username: 'u@x.com',
          from: 'h@x.com',
          encryption: 'starttls',
        },
      }),
    )
    const wrapper = mountSetup()
    await flush()

    const host = field(wrapper, 'setup-smtp-host').element as HTMLInputElement
    const password = field(wrapper, 'setup-smtp-password').element as HTMLInputElement
    expect(host.value).toBe('smtp.x.com')
    expect(password.value).toBe('')
    expect(password.placeholder).toBe('已配置，留空则不修改')

    await fillAccount(wrapper)
    await field(wrapper, 'setup-smtp-port').setValue('0')
    await submit(wrapper)

    expect(wrapper.find('[data-testid="setup-error"]').text()).toBe('端口必须是 1 到 65535 之间的整数')
    expect(submitSetup).not.toHaveBeenCalled()
  })
})