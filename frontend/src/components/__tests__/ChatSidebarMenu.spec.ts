// 侧栏第二层“⋯”菜单组件用例（票 55 审查 ⑪ 的菜单语义；票 68 拆成
// ChatSidebarMenu.vue + useChatSidebarMenu.ts）：在线才渲染、aria 状态、
// 点外面或 Esc 收起、点菜单项上抛 stopAll 并收起、busy 禁用、父组件可
// 通过 ref 的 close 收起。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import ChatSidebarMenu from '@/components/ChatSidebarMenu.vue'
import { mountWithApp } from '@/test-utils/mount'

enableAutoUnmount(afterEach)

async function flush(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function mountMenu(online = true, busy = false): VueWrapper {
  return mountWithApp(ChatSidebarMenu, { props: { online, busy } }) as VueWrapper
}

describe('ChatSidebarMenu', () => {
  it('助手离线：整个菜单不渲染', () => {
    const wrapper = mountMenu(false)
    expect(wrapper.find('[data-testid="chat-agent-menu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
  })

  it('带 aria 状态；点开有“停止全部”，点击上抛 stopAll 并收起', async () => {
    const wrapper = mountMenu()
    const button = wrapper.find('[data-testid="chat-agent-menu"]')
    expect(button.attributes('aria-haspopup')).toBe('menu')
    expect(button.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)

    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')
    const item = wrapper.find('[data-testid="chat-stop-all"]')
    expect(item.exists()).toBe(true)
    expect(item.attributes('disabled')).toBeUndefined()

    await item.trigger('click')
    expect(wrapper.emitted('stopAll')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), '点后收起').toBe(false)
  })

  it('busy：停止全部菜单项禁用', async () => {
    const wrapper = mountMenu(true, true)
    await wrapper.find('[data-testid="chat-agent-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="chat-stop-all"]').attributes('disabled')).toBeDefined()
  })

  it('点外面或按 Esc 收起；菜单内的 pointerdown 不收起', async () => {
    const wrapper = mountMenu()
    const button = wrapper.find('[data-testid="chat-agent-menu"]')
    await button.trigger('click')
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(true)

    // 菜单内部（wrap 内）的 pointerdown 不收起。
    wrapper.find('.chat-sidebar-menu__list').element.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), '菜单内不收起').toBe(true)

    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), '点外面收起').toBe(false)

    await button.trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), 'Esc 收起').toBe(false)
  })

  it('父组件可通过 ref 的 close 收起', async () => {
    const wrapper = mountMenu()
    await wrapper.find('[data-testid="chat-agent-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(true)
    ;(wrapper.vm as unknown as { close: () => void }).close()
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
  })
})