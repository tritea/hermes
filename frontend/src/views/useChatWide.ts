// 对话工作台的宽窄断点（从 ChatWorkspaceView 拆出，控制行数；票 45 的
// 双栏/单栏两态）：≥900px 桌面双栏，窄屏单栏两态。media 监听随组件挂载
// 与卸载；返回的 isWide 是响应式布尔值。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { Ref } from 'vue'

export const WIDE_QUERY = '(min-width: 900px)'

export function useChatWide(): Ref<boolean> {
  const isWide = ref(false)
  let list: MediaQueryList | null = null

  const apply = (): void => {
    isWide.value = list?.matches === true
  }

  onMounted(() => {
    if (typeof window.matchMedia !== 'function') return
    list = window.matchMedia(WIDE_QUERY)
    apply()
    if (typeof list.addEventListener === 'function') list.addEventListener('change', apply)
    else if (typeof list.addListener === 'function') list.addListener(apply)
  })

  onBeforeUnmount(() => {
    if (list === null) return
    if (typeof list.removeEventListener === 'function') list.removeEventListener('change', apply)
    else if (typeof list.removeListener === 'function') list.removeListener(apply)
    list = null
  })

  return isWide
}