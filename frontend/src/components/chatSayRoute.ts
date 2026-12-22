// 票 73 消息级标注的文案键唯一映射（计划 §1.4/§2.5）：route → 文案键、
// 指令状态委托既有 interjectionStatusKey（单一文案源）、route 分类。
// 纯函数，输入不被改动。
import type { SayRoute } from '@/api/conversationSchema'
import { interjectionStatusKey } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'

// sayRouteNoteKey 把统一发话的 route 映射到标注文案键：web_direct →
// chatConversation.route.webDirect；web_resume → chatConversation.route.webResume；
// inbox → chatInterject.deliveredInbox；queued → chatInterject.queued；
// 空串/未知 → 空串（不渲染标注）。
export function sayRouteNoteKey(route: SayRoute | ''): string {
  switch (route) {
    case 'web_direct':
      return 'chatConversation.route.webDirect'
    case 'web_resume':
      return 'chatConversation.route.webResume'
    case 'inbox':
      return 'chatInterject.deliveredInbox'
    case 'queued':
      return 'chatInterject.queued'
    default:
      return ''
  }
}

// instructionNoteKey 是指令气泡状态行的文案键：委托既有状态机
// interjectionStatusKey（queued/delivered(inbox/turn_end/followup)/cancelled/
// expired，未知状态回退排队中），不重复实现。
export function instructionNoteKey(item: Pick<InterjectionItem, 'status' | 'deliveredVia'>): string {
  return interjectionStatusKey(item)
}

// isInstructionRoute 报告 route 是否走指令路径（inbox/queued：消息由指令
// 气泡渲染，乐观回显应撤掉）。
export function isInstructionRoute(route: SayRoute | ''): boolean {
  return route === 'inbox' || route === 'queued'
}

// isWebRoute 报告 route 是否走网页路径（web_direct/web_resume：消息由回显
// 与持久化行渲染，route 写到回显上作标注）。
export function isWebRoute(route: SayRoute | ''): boolean {
  return route === 'web_direct' || route === 'web_resume'
}
