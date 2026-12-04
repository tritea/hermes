// 提问表单用例：单选/多选按 multiSelect 渲染、全部题目已答才能提交、
// answers 键为问题原文、值为标签（多选逗号连接）——口径与 api.md §7 /
// 服务端 ValidateDecisionForKind 一致。
import { describe, expect, it } from 'vitest'
import QuestionForm from '@/components/QuestionForm.vue'
import { mountWithApp } from '@/test-utils/mount'

const questions = [
  {
    question: '部署到哪个环境？',
    options: [{ label: '测试环境' }, { label: '生产环境', description: '谨慎操作' }],
    multiSelect: false,
  },
  {
    question: '附带哪些清理步骤？',
    options: [{ label: '清理缓存' }, { label: '清理日志' }, { label: '都不用' }],
    multiSelect: true,
  },
]

describe('QuestionForm', () => {
  it('按题渲染：单选题与多选题的选项行各自出现', () => {
    const wrapper = mountWithApp(QuestionForm, { props: { questions } })

    expect(wrapper.find('[data-testid="question-0"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="question-1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="option-0-测试环境"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="option-1-清理日志"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('单选')
    expect(wrapper.text()).toContain('可多选')
  })

  it('未答完时显示校验提示且提交按钮禁用', () => {
    const wrapper = mountWithApp(QuestionForm, { props: { questions } })

    expect(wrapper.find('[data-testid="question-validation"]').exists()).toBe(true)
    const submit = wrapper.find('[data-testid="answers-submit"]')
    expect(submit.attributes('disabled')).toBeDefined()
  })

  it('单选点选后本题已答；多选点选一项即可提交', async () => {
    const wrapper = mountWithApp(QuestionForm, { props: { questions } })

    await wrapper.find('[data-testid="option-0-测试环境"]').trigger('click')
    await wrapper.find('[data-testid="option-1-清理缓存"]').trigger('click')

    expect(wrapper.find('[data-testid="question-validation"]').exists()).toBe(false)
    const submit = wrapper.find('[data-testid="answers-submit"]')
    expect(submit.attributes('disabled')).toBeUndefined()

    await submit.trigger('click')
    const emitted = wrapper.emitted('submit')?.[0]?.[0] as Record<string, string>
    expect(emitted).toEqual({ '部署到哪个环境？': '测试环境', '附带哪些清理步骤？': '清理缓存' })
  })

  it('多选多个标签用逗号连接', async () => {
    const wrapper = mountWithApp(QuestionForm, { props: { questions } })

    await wrapper.find('[data-testid="option-0-测试环境"]').trigger('click')
    await wrapper.find('[data-testid="option-1-清理缓存"]').trigger('click')
    await wrapper.find('[data-testid="option-1-清理日志"]').trigger('click')
    await wrapper.find('[data-testid="answers-submit"]').trigger('click')

    const emitted = wrapper.emitted('submit')?.[0]?.[0] as Record<string, string>
    expect(emitted['附带哪些清理步骤？']).toBe('清理缓存,清理日志')
  })

  it('disabled 时点选无效且不能提交', async () => {
    const wrapper = mountWithApp(QuestionForm, { props: { questions, disabled: true } })

    await wrapper.find('[data-testid="option-0-测试环境"]').trigger('click')
    await wrapper.find('[data-testid="answers-submit"]').trigger('click')

    expect(wrapper.emitted('submit')).toBeUndefined()
    expect(wrapper.find('[data-testid="question-validation"]').exists()).toBe(true)
  })
})
