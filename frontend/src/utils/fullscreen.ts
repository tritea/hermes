// 竖屏全屏（remote-agent 票 45，spec 决策 51；票 61 修订）：页头与侧栏
// 头部的全屏按钮切换整页全屏。iOS Safari 等不支持的环境（document.
// fullscreenEnabled 缺省为假）按钮照样渲染，不再整个隐藏——点击时由按
// 钮组件给一句白话说明（换 Chrome 打开或添加到主屏幕）。
// 判定在调用时读 document，不在模块加载期缓存——测试替换能力后立即生效。
//
// 竖屏锁定（像原生 app 的附带体验）：进入全屏后尝试 screen.orientation
// .lock('portrait')，退出时解锁。锁定是增强动作——引擎没有 orientation
// 对象、lock 不是函数、拒绝（Promise 拒绝或个别引擎同步抛错）都静默跳
// 过，全屏本身不受影响；桌面浏览器与 iOS Safari 大多会走“跳过”分支。
//
// 票 71 A 另提供全屏状态的响应式判定（见文末 useFullscreenActive）。
import { readonly, ref } from 'vue'
import type { Ref } from 'vue'

// isFullscreenSupported 报告当前环境能否用 Fullscreen API 让页面全屏。
export function isFullscreenSupported(): boolean {
  if (typeof document === 'undefined') return false
  return document.fullscreenEnabled === true && typeof document.documentElement.requestFullscreen === 'function'
}

// isFullscreenNow 全屏与否的当前判定：fullscreenElement 非空即在全屏
// （null 与 undefined 都算不在——jsdom 常缺该属性）。组合式判定
// （useFullscreen、useFullscreenActive）共用的唯一事实源。
export function isFullscreenNow(): boolean {
  if (typeof document === 'undefined') return false
  return document.fullscreenElement !== null && document.fullscreenElement !== undefined
}

// orientationOf 取当前的 screen.orientation：对象缺席（jsdom/老引擎）按
// null 收，调用方据此跳过。
function orientationOf(): ScreenOrientation | null {
  if (typeof screen === 'undefined' || screen === null) return null
  return screen.orientation ?? null
}

// lockPortrait 全屏后锁竖屏：多数引擎只在全屏里接受 lock，且可能拒绝具
// 体方向（用户手势外、桌面浏览器）——拒绝与同步抛错都按“锁不了”收。
function lockPortrait(): void {
  const orientation = orientationOf()
  if (orientation === null || typeof orientation.lock !== 'function') return
  try {
    void orientation.lock('portrait').catch(() => {
      // 增强动作：拒绝锁向不是错误状态，不需要提示。
    })
  } catch {
    // 个别引擎 lock 同步抛错：同样静默。
  }
}

// unlockOrientation 退出全屏时解除竖屏锁定（best-effort，失败不提示）。
function unlockOrientation(): void {
  const orientation = orientationOf()
  if (orientation === null || typeof orientation.unlock !== 'function') return
  try {
    orientation.unlock()
  } catch {
    // 增强动作：解除失败不是错误状态。
  }
}

// toggleFullscreen 在全屏与窗口间切换：已全屏则退出（顺带解锁竖屏），
// 否则请求整页全屏并在成功后锁竖屏。浏览器拒绝（权限/用户手势缺失）时
// 静默——按钮是增强，抛错没有可做的事；调用方不需要区分“拒绝”与“切
// 换成功”。
export async function toggleFullscreen(): Promise<void> {
  if (typeof document === 'undefined') return
  try {
    if (document.fullscreenElement !== null && document.fullscreenElement !== undefined) {
      await document.exitFullscreen()
      unlockOrientation()
      return
    }
    if (typeof document.documentElement.requestFullscreen !== 'function') return
    await document.documentElement.requestFullscreen()
    lockPortrait()
  } catch {
    // 增强动作：浏览器拒绝全屏不是错误状态，不需要提示。
  }
}

// —— 票 71 A：全屏状态的响应式判定（模块级单例）——

// fullscreenActiveRef 全屏状态的共享源：fullscreenchange 时对齐当前判定。
const fullscreenActiveRef = ref(false)
// fullscreenActive 只读视图：订阅方拿到同一份（模块单例），写不进去。
const fullscreenActive = readonly(fullscreenActiveRef)
// fullscreenWatching 监听已挂的标记：首个订阅者到来时挂一次，此后多处订
// 阅不重复挂、也不摘（页面级状态与应用同生命周期）。
let fullscreenWatching = false

function syncFullscreenActive(): void {
  fullscreenActiveRef.value = isFullscreenNow()
}

// useFullscreenActive 订阅全屏状态：返回只读的响应式布尔，多个订阅者共
// 享同一份状态与同一个 fullscreenchange 监听。订阅时现读一次 document——
// 与本模块其余判定同一口径，不在模块加载期缓存，测试替换能力后立即生效；
// document 缺席或没有事件能力（SSR/极老环境）时不挂监听，退化为常假。
export function useFullscreenActive(): Readonly<Ref<boolean>> {
  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
    if (!fullscreenWatching) {
      fullscreenWatching = true
      document.addEventListener('fullscreenchange', syncFullscreenActive)
    }
  }
  syncFullscreenActive()
  return fullscreenActive
}
