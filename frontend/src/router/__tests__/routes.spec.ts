// 路由表（remote-agent 票 45）：会话页合成一个聊天工具——/sessions 重定向
// 到 /chat（旧书签与深链照常到达），会话详情 /sessions/:id 保留，/chat
// 的 id 可省略（省略即列表态）。页内不再有层级路由。
import { describe, expect, it } from 'vitest'
import { routes } from '@/router'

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
})