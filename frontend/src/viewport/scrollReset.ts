// 文档滚动复位（移动端软键盘收起后输入区/列表页下方残留一条固定空隙）：
// 手机浏览器聚焦输入框时会把整个文档往上滚以露出输入区，键盘收起后部分
// 引擎（iOS Safari 等）不把滚动偏移还原，单页应用里路由切换也带不走它。
// 这里提供两件事：
// 1. resetWindowScrollWithFollowUps——立即归零一次，再在下一帧与 ~120ms 后
//    各补一次（iOS 还原得晚，一次常不够）；
// 2. installGlobalViewportScrollReset——应用级注册一次 visualViewport 监听，
//    键盘收起（高度回到 ≈innerHeight）的 resize/scroll 事件触发复位，对
//    所有页面生效。主修是布局根 100dvh + meta interactive-widget=resizes-content，
//    本模块只兜不支持这些的引擎。
import { isKeyboardClosed, readKeyboardViewport, type KeyboardViewport } from './keyboardViewport'

// iOS 在键盘收起后延迟还原滚动：下一帧补一次、再过约 120ms 补一次。
export const LATE_RESET_DELAY_MS = 120

// 模块级未决补拍：复位是幂等的，全局与输入框 blur 两个触发源共用一份
// 未决句柄；卸载/组件销毁时统一取消，避免卸载后再补拍。
let pendingRafId: number | null = null
let pendingTimeoutId: ReturnType<typeof setTimeout> | null = null

// 立即把窗口滚动归零（scrollTo + 两个文档级偏移，老引擎各认其一）。
export function resetWindowScroll(): void {
  if (typeof window.scrollTo === 'function') window.scrollTo(0, 0)
  if (document.documentElement) document.documentElement.scrollTop = 0
  if (document.body) document.body.scrollTop = 0
}

function scheduleFollowUps(): void {
  if (typeof window.requestAnimationFrame === 'function') {
    pendingRafId = window.requestAnimationFrame(() => {
      pendingRafId = null
      resetWindowScroll()
    })
  }
  pendingTimeoutId = setTimeout(() => {
    pendingTimeoutId = null
    resetWindowScroll()
  }, LATE_RESET_DELAY_MS)
}

// 复位一次并安排两次补拍。
export function resetWindowScrollWithFollowUps(): void {
  resetWindowScroll()
  scheduleFollowUps()
}

// 取消未决的补拍（组件卸载/全局卸载时调用；没有则原样通过）。
export function cancelPendingScrollResetFollowUps(): void {
  if (pendingRafId !== null && typeof window.cancelAnimationFrame === 'function') {
    window.cancelAnimationFrame(pendingRafId)
    pendingRafId = null
  }
  if (pendingTimeoutId !== null) {
    clearTimeout(pendingTimeoutId)
    pendingTimeoutId = null
  }
}

export interface InstallGlobalScrollResetOptions {
  // 键盘视口。缺省读 window.visualViewport；显式 null 强制空转（测试用）。
  viewport?: KeyboardViewport | null
}

// 已注册时的卸载句柄；未注册时为 null——install 以它做幂等护栏。
let detach: (() => void) | null = null

// 应用级注册一次（main.ts 调用）。重复调用不叠加监听，返回现有卸载句柄。
export function installGlobalViewportScrollReset(
  options: InstallGlobalScrollResetOptions = {},
): () => void {
  if (detach !== null) return detach

  const viewport = options.viewport !== undefined ? options.viewport : readKeyboardViewport()
  if (viewport === null) {
    detach = () => {
      detach = null
    }
    return detach
  }

  const onViewportEvent = (): void => {
    if (isKeyboardClosed(viewport)) resetWindowScrollWithFollowUps()
  }
  viewport.addEventListener('resize', onViewportEvent)
  viewport.addEventListener('scroll', onViewportEvent)

  detach = () => {
    viewport.removeEventListener('resize', onViewportEvent)
    viewport.removeEventListener('scroll', onViewportEvent)
    cancelPendingScrollResetFollowUps()
    detach = null
  }
  return detach
}

// 卸载全局监听并取消未决补拍（未安装时是安全的空操作）。
export function uninstallGlobalViewportScrollReset(): void {
  detach?.()
}
