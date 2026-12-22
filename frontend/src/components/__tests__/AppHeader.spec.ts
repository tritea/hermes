// AppHeader 用例（票 61）：全屏按钮默认在动作区最右渲染（testid =
// app-fullscreen，图标必须是画出来的内联 SVG——旧 van-icon 字形缺失渲染
// 成透明空白的教训）；fullscreen=false 时页面可关掉（桌面对话页侧栏常驻
// 自带一个，同屏不出现两个）。返回键与标题是既有契约，一并钉住。
import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import AppHeader from '@/components/AppHeader.vue'
import { mountWithApp } from '@/test-utils/mount'

// HeaderExtra 动作插槽的替身（一个带 testid 的按钮）：字符串插槽会渲染
// 成文本节点、测不了子元素次序，所以用真组件（对象式 setup）。
const HeaderExtra = defineComponent({
  setup() {
    return () => h('button', { 'data-testid': 'header-extra', type: 'button' }, 'X')
  },
})

function mountHeader(options: { props?: Record<string, unknown>; slots?: Record<string, unknown> } = {}): VueWrapper {
  return mountWithApp(AppHeader, {
    props: { title: '历史', ...options.props },
    slots: options.slots,
  }) as VueWrapper
}

enableAutoUnmount(afterEach)

describe('AppHeader（票 61：默认带全屏按钮）', () => {
  it('默认渲染全屏按钮：app-fullscreen 在场且图标 SVG 在场', () => {
    const wrapper = mountHeader()
    const button = wrapper.find('[data-testid="app-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.element.querySelector('svg'), '图标真的画出来').not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
  })

  it('fullscreen=false：不渲染全屏按钮，标题与返回键照常', () => {
    const wrapper = mountHeader({ props: { back: true, fullscreen: false } })
    expect(wrapper.find('[data-testid="app-fullscreen"]').exists()).toBe(false)
    expect(wrapper.find('.app-header__title').text()).toBe('历史')
    expect(wrapper.find('[data-testid="header-back"]').exists()).toBe(true)
  })

  // 票 72：页头标题单行省略，悬停 title 给完整文本。
  it('标题带 title 属性（完整文本，长标题悬停可见）', () => {
    const longTitle = `${'长'.repeat(120)}…`
    const wrapper = mountHeader({ props: { title: longTitle } })
    const title = wrapper.find('.app-header__title')
    expect(title.text()).toBe(longTitle)
    expect(title.attributes('title')).toBe(longTitle)
  })

  it('动作插槽内容排在全屏按钮之前（全屏钮始终最右）', () => {
    const wrapper = mountHeader({ slots: { actions: HeaderExtra } })
    const actions = wrapper.find('.app-header__actions')
    const children = Array.from(actions.element.children)
    const testIdOf = (el: Element): string => el.getAttribute('data-testid') ?? ''
    expect(testIdOf(children[0]!)).toBe('header-extra')
    expect(testIdOf(children[children.length - 1]!), '全屏钮在动作区最右').toBe('app-fullscreen')
  })

  it('back=true 点返回键：只发 back 事件（去向由页面决定）', async () => {
    const wrapper = mountHeader({ props: { back: true } })
    await wrapper.find('[data-testid="header-back"]').trigger('click')
    expect(wrapper.emitted('back')).toHaveLength(1)
  })
})
