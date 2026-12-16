// 认证 store 用例：登录入账（凭证落 localStorage、用户视图进 store）、
// 验证即登录、登出尽力吊销并清本地、启动恢复。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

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
}))

import { login, logout, me } from '@/api/endpoints'
import { folderIndexCache, resumablePageCache } from '@/components/chatSidebarCache'
import { useAuthStore } from '@/stores/auth'

const mocked = {
  login: vi.mocked(login),
  logout: vi.mocked(logout),
  me: vi.mocked(me),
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

function issued(expiresIn?: number) {
  return { access_token: 'a1', refresh_token: 'r1', ...(expiresIn === undefined ? {} : { expires_in: expiresIn }), user }
}

describe('auth store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    window.localStorage.clear()
    vi.clearAllMocks()
  })

  it('signIn 存凭证并记用户', async () => {
    mocked.login.mockResolvedValue(issued(7200))
    const auth = useAuthStore()

    await auth.signIn('a@b.c', 'pw-123456')

    expect(mocked.login).toHaveBeenCalledWith({ email: 'a@b.c', password: 'pw-123456' })
    expect(window.localStorage.getItem('hermes.access_token')).toBe('a1')
    expect(window.localStorage.getItem('hermes.refresh_token')).toBe('r1')
    expect(auth.user?.email).toBe('a@b.c')
    expect(auth.isAuthed).toBe(true)
  })

  it('verifyAndSignIn 验证即登录（回应不带 expires_in）', async () => {
    const { verifyEmail } = await import('@/api/endpoints')
    vi.mocked(verifyEmail).mockResolvedValue(issued())
    const auth = useAuthStore()

    await auth.verifyAndSignIn('a@b.c', '123456')

    expect(vi.mocked(verifyEmail)).toHaveBeenCalledWith('a@b.c', '123456')
    expect(auth.isAuthed).toBe(true)
  })

  it('signOut 先清本地再尽力吊销服务端登录', async () => {
    mocked.logout.mockResolvedValue(undefined)
    const auth = useAuthStore()
    auth.applyIssued(issued())

    await auth.signOut()

    expect(mocked.logout).toHaveBeenCalledWith('r1')
    expect(window.localStorage.getItem('hermes.access_token')).toBeNull()
    expect(auth.user).toBeNull()
    expect(auth.isAuthed).toBe(false)
  })

  it('signOut 时登出接口失败也不阻塞本地登出', async () => {
    mocked.logout.mockRejectedValue(new Error('network'))
    const auth = useAuthStore()
    auth.applyIssued(issued())

    await expect(auth.signOut()).resolves.toBeUndefined()
    expect(window.localStorage.getItem('hermes.refresh_token')).toBeNull()
  })

  // 票 45 评审：登出后侧栏的小缓存（文件夹索引与各目录分页）不能留在
  // 内存里——换账号登录时不该看到上一个账号的目录。
  it('signOut 清空侧栏小缓存', async () => {
    folderIndexCache.set('ag-1', [{ folder: '/x/hermes', count: 3 }])
    resumablePageCache.set('ag-1|/x/hermes', { items: [], total: 3, offset: 0, limit: 50 })
    mocked.logout.mockResolvedValue(undefined)
    const auth = useAuthStore()
    auth.applyIssued(issued())

    await auth.signOut()

    expect(folderIndexCache.get('ag-1')).toBeUndefined()
    expect(resumablePageCache.get('ag-1|/x/hermes')).toBeUndefined()
  })

  it('bootstrap 有凭证时拉用户视图；无凭证不发请求', async () => {
    mocked.me.mockResolvedValue(user)
    const auth = useAuthStore()
    await auth.bootstrap()
    expect(mocked.me).not.toHaveBeenCalled()

    window.localStorage.setItem('hermes.access_token', 'a1')
    window.localStorage.setItem('hermes.refresh_token', 'r1')
    const authed = useAuthStore()
    await authed.bootstrap()
    expect(mocked.me).toHaveBeenCalledTimes(1)
    expect(authed.user?.id).toBe('u1')
  })

  it('bootstrap 拉取失败保持静默，凭证仍在（交给 401 续期流程）', async () => {
    window.localStorage.setItem('hermes.access_token', 'a1')
    window.localStorage.setItem('hermes.refresh_token', 'r1')
    mocked.me.mockRejectedValue(new Error('boom'))
    const auth = useAuthStore()

    await expect(auth.bootstrap()).resolves.toBeUndefined()
    expect(auth.user).toBeNull()
    expect(window.localStorage.getItem('hermes.access_token')).toBe('a1')
  })
})
