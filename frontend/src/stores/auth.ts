// 认证 store（api.md 第 5 节、system-design 第 7 节登录态）：凭证落
// localStorage（api/storage），用户视图留在内存。登录/验证后直接签发的
// 令牌在这里统一入账；登出尽力通知服务端再清本地。
import { defineStore } from 'pinia'
import { changePassword, forgotPassword, login, logout, me, register, resendCode, resetPassword, verifyEmail } from '@/api/endpoints'
import { clearTokens, getRefreshToken, hasTokens, setTokens } from '@/api/storage'
import type { User } from '@/api/schema'

interface AuthState {
  user: User | null
}

export const useAuthStore = defineStore('auth', {
  state: (): AuthState => ({ user: null }),
  getters: {
    // isAuthed 看本地凭证：路由守卫用，同步、无网络依赖。
    isAuthed: (): boolean => hasTokens(),
  },
  actions: {
    // applyIssued 把一次发行回应入账：存令牌、记用户。
    applyIssued(issued: { access_token: string; refresh_token: string; user: User }): void {
      setTokens(issued.access_token, issued.refresh_token)
      this.user = issued.user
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
      clearTokens()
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
