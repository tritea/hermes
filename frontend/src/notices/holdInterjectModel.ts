// 留话说明文案键的纯函数模型（票 70；审查修复 1 增加加载中/加载失败）：
// 收件箱挂起卡片、提醒详情与会话详情共用。输入不被改动（不可变约定）。
import type { InterjectGate } from '@/api/schema'
import type { FollowTarget } from '@/components/chatViewModel'

// HoldInterjectStatus 是详情与远程助手列表的加载状态。
export type HoldInterjectStatus = 'loading' | 'ready' | 'failed'

// HoldInterjectNote 说明行的文案键：空串表示页面显示各自的默认提示。
export type HoldInterjectNote =
  | ''
  | 'chatInterject.noteOffline'
  | 'chatInterject.noHook'
  | 'holdInterject.noAgent'
  | 'holdInterject.loading'
  | 'holdInterject.loadFailed'

export interface HoldInterjectNoteInput {
  status: HoldInterjectStatus
  // interject 详情里的插话块；null 表示详情还没拿到或没有插话块，不能
  // 当作“没装 hook”。
  interject: InterjectGate | null
  target: FollowTarget
}

// holdInterjectNoteKey 给说明行的文案键，判定顺序与代码一致：
// 1. 详情明确说 enabled 不是 true → 没装 hook（只取决于详情，助手列表
//    还在加载/失败时也成立）；
// 2. 还在加载 → loading；失败 → loadFailed；
// 3. interject 为 null（详情里没有插话块）→ loadFailed，不误报没装 hook；
// 4. 选不到目标助手（notAllowed/ambiguous/offline）→ noAgent；
// 5. 目标助手离线 → noteOffline；
// 6. 都就绪 → 空串（页面显示各自的默认提示）。
export function holdInterjectNoteKey(input: HoldInterjectNoteInput): HoldInterjectNote {
  if (input.interject !== null && input.interject.enabled !== true) return 'chatInterject.noHook'
  if (input.status === 'loading') return 'holdInterject.loading'
  if (input.status === 'failed') return 'holdInterject.loadFailed'
  if (input.interject === null) return 'holdInterject.loadFailed'
  if (input.target.state !== 'ready') return 'holdInterject.noAgent'
  if (!input.target.online) return 'chatInterject.noteOffline'
  return ''
}