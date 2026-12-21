// 插话输入框用例（票 67）：说明键按 prop 渲染并与输入框 aria 关联、禁用
// 态不发事件、点击发送发出修剪后的正文；票 68 去掉了“看进展”内联入口。
import { describe, expect, it } from 'vitest'
import ChatInterjectComposer from '@/components/ChatInterjectComposer.vue'
import { mountWithApp } from '@/test-utils/mount'

function mountComposer(props: Record<string, unknown> = {}): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatInterjectComposer, { props })
}

describe('ChatInterjectComposer（票 67）', () => {
  it('占位与按钮文案进白话命名空间；说明行按 noteKey 渲染并经 aria-describedby 关联', () => {
    const wrapper = mountComposer({ noteKey: 'chatInterject.noteRunning' })
    expect(wrapper.find('[data-testid="interject-input"] textarea').attributes('placeholder')).toBe('留一句话给电脑上的对话')
    const note = wrapper.find('[data-testid="interject-note"]')
    expect(note.exists()).toBe(true)
    // 票 69：说明改成对两条通道（立即送达 / 一轮结束）都成立的说法。
    expect(note.text()).toBe('电脑上这一轮正在跑：能立即送到的会在它下一步动作前收到，送不到的结束时带给它')
    expect(note.attributes('id')).toBe('interject-note')
    expect(wrapper.find('[data-testid="interject-input"]').attributes('aria-describedby')).toBe('interject-note')
  })

  // 票 69：次要说明行（留的话不能替你批准权限）按 hintKey 渲染，空串不渲染。
  it('hintKey 渲染次要说明行；为空串不渲染', () => {
    const wrapper = mountComposer({ noteKey: 'chatInterject.noteRunning', hintKey: 'chatInterject.noteNoApproval' })
    const hint = wrapper.find('[data-testid="interject-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toBe('留的话不能替你批准电脑上的权限确认；该弹的确认照常弹')

    const withoutHint = mountComposer({ noteKey: 'chatInterject.noteRunning' })
    expect(withoutHint.find('[data-testid="interject-hint"]').exists()).toBe(false)
  })

  it('noteKey 为空串不渲染说明行，也不关联 aria-describedby', () => {
    const wrapper = mountComposer({})
    expect(wrapper.find('[data-testid="interject-note"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="interject-input"]').attributes('aria-describedby')).toBeUndefined()
  })

  it('空正文时发送键禁用；输入后点击发出 send(text)（首尾空白已修剪）', async () => {
    const wrapper = mountComposer({ noteKey: 'chatInterject.noteIdle' })
    const send = wrapper.find('[data-testid="interject-send"]')
    expect(send.attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="interject-input"] textarea').setValue('  帮我把测试跑一遍  ')
    expect(send.attributes('disabled')).toBeUndefined()
    await send.trigger('click')
    expect(wrapper.emitted('send')).toEqual([['帮我把测试跑一遍']])
  })

  it('禁用/在途：输入框与发送键禁用，点击不发事件', async () => {
    const disabled = mountComposer({ disabled: true })
    expect(disabled.find('[data-testid="interject-input"] textarea').attributes('disabled')).toBeDefined()
    expect(disabled.find('[data-testid="interject-send"]').attributes('disabled')).toBeDefined()

    const sending = mountComposer({ sending: true })
    await sending.find('[data-testid="interject-input"] textarea').setValue('一句话')
    expect(sending.find('[data-testid="interject-send"]').attributes('disabled')).toBeDefined()
    await sending.find('[data-testid="interject-send"]').trigger('click')
    expect(sending.emitted('send')).toBeUndefined()
  })

  it('不再渲染“看进展”内联入口与说明（票 68 去掉）', () => {
    const wrapper = mountComposer({})
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('看进展')
  })

  // 票 67 审查修复 1：留话成功后由父层通知清空输入框；失败（信号不动）保留草稿。
  it('clearSignal 变化时清空草稿；信号未变（失败/在途）时保留草稿可重试', async () => {
    const wrapper = mountComposer({ clearSignal: 0 })
    const textarea = wrapper.find('[data-testid="interject-input"] textarea')
    const value = (): string => (textarea.element as HTMLTextAreaElement).value
    await textarea.setValue('记得跑一遍测试')
    await wrapper.find('[data-testid="interject-send"]').trigger('click')
    expect(wrapper.emitted('send')).toEqual([['记得跑一遍测试']])
    // 父层还没报成功：草稿保留。
    expect(value()).toBe('记得跑一遍测试')

    await wrapper.setProps({ clearSignal: 1 })
    expect(value()).toBe('')

    // 清空后再留一句：只有下一次成功信号才再清空。
    await textarea.setValue('第二句')
    await wrapper.setProps({ clearSignal: 1 })
    expect(value()).toBe('第二句')
    await wrapper.setProps({ clearSignal: 2 })
    expect(value()).toBe('')
  })

  it('超长正文截到 9000 字符（与服务器校验同界；Vant 的 maxlength 在 JS 侧截断）', async () => {
    const wrapper = mountComposer({})
    await wrapper.find('[data-testid="interject-input"] textarea').setValue('长'.repeat(9001))
    await wrapper.find('[data-testid="interject-send"]').trigger('click')
    const sent = wrapper.emitted('send')
    expect(sent).toHaveLength(1)
    expect((sent![0]![0] as string).length).toBe(9000)
  })
})
