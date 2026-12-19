// 图片气泡的取图状态机（票 56，ADR-0015）：滚到可见才取、助手离线不发
// 请求（占位状态直接给文案）、恢复在线自动补图、其余失败手动重试；取到
// 的 blob 只在本组件存活期持有（objectURL 换图即撤销、卸载即撤销）——
// 离开对话即释放，不进任何缓存。可见性判定用 IntersectionObserver
// （rootMargin 提前一点取，滚动到位时图已在路上）；环境没有观察器
// （jsdom/极老浏览器）按可见处理，保证功能可用。
//
// 注意：可见性绑定用 watch(target) 而不是 watchPostEffect——watch 的回调
// 不进依赖追踪，回调里调用 maybeStart（它读 state/visible/online）不会把
// 这些读进 effect 依赖；用 watchEffect 会让“取图失败→写状态→effect 重跑
// →再次取图”变成无限循环（票 56 实测 jsdom 路径踩中过）。
import { onScopeDispose, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import type { AgentMessage } from '@/api/schema'
import { fetchChatImage } from '@/api/images'
import type { ImageProgress, SessionImageVariant } from '@/api/images'

// ChatImageState 是气泡的占位状态：
// - idle：还没进入视野（或还没轮到它）；
// - loading：取图中（骨架）；
// - ready：预览图已就绪；
// - offline：远程助手不在线（不发无谓请求；恢复在线自动补）；
// - gone：图已不在电脑上（404，人工重试）；
// - error：其余失败（人工重试）。
export type ChatImageState = 'idle' | 'loading' | 'ready' | 'offline' | 'gone' | 'error'

export interface UseChatImageOptions {
  sessionID: string
  message: AgentMessage
  // agentOnline 是面板侧的在线判定（agentOffline 取反）；未知按在线处理
  // ——让取图自己用 409 收敛，不凭猜测挡住能取的图。
  agentOnline: Ref<boolean> | ComputedRef<boolean>
  variant?: SessionImageVariant
}

export interface UseChatImageReturn {
  state: Ref<ChatImageState>
  url: Ref<string | null>
  progress: Ref<ImageProgress | null>
  // target 绑到模板的元素上（观察器挂它）。
  target: Ref<HTMLElement | null>
  retry: () => void
}

export function useChatImage(options: UseChatImageOptions): UseChatImageReturn {
  const variant = options.variant ?? 'preview'
  const state = ref<ChatImageState>('idle')
  const url = ref<string | null>(null)
  const progress = ref<ImageProgress | null>(null)
  const target = ref<HTMLElement | null>(null)
  const visible = ref(false)

  // 卸载保护：在途的取图完成时不再把状态写进已销毁的组件，blob 当场撤销。
  let disposed = false
  onScopeDispose(() => {
    disposed = true
    releaseUrl()
  })

  function releaseUrl(): void {
    if (url.value !== null && typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
      URL.revokeObjectURL(url.value)
    }
    url.value = null
  }

  async function start(): Promise<void> {
    if (state.value === 'loading') return
    state.value = 'loading'
    progress.value = null
    try {
      const blob = await fetchChatImage(options.sessionID, options.message, variant, (p) => {
        progress.value = p
      })
      if (disposed) return
      releaseUrl()
      url.value = URL.createObjectURL(blob)
      state.value = 'ready'
    } catch (err) {
      if (disposed) return
      // 错误分支按稳定错误码收敛（api.md 第 8 节）：404 图已不在；离线
      // 409/504 都是 agent_offline；其余归入可重试的一般失败。
      const code = err instanceof Error && 'code' in err ? String((err as { code: unknown }).code) : ''
      if (code === 'not_found') state.value = 'gone'
      else if (code === 'agent_offline') state.value = 'offline'
      else state.value = 'error'
    }
  }

  // maybeStart 是唯一的启动闸：可见 + 在线才取；离线且还没请求过时直接
  // 给占位状态（不发无谓请求）；gone/error 只听人工重试。
  function maybeStart(): void {
    if (!visible.value || disposed) return
    if (!options.agentOnline.value) {
      if (state.value === 'idle') state.value = 'offline'
      return
    }
    if (state.value === 'idle' || state.value === 'offline') start()
  }

  watch(visible, () => maybeStart())
  // 恢复在线（离线→在线的翻转）：屏幕里的占位自动补图。
  watch(options.agentOnline, (online, previous) => {
    if (online && previous === false) maybeStart()
  })

  // 观察器挂 target：进入（或接近）视野才取。回调里不读响应式状态
  // （见文件头注的依赖追踪说明）。
  watch(
    target,
    (el, _previous, onCleanup) => {
      if (el === null) return
      if (typeof IntersectionObserver === 'undefined') {
        visible.value = true
        maybeStart()
        return
      }
      const io = new IntersectionObserver(
        (entries) => {
          visible.value = entries.some((entry) => entry.isIntersecting)
          maybeStart()
        },
        { rootMargin: '200px' },
      )
      io.observe(el)
      onCleanup(() => io.disconnect())
    },
    { immediate: true },
  )

  function retry(): void {
    if (state.value === 'loading' || state.value === 'ready') return
    if (disposed) return
    start()
  }

  return { state, url, progress, target, retry }
}
