// 过程组分组（票 55 相邻步骤 → 票 62 过程组，spec 决策 69）：一轮之内的
// 过程叙述与工具步骤收成一条默认收起的紧凑条（带叙述时“过程 · 执行了
// 3 步 · Glob、Bash”，只有步骤时保持“已执行 3 步 · Glob、Bash”），点开
// 按原顺序看每句叙述与每一步（逐条仍走既有的结果折叠/展开逻辑与消毒渲
// 染）。识别沿用 chatToolSteps 的前缀契约（agent/upload.go，只增不改）；
// “本轮结束”行按 chatTimeline 的既有契约收敛（turnEndOf），系统行不是
// 叙述也不是步骤，天然是一轮的终点。
//
// 成员与隔断（票 62）：
// - 成员：工具步骤消息 + 过程叙述（assistant 的普通正文）。回答与过程
//   不分内容只分位置——段内最后一个工具步骤之后的叙述是回答，留在组外。
// - 审批卡与决策痕迹不进组、也不打断组：它们必须立即单独可见（等待审批
//   是必须行动的状态），决策之后的过程与之前的解释句仍合成同一条组；两
//   者按原位出现在输出里，组条锚在段内第一条成员（过程起点）的位置。
// - 用户消息、发送回显、轮次结束行、图片占位等非文本消息、其余系统行：
//   到它们过程就结束，之后另起新组。
//
// 纯函数：输入数组与对象全程不被改动（不可变约定）。
import type { TimelineItem } from '@/components/chatTimeline'
import { toolStepOfMessage } from '@/components/chatToolSteps'

// ToolGroupItem 是合成出的一条过程组：items 是组内的原时间线消息项（都是
// 成员——工具步骤或过程叙述），count 是步数——只数“调用”（审查⑤：一次
// 调用 + 它的结果读作一步，不是两步），tools 是去重保序的工具名；
// narrations 是组内过程叙述的条数（票 62 新增）——0 表示只有步骤的旧
// 形态，摘要条据此换文案。
export interface ToolGroupItem {
  kind: 'group'
  key: string
  items: TimelineItem[]
  count: number
  tools: string[]
  narrations: number
}

export type GroupedTimelineItem = TimelineItem | ToolGroupItem

// isToolStepItem 一条时间线项是不是工具步骤消息（调用行 assistant、结果行
// user 的前缀契约在 chatToolSteps）。
export function isToolStepItem(item: TimelineItem): boolean {
  return item.kind === 'message' && toolStepOfMessage(item.msg) !== null
}

// isNarrationItem 一条时间线项是不是过程叙述（票 62，GLOSSARY 的过程叙
// 述）：assistant 的普通正文消息——不是步骤行、不是系统行、不是用户行、
// 也不是图片占位等非文本内容。叙述与回答不分内容，位置由 groupToolSteps
// 判定。
export function isNarrationItem(item: TimelineItem): boolean {
  return (
    item.kind === 'message' &&
    item.msg.role === 'assistant' &&
    item.msg.content_type === 'text' &&
    toolStepOfMessage(item.msg) === null
  )
}

// isProcessMember 一条时间线项要不要收进过程组：工具步骤与过程叙述是
// 成员；其余项隔断（见文件头注的两类隔断）。
function isProcessMember(item: TimelineItem): boolean {
  return isToolStepItem(item) || isNarrationItem(item)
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

// isCallItem 一条组内项是不是工具调用行（结果行跟随它的调用，不计步数）。
function isCallItem(item: TimelineItem): boolean {
  if (item.kind !== 'message') return false
  const step = toolStepOfMessage(item.msg)
  return step !== null && step.kind === 'call'
}

// makeGroup 把一段过程成员合成组：key 取首条消息的 seq（时间线内唯一），
// count 只数调用（审查⑤），narrations 数叙述条数。
function makeGroup(run: readonly TimelineItem[]): ToolGroupItem {
  const first = run[0]
  const seq = first !== undefined && first.kind === 'message' ? first.msg.seq : 0
  const calls = run.filter(isCallItem).length
  const narrations = run.filter(isNarrationItem).length
  return {
    kind: 'group',
    key: `steps-${seq}`,
    items: [...run],
    count: calls,
    tools: toolToolsOf(run),
    narrations,
  }
}

// StretchEntry 是过程段里的一条目：member 是过程成员（带它在成员序列里
// 的序号），interlude 是审批卡/决策痕迹（不进组，按原位出现）。
type StretchEntry = { readonly member: TimelineItem; readonly at: number } | { readonly interlude: TimelineItem }

// groupToolSteps 把时间线里的过程叙述与工具步骤收进过程组，其余项原样
// 通过；输出全部新结构，输入数组与项不被改动。成员连续积累成段；段收束
// 时（遇到隔断项或时间线结束）从后往前找最后一个工具步骤——它之前的
// 成员（含叙述）收进组条（组条落在段内第一条成员的位置），它之后的叙述
// 是回答，留在组外；没有工具步骤的段不成组，全部按原顺序通过。
export function groupToolSteps(items: readonly TimelineItem[]): GroupedTimelineItem[] {
  const out: GroupedTimelineItem[] = []
  let entries: StretchEntry[] = []
  const flush = (): void => {
    const members = entries.flatMap((entry) => ('member' in entry ? [entry.member] : []))
    // 段内最后一个工具步骤（成员序）：它之后的叙述是回答。
    let lastStep = -1
    for (let i = members.length - 1; i >= 0; i -= 1) {
      const item = members[i]
      if (item !== undefined && isToolStepItem(item)) {
        lastStep = i
        break
      }
    }
    let groupEmitted = false
    for (const entry of entries) {
      if ('interlude' in entry) {
        out.push(entry.interlude)
        continue
      }
      // 走到第一条成员时把组条放出来（组条锚在段的过程起点上）；段里
      // 没有工具步骤（lastStep=-1）时不成组，成员全部原样通过。
      if (!groupEmitted && entry.at === 0 && lastStep >= 0) {
        out.push(makeGroup(members.slice(0, lastStep + 1)))
        groupEmitted = true
      }
      // 已收进组的成员跳过；组后的成员是回答，原样通过。
      if (groupEmitted && entry.at <= lastStep) continue
      out.push(entry.member)
    }
    entries = []
  }
  let at = 0
  for (const item of items) {
    if (isProcessMember(item)) {
      entries.push({ member: item, at })
      at += 1
      continue
    }
    // 审批卡与决策痕迹：不进组、也不收束段——按原位单独出现（等待审批
    // 时必须立刻可见），组跨它们延续。
    if (item.kind === 'card' || item.kind === 'trace') {
      entries.push({ interlude: item })
      continue
    }
    flush()
    at = 0
    out.push(item)
  }
  flush()
  return out
}
