// 桌面快捷键（票 P2-04）：收件箱与请求详情共用的键位映射与焦点保护。
// 纯函数集中在这里，页面只把动作接上；Vitest 覆盖键位矩阵。
//
// 刻意不提供“同意”的单键：同意必须两步（点击或鼠标），
// 单键只覆盖 J/K/D/H/E。
import { onBeforeUnmount, onMounted } from 'vue'

export type ShortcutAction = 'next' | 'previous' | 'deny' | 'handback' | 'focus-deny'

const keyActions: Readonly<Record<string, ShortcutAction>> = {
  j: 'next',
  k: 'previous',
  d: 'deny',
  h: 'handback',
  e: 'focus-deny',
}

// actionForKey 返回键位对应的动作；没有绑定的键（包括 a/enter/space）
// 一律返回 null。输入统一转小写，Shift+J 等同 j。
export function actionForKey(key: string): ShortcutAction | null {
  return keyActions[key.toLowerCase()] ?? null
}

// isEditableTarget 报告焦点是否在可编辑控件里：输入框、文本域、下拉框
// 或 contenteditable。此时快捷键必须让路给正常输入。
export function isEditableTarget(target: EventTarget | null): boolean {
  if (target === null || !(target instanceof HTMLElement)) return false
  if (target.isContentEditable) return true
  const tag = target.tagName.toLowerCase()
  if (tag === 'input' || tag === 'textarea' || tag === 'select') return true
  return target.closest('[contenteditable="true"]') !== null
}

// shouldHandleShortcut 是事件级判断：焦点在可编辑控件、带修饰键或事件
// 已被处理时都不响应。
export function shouldHandleShortcut(event: {
  key: string
  target: EventTarget | null
  defaultPrevented?: boolean
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
}): boolean {
  if (event.defaultPrevented === true) return false
  if (event.ctrlKey === true || event.metaKey === true || event.altKey === true) return false
  if (isEditableTarget(event.target)) return false
  return actionForKey(event.key) !== null
}

export type ShortcutHandlers = Partial<Record<ShortcutAction | 'help', () => void>>

// useKeyboardShortcuts 在挂载期间监听 window 的 keydown；卸载时移除。
// “?” 打开帮助浮层，其余键按映射分发。allow 没有键位，永远不会被触发。
export function useKeyboardShortcuts(handlers: ShortcutHandlers): void {
  function onKeydown(event: KeyboardEvent): void {
    if (event.defaultPrevented) return
    if (event.key === '?' && !isEditableTarget(event.target)) {
      event.preventDefault()
      handlers.help?.()
      return
    }
    if (!shouldHandleShortcut(event)) return
    const action = actionForKey(event.key)
    if (action === null) return
    event.preventDefault()
    handlers[action]?.()
  }

  onMounted(() => window.addEventListener('keydown', onKeydown))
  onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
}