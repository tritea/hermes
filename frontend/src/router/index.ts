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
  // 票 45：会话页合成一个聊天工具——/sessions 重定向到 /chat（旧书签与
  // 外部深链照常到达），会话详情 /sessions/:id 保留（从对话页头部进入）。
  // 页内不再有钻取层级：列表与对话只由路由决定，返回键永远由路由处理。
  { path: '/sessions', name: 'sessions', redirect: '/chat' },
  { path: '/sessions/:id', name: 'session-detail', component: () => import('@/views/SessionDetailView.vue') },
  // 聊天页（remote-agent 票 08；票 45 起是唯一的会话界面）：/chat = 侧栏
  // （宽屏右侧空态引导），/chat/:id = 对话（宽屏左栏仍是侧栏，窄屏只显示
  // 对话，返回键回到 /chat）。id 省略即列表态。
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
    // 路由切换后窗口滚动恒归零：移动端软键盘收起后 iOS Safari 等引擎会在
    // 文档上残留滚动偏移（列表页/底栏上方多出一段固定空隙），单页应用里
    // 路由切换是除“键盘收起”复位外的另一处兜底时机。回退/前进同样归零，
    // 不恢复 savedPosition——残留偏移一旦保留缺口就一直在。
    scrollBehavior: () => ({ left: 0, top: 0 }),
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
