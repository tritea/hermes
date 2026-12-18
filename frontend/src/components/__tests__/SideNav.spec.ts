// 桌面侧栏导航（remote-agent 票 45）：导航里的“会话”入口指向聊天页
// /chat（/sessions 只是重定向）。router-link 用替身渲染成带 data-to 的
// 锚点，断言点击去向而不依赖真实路由。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SideNav from '@/components/SideNav.vue'
import { mountWithApp } from '@/test-utils/mount'

vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/chat' }),
  useRouter: () => ({ replace: vi.fn(), push: vi.fn() }),
}))

const RouterLinkStub = {
  props: ['to'],
  template: '<a :data-to="to"><slot /></a>',
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
})

describe('SideNav（票 45）', () => {
  it('“对话”入口指向 /chat（票 55：界面统一说“对话”）', () => {
    const wrapper = mountWithApp(SideNav, { global: { stubs: { RouterLink: RouterLinkStub } } })
    const sessions = wrapper.find('[data-to="/chat"]')
    expect(sessions.exists()).toBe(true)
    expect(sessions.text()).toBe('对话')
    // 旧路径不再出现在导航里。
    expect(wrapper.find('[data-to="/sessions"]').exists()).toBe(false)
  })
})