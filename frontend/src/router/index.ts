// 路由（system-design 第 7 节页面表）：匿名页（登录、注册、验证、找回、
// 重置、首次初始化）之外的页面都要求登录态，未登录跳 /login 并带回跳地址。
// /admin 是票 14 的占位桩。
import { createRouter, createWebHistory } from 'vue-router'
import type { RouteRecordRaw } from 'vue-router'
import { hasTokens } from '@/api/storage'

export const routes: RouteRecordRaw[] = [
  // —— 匿名页 ——
  { path: '/login', name: 'login', component: () => import('@/views/auth/LoginView.vue'), meta: { public: true } },
  { path: '/register', name: 'register', component: () => import('@/views/auth/RegisterView.vue'), meta: { public: true } },
  { path: '/verify', name: 'verify', component: () => import('@/views/auth/VerifyView.vue'), meta: { public: true } },
  { path: '/forgot', name: 'forgot', component: () => import('@/views/auth/ForgotView.vue'), meta: { public: true } },
  { path: '/reset-password', name: 'reset-password', component: () => import('@/views/auth/ResetPasswordView.vue'), meta: { public: true } },
  { path: '/setup', name: 'setup', component: () => import('@/views/auth/SetupView.vue'), meta: { public: true } },
  // —— 登录后 ——
  { path: '/', name: 'inbox', component: () => import('@/views/InboxView.vue') },
  { path: '/history', name: 'history', component: () => import('@/views/HistoryView.vue') },
  { path: '/requests/:id', name: 'request-detail', component: () => import('@/views/RequestDetailView.vue') },
  { path: '/notices/:id', name: 'notice-detail', component: () => import('@/views/NoticeDetailView.vue') },
  { path: '/sessions', name: 'sessions', component: () => import('@/views/SessionsView.vue') },
  { path: '/sessions/:id', name: 'session-detail', component: () => import('@/views/SessionDetailView.vue') },
  // 对话工作台（remote-agent 票 08）：独立对话视图 + 左侧列表可切换；
  // /sessions/:id?tab=chat 深链由详情页重定向到这里（会话非远程时留在
  // 详情页收件箱）。id 可省略：窄屏从对话态返回列表态就是 /chat。
  { path: '/chat/:id?', name: 'chat-workspace', component: () => import('@/views/ChatWorkspaceView.vue') },
  { path: '/tokens', name: 'tokens', component: () => import('@/views/TokensView.vue') },
  { path: '/tokens/new', name: 'token-new', component: () => import('@/views/TokenNewView.vue') },
  { path: '/tokens/:id/done', name: 'token-done', component: () => import('@/views/TokenDoneView.vue') },
  { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
  { path: '/admin', name: 'admin', component: () => import('@/views/AdminView.vue') },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export function createAppRouter() {
  const router = createRouter({
    history: createWebHistory(),
    routes,
  })
  // 登录守卫：无凭证的受保护页面跳登录并记录去向；已登录访问匿名页
  // （登录/注册等）直接回收件箱。
  router.beforeEach((to) => {
    const authed = hasTokens()
    if (!to.meta.public && !authed) {
      return { path: '/login', query: to.fullPath === '/' ? {} : { redirect: to.fullPath } }
    }
    if (to.meta.public && authed && to.name !== 'reset-password') {
      return { path: '/' }
    }
    return true
  })
  return router
}
