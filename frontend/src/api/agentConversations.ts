// 票 68：统一对话列表（规划 §2.1，GET /agent/conversations）。单独成文件
// 是因为 endpoints.ts 已超过 800 行。查询参数：agent_id 必填；folder 可选；
// subtree 默认 0（只取 cwd 恰好等于 folder 的）；open=1 只取打开着的；分页
// page/limit（默认 50、上限 100）。回应 {items,total,page,limit} 已按
// updated_at 倒序排好。
import { request } from '@/api/client'
import { conversationPageSchema } from '@/api/conversationSchema'
import type { ConversationPage } from '@/api/conversationSchema'

export interface ConversationListQuery {
  agent_id: string
  folder?: string
  // subtree / open 接受布尔与 0/1 两种写法（服务端契约是 0/1）。
  subtree?: boolean | 0 | 1
  open?: boolean | 0 | 1
  page?: number
  limit?: number
}

// listConversations 拉某个助手的统一对话列表；空值不编进查询串（服务端
// 按契约缺省）。错误原样抛 ApiError。
export function listConversations(query: ConversationListQuery): Promise<ConversationPage> {
  const params = new URLSearchParams({ agent_id: query.agent_id })
  if (query.folder !== undefined && query.folder !== '') params.set('folder', query.folder)
  if (query.subtree !== undefined) {
    params.set('subtree', query.subtree === true || query.subtree === 1 ? '1' : '0')
  }
  if (query.open === true || query.open === 1) params.set('open', '1')
  if (query.page !== undefined) params.set('page', String(query.page))
  if (query.limit !== undefined) params.set('limit', String(query.limit))
  return request({
    method: 'GET',
    path: `/agent/conversations?${params.toString()}`,
    schema: conversationPageSchema,
  }).then((r) => r.data)
}