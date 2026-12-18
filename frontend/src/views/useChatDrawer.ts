// 窄屏对话页的侧栏抽屉（票 53 的编排从 ChatWorkspaceView 拆出）：同一个
// ChatSidebar 从左侧滑出。首次打开才挂载，之后关闭只隐藏（v-show）——
// 侧栏自己的已加载状态与模块级缓存原样复用，第二次打开不重复请求。
// drawerPushed 抽屉打开时压入的历史条目：系统返回键先关抽屉（popstate），
// 不直接离开对话；手动关闭时把这层历史消费掉，URL 不变。
import { ref } from 'vue'

export function useChatDrawer() {
  const sidebarMounted = ref(false)
  const sidebarOpen = ref(false)
  let drawerPushed = false

  function openDrawer(): void {
    sidebarMounted.value = true
    sidebarOpen.value = true
    if (drawerPushed) return
    window.history.pushState({ ...(window.history.state ?? {}), chatDrawer: true }, '')
    drawerPushed = true
  }

  function closeDrawer(mode: 'manual' | 'select' = 'manual'): void {
    sidebarOpen.value = false
    if (mode === 'manual' && drawerPushed) {
      drawerPushed = false
      window.history.back()
      return
    }
    // 选会话离开时保留那份历史条目（马上要 push 新会话），不做 back——
    // 避免异步 popstate 与新导航打架。
    drawerPushed = false
  }

  function toggleDrawer(): void {
    if (sidebarOpen.value) closeDrawer('manual')
    else openDrawer()
  }

  // onDrawerOpen 抽屉里选中一条对话：先关抽屉再切会话（选择方回调）。
  function onDrawerOpen(id: string, open: (id: string) => void): void {
    closeDrawer('select')
    open(id)
  }

  // onPopState 系统返回键：抽屉开着就先关抽屉，留在当前对话。
  function onPopState(): void {
    if (!sidebarOpen.value) return
    drawerPushed = false
    sidebarOpen.value = false
  }

  // collapseOnWide 宽度跨过断点时收起抽屉：宽屏侧栏常驻，抽屉不该留着。
  function collapseOnWide(wide: boolean): void {
    if (wide) {
      sidebarOpen.value = false
      drawerPushed = false
    }
  }

  return { sidebarMounted, sidebarOpen, openDrawer, closeDrawer, toggleDrawer, onDrawerOpen, onPopState, collapseOnWide }
}
