// 输入框 blur 触发的文档滚动复位（对话页输入区的对症兜底）：手机键盘
// 弹出时浏览器把文档顶上去露出输入框，收起后 iOS Safari 等引擎不还原偏移
// ——输入区从此悬空、下方留出一条固定空隙。这里的复位是“立即 + 下一帧 +
// ~120ms 后”各一次；全局的 visualViewport“键盘收起”监听与应用初始化在
// src/viewport/scrollReset（main.ts 注册一次），本组合式只补对话页输入框
// blur 这一个触发源。
import { onScopeDispose, watch, type Ref } from 'vue'
import { cancelPendingScrollResetFollowUps, resetWindowScrollWithFollowUps } from '@/viewport/scrollReset'

export interface UseViewportScrollResetOptions {
  // 触发立即复位的输入元素（监听 blur）。van-field 的内部 textarea 要等
  // 组件挂载后才拿得到，所以传 ref、由 watch 在填上时再装监听。
  blurTarget?: Ref<EventTarget | null> | null
}

export function useViewportScrollReset(options: UseViewportScrollResetOptions = {}): void {
  const blurTarget = options.blurTarget ?? null

  const stopWatch =
    blurTarget !== null
      ? watch(
          blurTarget,
          (el, _prev, onCleanup) => {
            if (el === null || typeof el.addEventListener !== 'function') return
            el.addEventListener('blur', onBlur)
            onCleanup(() => el.removeEventListener('blur', onBlur))
          },
          { immediate: true },
        )
      : null

  onScopeDispose(() => {
    stopWatch?.()
    cancelPendingScrollResetFollowUps()
  })
}

function onBlur(): void {
  resetWindowScrollWithFollowUps()
}
