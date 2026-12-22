// 页头“⋯”菜单组件用例（票 73 统一输入）：把“在电脑上继续”“复制一份
// 继续”移到页头（挂起倒计时与“结束等待”在输入框上方临时行，不在此）；
// 无可用项按钮不渲染、点外面/Esc
// 收起、点击菜单项上抛并收起、busy/holdEnding 禁用、父组件可通过 ref 收起。
import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import ChatHeaderMenu from '@/components/ChatHeaderMenu.vue'
import { mountWithApp } from '@/test-utils/mount'

enableAutoUnmount(afterEach)

async function flush(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 0))
}

interface MenuProps {
  canContinueComputer?: boolean
  canFork?: boolean
  busy?: boolean
}

function mountMenu(props: MenuProps = {}): VueWrapper {
  return mountWithApp(ChatHeaderMenu, { props }) as VueWrapper
}

describe('ChatHeaderMenu（票 73）', () => {
  it('没有任何可用项：按钮与菜单都不渲染', () => {
    const wrapper = mountMenu()
    expect(wrapper.find('[data-testid="chat-header-menu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="menu-continue-computer"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(false)
  })

  it('“在电脑上继续”：点开出现菜单项，点击上抛 continueComputer 并收起', async () => {
    const wrapper = mountMenu({ canContinueComputer: true })
    const trigger = wrapper.find('[data-testid="chat-header-menu"]')
    expect(trigger.attributes('aria-haspopup')).toBe('menu')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="menu-continue-computer"]').exists()).toBe(false)

    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    const item = wrapper.find('[data-testid="menu-continue-computer"]')
    expect(item.text()).toBe('在电脑上继续')
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(false)
    await item.trigger('click')
    expect(wrapper.emitted('continueComputer')).toHaveLength(1)
    expect(wrapper.find('[data-testid="menu-continue-computer"]').exists(), '点后收起').toBe(false)
  })

  it('“复制一份继续”：点击上抛 fork 并收起；两项可并列', async () => {
    const wrapper = mountMenu({ canFork: true })
    await wrapper.find('[data-testid="chat-header-menu"]').trigger('click')
    const fork = wrapper.find('[data-testid="menu-fork"]')
    expect(fork.text()).toBe('复制一份继续')
    await fork.trigger('click')
    expect(wrapper.emitted('fork')).toHaveLength(1)
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(false)

    const both = mountMenu({ canContinueComputer: true, canFork: true })
    await both.find('[data-testid="chat-header-menu"]').trigger('click')
    expect(both.find('[data-testid="menu-continue-computer"]').exists()).toBe(true)
    expect(both.find('[data-testid="menu-fork"]').exists()).toBe(true)
  })

  it('busy：菜单项禁用，点击不上抛', async () => {
    const wrapper = mountMenu({ canContinueComputer: true, canFork: true, busy: true })
    await wrapper.find('[data-testid="chat-header-menu"]').trigger('click')
    const continueItem = wrapper.find('[data-testid="menu-continue-computer"]')
    expect(continueItem.attributes('disabled')).toBeDefined()
    await continueItem.trigger('click')
    expect(wrapper.emitted('continueComputer')).toBeUndefined()
    expect(wrapper.find('[data-testid="menu-fork"]').attributes('disabled')).toBeDefined()
  })

  it('点外面或按 Esc 收起；菜单内 pointerdown 不收起；ref 可收起', async () => {
    const wrapper = mountMenu({ canFork: true })
    const trigger = wrapper.find('[data-testid="chat-header-menu"]')
    await trigger.trigger('click')
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(true)

    wrapper.find('.chat-header-menu__list').element.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flush()
    expect(wrapper.find('[data-testid="menu-fork"]').exists(), '菜单内不收起').toBe(true)

    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flush()
    expect(wrapper.find('[data-testid="menu-fork"]').exists(), '点外面收起').toBe(false)

    await trigger.trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(wrapper.find('[data-testid="menu-fork"]').exists(), 'Esc 收起').toBe(false)

    await trigger.trigger('click')
    ;(wrapper.vm as unknown as { close: () => void }).close()
    await flush()
    expect(wrapper.find('[data-testid="menu-fork"]').exists(), 'ref.close 收起').toBe(false)
  })
})
