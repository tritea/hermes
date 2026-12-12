// App 壳的实时循环接线用例：实时循环（长轮询）必须跟着登录态走——
// 表单登录成功后立即启动（此前只有“启动时已有凭证”的路径会启动，
// 登录进来的会话收不到 request.created/updated，收件箱不刷新），
// 登录态丢失时停止。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/' }),
  useRouter: () => ({ replace: vi.fn(), push: vi.fn() }),
}))

// 路由视图桩：给作用域插槽一个占位 Component（真实 router 需要完整装配）。
const RouterViewStub = {
  setup(_: unknown, { slots }: { slots: Record<string, (props: unknown) => unknown> }) {
    return () => (slots.default ? slots.default({ Component: { render: () => null } }) : null)
  },
}
const RouterLinkStub = { template: '<a><slot /></a>' }
vi.mock('@/realtime/wiring', () => ({
  startRealtime: vi.fn(),
  stopRealtime: vi.fn(),
  isRealtimeRunning: vi.fn().mockReturnValue(false),
  dispatchEvent: vi.fn(),
}))
vi.mock('@/api/endpoints', () => ({
  me: vi.fn(),
  login: vi.fn(),
  logout: vi.fn(),
  register: vi.fn(),
  resendCode: vi.fn(),
  verifyEmail: vi.fn(),
  forgotPassword: vi.fn(),
  resetPassword: vi.fn(),
  changePassword: vi.fn(),
}))

import App from '@/App.vue'
import { mountWithApp } from '@/test-utils/mount'
import { useAuthStore } from '@/stores/auth'
import { startRealtime, stopRealtime } from '@/realtime/wiring'
import { clearTokens, setTokens } from '@/api/storage'

const startRealtimeMock = vi.mocked(startRealtime)
const stopRealtimeMock = vi.mocked(stopRealtime)

function issuedUser() {
  return {
    id: 'u1',
    email: 'app@example.com',
    role: 'user',
    status: 'active',
    email_verified: true,
    created_at: '2026-01-01T00:00:00Z',
    settings: {
      notify_email: false,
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
}

async function flush(): Promise<void> {
  await flushPromises()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

beforeEach(() => {
  vi.clearAllMocks()
  setActivePinia(createPinia())
  clearTokens()
})

describe('App 实时循环接线', () => {
  it('启动时没有凭证：不启动循环', async () => {
    mountWithApp(App, { global: { components: { RouterView: RouterViewStub, RouterLink: RouterLinkStub } } })
    await flush()
    expect(startRealtimeMock).not.toHaveBeenCalled()
  })

  it('启动时已有凭证：bootstrap 后启动循环', async () => {
    const { me } = await import('@/api/endpoints')
    vi.mocked(me).mockResolvedValue(issuedUser())
    setTokens('access', 'refresh')
    mountWithApp(App, { global: { components: { RouterView: RouterViewStub, RouterLink: RouterLinkStub } } })
    await flush()
    expect(startRealtimeMock).toHaveBeenCalledTimes(1)
  })

  it('表单登录成功：循环立即启动（此前不启动的回归）', async () => {
    mountWithApp(App, { global: { components: { RouterView: RouterViewStub, RouterLink: RouterLinkStub } } })
    await flush()
    expect(startRealtimeMock).not.toHaveBeenCalled()

    const auth = useAuthStore()
    auth.applyIssued({ access_token: 'a', refresh_token: 'r', user: issuedUser() })
    await flush()
    expect(startRealtimeMock).toHaveBeenCalledTimes(1)
  })

  it('登录态丢失：循环停止', async () => {
    mountWithApp(App, { global: { components: { RouterView: RouterViewStub, RouterLink: RouterLinkStub } } })
    await flush()
    const auth = useAuthStore()
    auth.applyIssued({ access_token: 'a', refresh_token: 'r', user: issuedUser() })
    await flush()
    expect(startRealtimeMock).toHaveBeenCalledTimes(1)

    clearTokens()
    auth.signedIn = false
    await flush()
    expect(stopRealtimeMock).toHaveBeenCalled()
  })
})
