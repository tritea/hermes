// 认证 store（api.md 第 5 节、system-design 第 7 节登录态）：凭证落
// localStorage（api/storage），用户视图留在内存。登录/验证后直接签发的
// 令牌在这里统一入账；登出尽力通知服务端再清本地。
import { defineStore } from 'pinia'
import {
  changePassword,
  forgotPassword,
  login,
  logout,
  me,
  register,
  resendCode,
  resetPassword,
  verifyEmail,
  verifyRegion,
} from '@/api/endpoints'
import { clearTokens, getRefreshToken, hasTokens, setTokens } from '@/api/storage'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import type { IssuedLogin, User } from '@/api/schema'

interface AuthState {
  user: User | null
  signedIn: boolean
}

export const useAuthStore = defineStore('auth', {
  state: (): AuthState => ({
    user: null,
    // signedIn 是响应式的登录标记：signIn/signOut/凭证清空都会改它。
    // 不能只依赖 hasTokens()（localStorage 非 Vue 响应式源，登录后 getter
    // 不会重算，依赖它的侧栏等 UI 在刷新前不更新——正是"登录后侧栏不显示"
    // 这个 bug 的根源）。
    signedIn: hasTokens(),
  }),
  getters: {
    // isAuthed：响应式标记优先；回退看本地凭证（覆盖刷新启动的路径）。
    isAuthed: (state): boolean => state.signedIn || hasTokens(),
  },
  actions: {
    // applyIssued 把一次发行回应入账：存令牌、记用户、置响应式登录标记。
    applyIssued(issued: { access_token: string; refresh_token: string; user: User }): void {
      setTokens(issued.access_token, issued.refresh_token)
      this.user = issued.user
      this.signedIn = true
    },
    // completeSetup 把首次初始化成功签发的令牌入账：与登录走同一条路径
    // （存凭证、记用户、置响应式登录标记）。
    completeSetup(issued: IssuedLogin): void {
      this.applyIssued(issued)
    },
    // bootstrap 启动时恢复登录态：有凭证但还没有用户视图时拉一次。
    // 失败不阻塞进入页面——凭证失效时第一个请求会走 401 续期流程。
    async bootstrap(): Promise<void> {
      if (this.user !== null || !hasTokens()) return
      try {
        this.user = await me()
      } catch {
        // 保持静默：页面级请求会用统一错误路径提示。
      }
    },
    async signIn(email: string, password: string): Promise<void> {
      this.applyIssued(await login({ email, password }))
    },
    async signUp(email: string, password: string): Promise<void> {
      await register({ email, password })
    },
    async resendCode(email: string): Promise<void> {
      await resendCode(email)
    },
    async verifyAndSignIn(email: string, code: string): Promise<void> {
      this.applyIssued(await verifyEmail(email, code))
    },
    // 异地登录验证通过后按普通登录同一条路径入账（票 25）。
    async verifyRegionAndSignIn(challengeToken: string, code: string): Promise<void> {
      this.applyIssued(await verifyRegion(challengeToken, code))
    },
    async requestReset(email: string): Promise<void> {
      await forgotPassword(email)
    },
    async resetWithToken(token: string, newPassword: string): Promise<void> {
      await resetPassword(token, newPassword)
    },
    async changePassword(current: string, next: string): Promise<void> {
      await changePassword(current, next)
    },
    // signOut 尽力吊销服务端登录，然后清本地；网络失败也继续清，
    // 避免用户卡在无法登出的状态（本地凭证已清，服务端登录自然过期）。
    async signOut(): Promise<void> {
      const refreshToken = getRefreshToken()
      this.user = null
      this.signedIn = false
      clearTokens()
      // 票 45 评审：登出时清空侧栏的小缓存（文件夹索引与各目录分页）——
      // 换账号登录不该看到上一个账号的目录。两个退出入口（桌面侧栏与设置
      // 页）都走这里，所以放在共享的 signOut 里。
      resetChatSidebarCache()
      if (refreshToken !== null) {
        try {
          await logout(refreshToken)
        } catch {
          // 登出接口失败不阻塞本地登出。
        }
      }
    },
  },
})
