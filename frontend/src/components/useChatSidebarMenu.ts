// 侧栏第二层“⋯”菜单的收起逻辑（票 55 审查 ⑪ 从 ChatSidebar 抽出；票 68
// 规划 §3 C2 第 4 步）：点外面或 Esc 收起；监听只在开着的时候挂，关闭/卸载
// 即摘。菜单的开合与容器元素由 ChatSidebarMenu 使用，父组件需要收起时调
// close（切换助手、点开对话后不留开着的浮层）。
import { onBeforeUnmount, ref, watch } from 'vue'
import type { Ref } from 'vue'

export interface ChatSidebarMenuState {
  menuOpen: Ref<boolean>
  menuWrapRef: Ref<HTMLElement | null>
  close: () => void
  toggle: () => void
}

export function useChatSidebarMenu(): ChatSidebarMenuState {
  const menuOpen = ref(false)
  const menuWrapRef = ref<HTMLElement | null>(null)

  function close(): void {
    menuOpen.value = false
  }

  function toggle(): void {
    menuOpen.value = !menuOpen.value
  }

  function onDocPointerDown(event: Event): void {
    const el = menuWrapRef.value
    if (el !== null && event.target instanceof Node && el.contains(event.target)) return
    menuOpen.value = false
  }

  function onDocKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') menuOpen.value = false
  }

  watch(menuOpen, (open) => {
    if (open) {
      document.addEventListener('pointerdown', onDocPointerDown, true)
      document.addEventListener('keydown', onDocKeydown)
    } else {
      document.removeEventListener('pointerdown', onDocPointerDown, true)
      document.removeEventListener('keydown', onDocKeydown)
    }
  })

  onBeforeUnmount(() => {
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeydown)
  })

  return { menuOpen, menuWrapRef, close, toggle }
}