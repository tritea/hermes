// 路由表（remote-agent 票 45）：会话页合成一个聊天工具——/sessions 重定向
// 到 /chat（旧书签与深链照常到达），会话详情 /sessions/:id 保留，/chat
// 的 id 可省略（省略即列表态）。页内不再有层级路由。
// 路由切换滚动归零（移动端键盘收起后文档残留偏移的全局兜底之一）。
import { describe, expect, it } from 'vitest'
import type { RouteLocationNormalized } from 'vue-router'
import { createAppRouter, routes } from '@/router'

function routeOf(path: string): (typeof routes)[number] | undefined {
  return routes.find((route) => route.path === path)
}

describe('路由表（票 45）', () => {
  it('/sessions 重定向到 /chat', () => {
    const sessions = routeOf('/sessions')
    expect(sessions, '/sessions 路由必须存在（旧链接的落点）').toBeDefined()
    expect(sessions?.redirect).toBe('/chat')
    expect(sessions?.component, '列表页组件已移除，只剩重定向').toBeUndefined()
  })

  it('会话详情 /sessions/:id 保留（从对话页头部进入）', () => {
    const detail = routeOf('/sessions/:id')
    expect(detail?.name).toBe('session-detail')
    expect(detail?.component, '详情页仍有组件').toBeDefined()
  })

  it('/chat 的 id 可省略：列表态与对话态同一条路由', () => {
    const chat = routeOf('/chat/:id?')
    expect(chat?.name).toBe('chat-workspace')
    expect(chat?.component).toBeDefined()
  })

  it('路由切换后窗口滚动归零（scrollBehavior 恒返回左上原点）', () => {
    const router = createAppRouter()
    const to = {} as RouteLocationNormalized
    const from = {} as RouteLocationNormalized
    // 回退/前进也不恢复残留偏移：移动端键盘的文档级偏移一旦保留，
    // 列表页与底栏上方就永远多出一段空隙。
    expect(router.options.scrollBehavior?.(to, from, null)).toEqual({ left: 0, top: 0 })
    expect(router.options.scrollBehavior?.(to, from, { left: 12, top: 34 })).toEqual({ left: 0, top: 0 })
  })
})