// 票 72：对话名字的统一规则（纯函数）——侧栏对话行、对话页顶部标题与会话
// 详情页的会话名都调用这一份。优先级：显式标题（/rename 过）→ last_prompt
// （最近一条用户提问，服务端已规范化并截到 120 字）→ 调用方给的原有回退
// （侧栏：扫描摘要/未命名对话；页头与详情：展示名/项目名/会话 ID）。
// 输入对象不被改动。
export interface ConversationNameParts {
  title?: string
  lastPrompt?: string
  fallback: string
}

export function conversationDisplayName(parts: ConversationNameParts): string {
  if (parts.title !== undefined && parts.title !== '') return parts.title
  if (parts.lastPrompt !== undefined && parts.lastPrompt !== '') return parts.lastPrompt
  return parts.fallback
}
