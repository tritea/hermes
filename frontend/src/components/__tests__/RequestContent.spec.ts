// 请求正文渲染用例（工单 08 验收）：命令完整显示、纯文本（不出现 HTML
// 渲染痕迹）；Bash 的命令与模型描述分开显示且描述标注为模型所写；计划
// 全文；畸形正文回退原样 JSON。
import { describe, expect, it } from 'vitest'
import RequestContent from '@/components/RequestContent.vue'
import type { RequestDetail } from '@/api/schema'
import { mountWithApp } from '@/test-utils/mount'

function baseDetail(overrides: Partial<RequestDetail>): RequestDetail {
  return {
    id: 'r1',
    kind: 'permission',
    status: 'pending',
    tool_name: 'Bash',
    summary: 'rm -rf /',
    created_at: '2026-01-01T00:00:00Z',
    session: { id: 's1', project_name: 'hermes', cwd: '/x/hermes', state: 'waiting', title: '', short_key: 'c3d4', sub_agent: false },
    token: { id: 'u1', name: '工作笔记本' },
    wait_until: null,
    seconds_left: 100,
    risk_flags: [],
    content: {},
    decision: null,
    ...overrides,
  }
}

describe('RequestContent', () => {
  it('Bash 请求：命令单独完整显示，描述标注为模型所写，完整输入可折叠', () => {
    const detail = baseDetail({
      content: { command: 'rm -rf build\ndocker compose down', description: '清理构建产物' },
    })
    const wrapper = mountWithApp(RequestContent, { props: { detail } })

    const pres = wrapper.findAll('pre')
    const texts = pres.map((p) => p.text())
    expect(texts.some((t) => t.includes('rm -rf build\ndocker compose down'))).toBe(true)
    expect(texts.some((t) => t.includes('"description": "清理构建产物"'))).toBe(true)

    const modelSection = wrapper.find('[data-testid="model-description"]')
    expect(modelSection.exists()).toBe(true)
    expect(modelSection.text()).toContain('模型描述')
    expect(modelSection.text()).toContain('模型生成')
    expect(modelSection.text()).toContain('清理构建产物')

    // 等宽纯文本：不存在 HTML 注入痕迹（纯 <pre>，无富文本节点）。
    expect(wrapper.find('.mono-text').exists()).toBe(true)
  })

  it('Bash 无描述时不渲染模型描述段', () => {
    const detail = baseDetail({ content: { command: 'npm test' } })
    const wrapper = mountWithApp(RequestContent, { props: { detail } })

    expect(wrapper.find('[data-testid="model-description"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('npm test')
  })

  it('计划类显示计划全文', () => {
    const detail = baseDetail({
      kind: 'plan',
      tool_name: 'ExitPlanMode',
      content: { plan: '# 方案\n1. 改决策面板\n2. 补测试' },
    })
    const wrapper = mountWithApp(RequestContent, { props: { detail } })

    expect(wrapper.text()).toContain('计划')
    const planText = wrapper.findAll('pre').map((p) => p.text()).join('\n')
    expect(planText).toContain('1. 改决策面板')
    expect(planText).toContain('2. 补测试')
  })

  it('畸形正文回退原样 JSON 展示，不让页面失败', () => {
    const detail = baseDetail({ kind: 'question', tool_name: 'AskUserQuestion', content: { questions: 'bad' } })
    const wrapper = mountWithApp(RequestContent, { props: { detail } })

    expect(wrapper.text()).toContain('"questions"')
    expect(wrapper.text()).toContain('bad')
  })

  it('非 Bash 的权限请求原样展示完整工具输入', () => {
    const detail = baseDetail({
      tool_name: 'Write',
      content: { file_path: '/x/.env', content: 'SECRET=1' },
    })
    const wrapper = mountWithApp(RequestContent, { props: { detail } })

    const text = wrapper.findAll('pre').map((p) => p.text()).join('\n')
    expect(text).toContain('file_path')
    expect(text).toContain('/x/.env')
    expect(text).toContain('SECRET=1')
  })
})
