// 工具步骤分组（票 55，spec 决策 65）：相邻的工具步骤消息收成一条默认收起
// 的紧凑条（“已执行 3 步 · Glob、Bash”），点开看每一步（逐条仍走既有的
// 结果折叠/展开逻辑与消毒渲染）。识别沿用 chatToolSteps 的前缀契约
// （agent/upload.go，只增不改）；分组只认相邻——中间隔了正文/回显/审批卡
// 就另起一条。纯函数：输入数组与对象全程不被改动（不可变约定）。
import type { TimelineItem } from '@/components/chatTimeline'
import { toolStepOfMessage } from '@/components/chatToolSteps'

// ToolGroupItem 是合成出的一条工具步骤组：items 是组内的原时间线消息项
// （都是识别为步骤的 message 项），count 是步数——只数“调用”（审查⑤：
// 一次调用 + 它的结果读作一步，不是两步），tools 是去重保序的工具名。
export interface ToolGroupItem {
  kind: 'group'
  key: string
  items: TimelineItem[]
  count: number
  tools: string[]
}

export type GroupedTimelineItem = TimelineItem | ToolGroupItem

// isToolStepItem 一条时间线项是不是工具步骤消息（调用行 assistant、结果行
// user 的前缀契约在 chatToolSteps）。
export function isToolStepItem(item: TimelineItem): boolean {
  return item.kind === 'message' && toolStepOfMessage(item.msg) !== null
}

// toolToolsOf 收一组时间线项里的工具名片段（去重、按出现顺序）：结果行没
// 有自己的名字，不算新工具。
export function toolToolsOf(items: readonly TimelineItem[]): string[] {
  const tools: string[] = []
  for (const item of items) {
    if (item.kind !== 'message') continue
    const step = toolStepOfMessage(item.msg)
    if (step === null || step.kind !== 'call') continue
    if (!tools.includes(step.toolName)) tools.push(step.toolName)
  }
  return tools
}

// makeGroup 把一段相邻步骤合成组：key 取首条消息的 seq（时间线内唯一），
// count 只数调用（审查⑤）。
function makeGroup(run: readonly TimelineItem[]): ToolGroupItem {
  const first = run[0]
  const seq = first !== undefined && first.kind === 'message' ? first.msg.seq : 0
  const calls = run.filter(isCallItem).length
  return { kind: 'group', key: `steps-${seq}`, items: [...run], count: calls, tools: toolToolsOf(run) }
}

// isCallItem 一条组内项是不是工具调用行（结果行跟随它的调用，不计步数）。
function isCallItem(item: TimelineItem): boolean {
  if (item.kind !== 'message') return false
  const step = toolStepOfMessage(item.msg)
  return step !== null && step.kind === 'call'
}

// groupToolSteps 把时间线里的相邻工具步骤合成组，其余项原样通过；输出全部
// 新结构，输入数组与项不被改动。
export function groupToolSteps(items: readonly TimelineItem[]): GroupedTimelineItem[] {
  const out: GroupedTimelineItem[] = []
  let run: TimelineItem[] = []
  const flush = (): void => {
    if (run.length === 0) return
    out.push(makeGroup(run))
    run = []
  }
  for (const item of items) {
    if (isToolStepItem(item)) {
      run.push(item)
      continue
    }
    flush()
    out.push(item)
  }
  flush()
  return out
}
