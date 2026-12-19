// 全屏状态的组合式封装（对话页与侧栏两级头部、共用页头、收件箱头部共用，
// 按钮组件是 ChatFullscreenButton）：active 跟随 document 的 fullscreenchange
// ——fullscreenElement 非空即在全屏（null 与 undefined 都算不在，jsdom
// 常缺该属性）；toggle 走 utils 的 toggleFullscreen（含竖屏锁定）。
// fullscreenchange 监听每个调用方各挂一份，卸载即摘；document 缺席或没
// 有事件能力（SSR/极老环境）时退化为常假，不挂监听。
// 环境能力不在这里判（票 61）：按钮在任何环境都渲染，点击时由按钮组件
// 现读 isFullscreenSupported——不支持就给一句说明，不再按能力隐藏按钮。
import { onBeforeUnmount, ref } from 'vue'
import type { Ref } from 'vue'
import { toggleFullscreen } from '@/utils/fullscreen'

export interface UseFullscreenReturn {
  active: Ref<boolean>
  toggle: () => Promise<void>
}

// isFullscreenNow 全屏与否的当前判定：fullscreenElement 非空（jsdom 缺
// 该属性时读到 undefined，同样按不在全屏收）。
function isFullscreenNow(): boolean {
  if (typeof document === 'undefined') return false
  return document.fullscreenElement !== null && document.fullscreenElement !== undefined
}

export function useFullscreen(): UseFullscreenReturn {
  const active = ref(isFullscreenNow())

  // sync fullscreenchange 只在进出全屏时发：把 active 对齐到当前状态。
  const sync = (): void => {
    active.value = isFullscreenNow()
  }

  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
    document.addEventListener('fullscreenchange', sync)
    onBeforeUnmount(() => {
      document.removeEventListener('fullscreenchange', sync)
    })
  }

  async function toggle(): Promise<void> {
    await toggleFullscreen()
  }

  return { active, toggle }
}
