// 决策面板用例（工单 08 核心）：同意两步布防/复位、一键拒绝、附言拒绝、
// 拒绝并停止与交给本机处理、按请求类型裁剪按钮、同意不与拒绝相邻且非
// 默认焦点。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import DecisionPanel from '@/components/DecisionPanel.vue'
import type { DecisionBody } from '@/api/endpoints'
import { mountWithApp } from '@/test-utils/mount'

function button(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

function emittedBodies(wrapper: VueWrapper): DecisionBody[] {
  return wrapper.emitted('decide')?.map((args) => args[0] as DecisionBody) ?? []
}

describe('DecisionPanel', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('权限类渲染五个操作，同意在最末且与拒绝不相邻', () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })

    expect(button(wrapper, 'deny').exists()).toBe(true)
    expect(button(wrapper, 'deny-with-message').exists()).toBe(true)
    expect(button(wrapper, 'deny-interrupt').exists()).toBe(true)
    expect(button(wrapper, 'handback').exists()).toBe(true)
    expect(button(wrapper, 'allow').exists()).toBe(true)

    // 同意包在独立分区里，紧邻它的前一个元素是交给本机处理的说明，不是拒绝按钮。
    const allowZone = wrapper.find('.decision-panel__allow-zone')
    const prev = allowZone.element.previousElementSibling
    expect(prev?.classList.contains('decision-panel__handback-hint')).toBe(true)

    // 不是默认焦点。
    expect(document.activeElement?.tagName).not.toBe('BUTTON')
  })

  it('同意两步：首次点击布防不改文案之外的行为，再点才提交', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })

    await button(wrapper, 'allow').trigger('click')
    expect(wrapper.find('[data-testid="allow-confirm"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="allow-armed-hint"]').text()).toBe('再点一次确认同意')
    expect(emittedBodies(wrapper)).toEqual([])

    await button(wrapper, 'allow-confirm').trigger('click')
    expect(emittedBodies(wrapper)).toEqual([{ type: 'allow' }])
    // 提交后复位回“同意”。
    expect(wrapper.find('[data-testid="allow"]').exists()).toBe(true)
  })

  it('票 28：remote 权限请求显示“本对话内不再询问”，点击提交 allow + remember_tool', async () => {
    const hidden = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })
    expect(button(hidden, 'remember-this-conversation').exists()).toBe(false)

    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission', rememberVisible: true } })
    const remember = button(wrapper, 'remember-this-conversation')
    expect(remember.exists()).toBe(true)
    expect(remember.text()).toBe('本对话内不再询问')
    await remember.trigger('click')
    expect(emittedBodies(wrapper)).toEqual([{ type: 'allow', remember_tool: true }])
  })

  it('同意布防后约 3 秒不操作自动复位', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })

    await button(wrapper, 'allow').trigger('click')
    expect(wrapper.find('[data-testid="allow-confirm"]').exists()).toBe(true)

    await vi.advanceTimersByTimeAsync(3000)
    expect(wrapper.find('[data-testid="allow"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="allow-armed-hint"]').exists()).toBe(false)

    // 复位后再点一次是布防而不是提交。
    await button(wrapper, 'allow').trigger('click')
    expect(emittedBodies(wrapper)).toEqual([])
  })

  it('拒绝一键提交；拒绝并附言展开文本框后带附言提交（≤2000 字）', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })

    await button(wrapper, 'deny').trigger('click')
    expect(emittedBodies(wrapper)).toEqual([{ type: 'deny' }])

    await button(wrapper, 'deny-with-message').trigger('click')
    expect(wrapper.find('[data-testid="deny-message-form"]').exists()).toBe(true)

    const textarea = wrapper.find('textarea')
    await textarea.setValue('先不要，改完样式再跑')
    await button(wrapper, 'deny-send-message').trigger('click')
    expect(emittedBodies(wrapper)).toEqual([{ type: 'deny' }, { type: 'deny', message: '先不要，改完样式再跑' }])
    expect(wrapper.find('[data-testid="deny-message-form"]').exists()).toBe(false)
  })

  it('拒绝附言上方显示模板标签，点中填入且仍可编辑（票 P2-04）', async () => {
    const wrapper = mountWithApp(DecisionPanel, {
      props: { kind: 'permission', rejectTemplates: ['先不要，改完样式再跑'] },
    })

    await button(wrapper, 'deny-with-message').trigger('click')
    const chip = wrapper.find('[data-testid="reject-template"]')
    expect(chip.text()).toBe('先不要，改完样式再跑')
    await chip.trigger('click')

    const textarea = wrapper.find('textarea')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('先不要，改完样式再跑')
    await textarea.setValue('先不要，改完样式再跑（补充）')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('先不要，改完样式再跑（补充）')
  })

  it('暴露 focusDenyMessage：展开并聚焦附言框（快捷键 E）', async () => {
    // 需要挂到 document 上，jsdom 才会更新 activeElement。
    const wrapper = mountWithApp(DecisionPanel, {
      props: { kind: 'permission' },
      attachTo: document.body,
    })
    const panel = wrapper.vm as unknown as { focusDenyMessage: () => Promise<void> }

    await panel.focusDenyMessage()
    expect(wrapper.find('[data-testid="deny-message-form"]').exists()).toBe(true)
    expect(document.activeElement?.tagName).toBe('TEXTAREA')
    wrapper.unmount()
  })

  it('拒绝并停止与交给本机处理各自独立可用', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })

    await button(wrapper, 'deny-interrupt').trigger('click')
    await button(wrapper, 'handback').trigger('click')

    expect(emittedBodies(wrapper)).toEqual([{ type: 'deny', interrupt: true }, { type: 'handback' }])
  })

  it('提问类不渲染同意与拒绝并停止；计划类渲染同意但不渲染拒绝并停止', async () => {
    const question = mountWithApp(DecisionPanel, { props: { kind: 'question' } })
    expect(button(question, 'allow').exists()).toBe(false)
    expect(button(question, 'deny-interrupt').exists()).toBe(false)
    expect(button(question, 'deny').exists()).toBe(true)

    const plan = mountWithApp(DecisionPanel, { props: { kind: 'plan' } })
    expect(button(plan, 'allow').exists()).toBe(true)
    expect(button(plan, 'deny-interrupt').exists()).toBe(false)

    await button(plan, 'allow').trigger('click')
    await button(plan, 'allow-confirm').trigger('click')
    expect(emittedBodies(plan)).toEqual([{ type: 'allow' }])
  })

  it('提交中禁用全部按钮且不布防', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission', submitting: true } })

    const allow = button(wrapper, 'allow')
    expect(allow.attributes('disabled')).toBeDefined()

    await allow.trigger('click')
    expect(wrapper.find('[data-testid="allow-confirm"]').exists()).toBe(false)
    expect(emittedBodies(wrapper)).toEqual([])
  })

  it('组件卸载时清掉布防定时器（不触发悬空回调）', async () => {
    const wrapper = mountWithApp(DecisionPanel, { props: { kind: 'permission' } })
    await button(wrapper, 'allow').trigger('click')
    expect(wrapper.find('[data-testid="allow-confirm"]').exists()).toBe(true)

    wrapper.unmount()
    expect(() => vi.advanceTimersByTime(10_000)).not.toThrow()
  })
})
