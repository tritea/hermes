// ChatComposer 与视口滚动复位的接线（移动端软键盘收起后输入区/列表页下留
// 白缺口的兜底之一）：组件挂载即给内部 textarea 装 blur 复位；卸载移除。
// 全局的 visualViewport“键盘收起”监听在应用级（main.ts → viewport 模块），
// 不由每个输入组件各自注册。jsdom 没有 visualViewport：挂载前注入替身以
// 贴近真机形态。
import type { VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatComposer from '@/components/ChatComposer.vue'
import { mountWithApp } from '@/test-utils/mount'

const scrollToMock = vi.fn()
let wrapper: VueWrapper | null = null

beforeEach(() => {
  scrollToMock.mockReset()
  vi.spyOn(window, 'scrollTo').mockImplementation(scrollToMock)
  document.documentElement.scrollTop = 400
  document.body.scrollTop = 400
  Object.defineProperty(window, 'visualViewport', {
    configurable: true,
    value: { height: 400, addEventListener: () => {}, removeEventListener: () => {} },
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  delete (window as { visualViewport?: unknown }).visualViewport
  vi.restoreAllMocks()
})

describe('ChatComposer 视口滚动复位接线', () => {
  it('内部 textarea blur 复位窗口滚动（键盘收起残留偏移的对症兜底）', async () => {
    wrapper = mountWithApp(ChatComposer)
    // 等一拍：组合式的 watch 在 ref 填上后（下一微任务）才装 blur 监听。
    await wrapper.vm.$nextTick()

    const textarea = wrapper.find('textarea')
    expect(textarea.exists()).toBe(true)
    textarea.trigger('blur')
    await wrapper.vm.$nextTick()

    expect(scrollToMock).toHaveBeenCalledTimes(1)
    expect(scrollToMock).toHaveBeenCalledWith(0, 0)
    expect(document.documentElement.scrollTop).toBe(0)
    expect(document.body.scrollTop).toBe(0)
  })

  it('卸载后 blur 不再复位（监听随组件移除）', async () => {
    wrapper = mountWithApp(ChatComposer)
    const textarea = wrapper.find('textarea')

    wrapper.unmount()
    wrapper = null

    textarea.trigger('blur')
    expect(scrollToMock).not.toHaveBeenCalled()
  })
})

describe('ChatComposer 统一外观（票 73）', () => {
  it('占位与发送键文案统一为 sessions.chatPlaceholder/chatSend，不随形态变化', async () => {
    wrapper = mountWithApp(ChatComposer, { props: { running: true } })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
    const send = wrapper.find('[data-testid="chat-send"]')
    expect(send.attributes('aria-label')).toBe('发送')
    expect(send.attributes('title')).toBe('发送')
    expect(wrapper.find('[data-testid="chat-stop"]').exists(), '运行中出现停止钮').toBe(true)
  })

  it('禁用：输入框与发送键禁用；ended 时运行中也不出现停止钮', async () => {
    wrapper = mountWithApp(ChatComposer, { props: { disabled: true } })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()

    wrapper.unmount()
    wrapper = mountWithApp(ChatComposer, { props: { running: true, ended: true } })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
  })
})
