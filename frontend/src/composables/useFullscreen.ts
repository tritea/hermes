// 全屏状态的组合式封装（对话页头部与侧栏两级头部共用，按钮组件是
// ChatFullscreenButton）：supported 是环境能力（isFullscreenSupported 的
// 响应式读法，每实例求值一次）；active 跟随 document 的 fullscreenchange
// ——fullscreenElement 非空即在全屏（null 与 undefined 都算不在，jsdom
// 常缺该属性）；toggle 走 utils 的 toggleFullscreen（含竖屏锁定）。
// fullscreenchange 监听每个调用方各挂一份，卸载即摘；document 缺席或没
// 有事件能力（SSR/极老环境）时退化为常假，不挂监听。
import { computed, onBeforeUnmount, ref } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { isFullscreenSupported, toggleFullscreen } from '@/utils/fullscreen'

export interface UseFullscreenReturn {
  supported: ComputedRef<boolean>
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
  const supported = computed(() => isFullscreenSupported())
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

  return { supported, active, toggle }
}
