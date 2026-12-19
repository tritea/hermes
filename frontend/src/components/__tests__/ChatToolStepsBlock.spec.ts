// 过程组展示组件的用例（票 62）：带过程叙述的组摘要条写“过程 · 执行了
// N 步 · 工具名”，展开后按原顺序显示每句叙述（经 MarkdownBody 消毒渲染）
// 与每一步，顶部给一句提示；只有步骤的组保持票 55 的旧形态。分组与摘要
// 口径在 chatToolGroups 纯函数（用例直接拿真实分组结果挂载，组件只读组
// 的字段），这里钉住渲染契约（testid、文案、顺序）。
import { describe, expect, it } from 'vitest'
import { mountWithApp } from '@/test-utils/mount'
import type { TimelineItem } from '@/components/chatTimeline'
import { groupToolSteps } from '@/components/chatToolGroups'
import type { ToolGroupItem } from '@/components/chatToolGroups'
import ChatToolStepsBlock from '@/components/ChatToolStepsBlock.vue'

// textItem 一条消息时间线项（叙述/步骤共用同一形状，识别在纯函数层）。
function textItem(seq: number, text: string, role: 'assistant' | 'user' = 'assistant'): TimelineItem {
  return { kind: 'message', key: `msg-${seq}`, msg: { seq, role, content_type: 'text', text, created_at: '2026-01-02T00:00:00Z' } }
}

// groupOf 把成员交给真实分组函数，取出唯一的过程组（口径单一来源）。
function groupOf(items: TimelineItem[]): ToolGroupItem {
  const grouped = groupToolSteps(items)
  const group = grouped.find((item): item is ToolGroupItem => item.kind === 'group')
  expect(group, '成员应能分出一条过程组').toBeDefined()
  return group!
}

function mountBlock(group: ToolGroupItem, expanded: boolean, expandedResults: ReadonlySet<number> = new Set()) {
  return mountWithApp(ChatToolStepsBlock, {
    props: { group, expanded, expandedResults },
  })
}

// 一轮“叙述 → 调用 → 结果 → 叙述（回答之外的过程）”的组内成员。
function mixedItems(): TimelineItem[] {
  return [
    textItem(1, '先看看目录里有什么'),
    textItem(2, '调用工具 Glob：*.ts'),
    textItem(3, '工具结果：3 个文件', 'user'),
    textItem(4, '找到了，再跑一下测试'),
    textItem(5, '调用工具 Bash：npm test'),
    textItem(6, '工具结果：2 个通过', 'user'),
  ]
}

describe('ChatToolStepsBlock（票 62 过程组）', () => {
  it('带叙述的组：摘要条写“过程 · 执行了 N 步 · 工具名”，默认收起、无叙述与提示', () => {
    const wrapper = mountBlock(groupOf(mixedItems()), false)
    const bar = wrapper.find('[data-testid="chat-tool-group"]')
    expect(bar.exists()).toBe(true)
    expect(bar.text()).toContain('过程 · 执行了 2 步')
    expect(bar.text()).toContain('Glob、Bash')
    expect(bar.attributes('aria-expanded')).toBe('false')
    // 折叠态：叙述、步骤与提示都不渲染（不进消毒通道）。
    expect(wrapper.findAll('[data-testid="chat-process-narration"]')).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="chat-tool-step"]')).toHaveLength(0)
    expect(wrapper.find('[data-testid="chat-process-hint"]').exists()).toBe(false)
  })

  it('展开：提示行出现，叙述与步骤按原顺序渲染，叙述走 MarkdownBody 消毒通道', async () => {
    const wrapper = mountBlock(groupOf(mixedItems()), true)
    expect(wrapper.find('[data-testid="chat-process-hint"]').exists()).toBe(true)
    // 原顺序：叙述、调用、结果、叙述、调用、结果。
    const rows = wrapper.findAll('[data-testid="chat-process-narration"], [data-testid="chat-tool-step"]')
    expect(rows.map((row) => row.attributes('data-testid'))).toEqual([
      'chat-process-narration',
      'chat-tool-step',
      'chat-tool-step',
      'chat-process-narration',
      'chat-tool-step',
      'chat-tool-step',
    ])
    // 叙述行：整句经 MarkdownBody 渲染（与结果原文同一消毒通道）。
    const narrations = wrapper.findAll('[data-testid="chat-process-narration"]')
    expect(narrations[0]!.find('.markdown-body').exists()).toBe(true)
    expect(narrations[0]!.text()).toContain('先看看目录里有什么')
    expect(narrations[1]!.text()).toContain('找到了，再跑一下测试')
    // 步骤行照旧：调用行 / 结果行的解剖不变。
    const steps = wrapper.findAll('[data-testid="chat-tool-step"]')
    expect(steps[0]!.attributes('data-step-kind')).toBe('call')
    expect(steps[0]!.text()).toContain('Glob')
    expect(steps[1]!.attributes('data-step-kind')).toBe('result')
  })

  it('只有步骤的组保持旧形态：“已执行 N 步”，展开后没有提示行', () => {
    const items = [textItem(1, '调用工具 Bash：ls'), textItem(2, '工具结果：a b c', 'user')]
    const wrapper = mountBlock(groupOf(items), false)
    expect(wrapper.find('[data-testid="chat-tool-group"]').text()).toContain('已执行 1 步')
    const expanded = mountBlock(groupOf(items), true)
    expect(expanded.find('[data-testid="chat-process-hint"]').exists()).toBe(false)
    expect(expanded.findAll('[data-testid="chat-process-narration"]')).toHaveLength(0)
    expect(expanded.findAll('[data-testid="chat-tool-step"]')).toHaveLength(2)
  })

  it('叙述组里的结果行照旧二级折叠：点击向外发 toggleResult（面板按 seq 记忆）', async () => {
    const wrapper = mountBlock(groupOf(mixedItems()), true)
    const toggles = wrapper.findAll('[data-testid="chat-tool-result-toggle"]')
    expect(toggles).toHaveLength(2)
    await toggles[0]!.trigger('click')
    expect(wrapper.emitted('toggleResult')?.[0]).toEqual([3])
  })
})
