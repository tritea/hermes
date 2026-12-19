// 键盘视口的类型与判定（移动端软键盘收起后文档滚动复位，remote-agent 票
// 后的车轮修复）：iOS Safari 等引擎在键盘收起后不还原文档滚动偏移，键盘
// 弹出时 visualViewport 变矮、收起后回到 ≈innerHeight——这就是“已收起”
// 的判定依据。布局根 100dvh + meta interactive-widget 是主修，本模块只是
// 不支持的引擎上的兜底。
// 只取真实 VisualViewport 用到的子集：结构与真值结构兼容，测试可注入替身。
export interface KeyboardViewport {
  readonly height: number
  addEventListener(type: 'resize' | 'scroll', listener: () => void): void
  removeEventListener(type: 'resize' | 'scroll', listener: () => void): void
}

// 视口高度回到全高的容差（px）：留一点浏览器取整/缩放的余量。
export const KEYBOARD_CLOSED_TOLERANCE_PX = 4

// 读当前键盘视口；jsdom、老 WebView 等没有 visualViewport 时返回 null。
export function readKeyboardViewport(): KeyboardViewport | null {
  const vv = (window as { visualViewport?: KeyboardViewport | null }).visualViewport
  return vv ?? null
}

// 键盘是否已收起：视口高度回到 ≈innerHeight 即视为收起。
export function isKeyboardClosed(viewport: KeyboardViewport): boolean {
  return viewport.height >= window.innerHeight - KEYBOARD_CLOSED_TOLERANCE_PX
}
