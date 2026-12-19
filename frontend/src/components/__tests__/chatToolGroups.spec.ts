// 过程组分组纯逻辑（票 55 相邻步骤 → 票 62 过程组，spec 决策 69）：一轮
// 之内的过程叙述与工具步骤收进同一条默认收起的紧凑条（“过程 · 执行了
// 3 步 · Glob、Bash”），最后的回答留在组外。识别仍走 chatToolSteps 的
// 前缀契约（只增不改）；审批卡与决策痕迹不进组但组跨它们延续，用户消息/
// 回显/轮次结束行另起新组。纯函数：输入数组与对象不被改动（不可变约定）。
import { describe, expect, it } from 'vitest'
import type { AgentMessage } from '@/api/schema'
import { buildTimelineItems, type TimelineItem } from '@/components/chatTimeline'
import type { ChatEcho } from '@/components/chatEchoModel'
import type { ChatPermCard, ChatPermTrace } from '@/components/chatPermissions'
import { groupToolSteps, isNarrationItem, toolToolsOf } from '@/components/chatToolGroups'
import type { GroupedTimelineItem, ToolGroupItem } from '@/components/chatToolGroups'

// created_at 按 seq 递增（buildTimelineItems 用 RFC3339 文本比较排审批项）。
function msg(
  seq: number,
  text: string,
  role: 'user' | 'assistant' | 'system' = 'assistant',
  contentType: 'text' | 'image' = 'text',
): AgentMessage {
  return { seq, role, content_type: contentType, text, created_at: `2026-01-02T00:00:0${seq}Z` }
}

function timelineOf(messages: AgentMessage[]): TimelineItem[] {
  return buildTimelineItems(messages, [], [], [])
}

// groupsOf 取结果里的组项（断言用，收窄类型）。
function groupsOf(grouped: GroupedTimelineItem[]): ToolGroupItem[] {
  return grouped.filter((item): item is ToolGroupItem => item.kind === 'group')
}

// seqOf 取一条结果项的消息 seq（断言用；非消息项返回 null）。
function seqOf(item: GroupedTimelineItem): number | null {
  return item.kind === 'message' ? item.msg.seq : null
}

// cardOf 一张已决策卡（非 pending 才进时间线），createdAt 落在消息之间。
function cardOf(id: string, createdAt: string): ChatPermCard {
  return {
    id,
    toolName: 'Bash',
    summary: 'rm -rf tmp',
    createdAt,
    waitUntil: null,
    secondsLeft: 0,
    status: 'approved',
    deciding: false,
    contentText: '',
  }
}

function traceOf(id: string, createdAt: string): ChatPermTrace {
  return { id, toolName: 'Bash', status: 'approved', createdAt }
}

// echoOf 一条已对账的回显副本：matchedSeq 命中时顶替同 seq 的持久化行。
function echoOf(id: string, matchedSeq: number): ChatEcho {
  return { id, text: '插一句话', status: 'sent', sentAfterSeq: 0, matchedSeq, wasEnded: false, wasRunning: true }
}

describe('groupToolSteps（票 62 过程组）', () => {
  it('一轮里“叙述→工具→叙述→工具→最终回答”收成一条过程组，最后的回答留在组外', () => {
    const grouped = groupToolSteps(
      timelineOf([
        msg(1, '先看看目录里有什么'),
        msg(2, '调用工具 Glob：*.ts'),
        msg(3, '工具结果：3 个文件', 'user'),
        msg(4, '找到了，再跑一下测试'),
        msg(5, '调用工具 Bash：npm test'),
        msg(6, '工具结果：全部通过', 'user'),
        msg(7, '测试都通过了，结论是……'),
      ]),
    )
    // 一条过程组 + 一条回答，顺序不变。
    expect(grouped.map((item) => item.kind)).toEqual(['group', 'message'])
    const group = groupsOf(grouped)[0]!
    // 组内按原顺序保留叙述与步骤（展开态照此渲染）。
    expect(group.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([1, 2, 3, 4, 5, 6])
    // 步数只数调用（票 55 审查 ⑤），叙述单独计数。
    expect(group.count).toBe(2)
    expect(group.narrations).toBe(2)
    expect(group.tools).toEqual(['Glob', 'Bash'])
    // 回答 = 最后一个工具步骤之后的那句叙述。
    expect(seqOf(grouped[1]!)).toBe(7)
  })

  it('生成过程两帧：叙述先落库时显示在时间线末尾；工具步骤一到就收进组', () => {
    // 帧 1：叙述后面还没有工具步骤——不成组，原样通过（时间线末尾可见）。
    const frame1 = groupToolSteps(timelineOf([msg(1, '先看看目录里有什么')]))
    expect(frame1.map((item) => item.kind)).toEqual(['message'])
    // 帧 2：下一个工具步骤到达后重新分组，叙述收进同一条组。
    const frame2 = groupToolSteps(timelineOf([msg(1, '先看看目录里有什么'), msg(2, '调用工具 Glob：*.ts')]))
    expect(frame2.map((item) => item.kind)).toEqual(['group'])
    expect(groupsOf(frame2)[0]!.items).toHaveLength(2)
  })

  it('只有步骤、没有叙述的一轮仍是旧形态（narrations=0，步数只数调用）', () => {
    const grouped = groupToolSteps(
      timelineOf([msg(1, '调用工具 Bash：ls'), msg(2, '工具结果：a b c', 'user'), msg(3, '调用工具 Bash：pwd')]),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['group'])
    const group = groupsOf(grouped)[0]!
    expect(group.count).toBe(2)
    expect(group.narrations).toBe(0)
    expect(group.tools).toEqual(['Bash'])
  })

  it('没有工具步骤的一轮不出现过程组：叙述原样通过', () => {
    const grouped = groupToolSteps(timelineOf([msg(1, '今天天气不错'), msg(2, '是啊，适合出门')]))
    expect(grouped.map((item) => item.kind)).toEqual(['message', 'message'])
    expect(grouped.every((item) => item.kind !== 'group')).toBe(true)
  })

  it('被叙述隔开的步骤合进一条组（票 55 只认相邻的行为由本票改写）', () => {
    const grouped = groupToolSteps(
      timelineOf([msg(1, '调用工具 Glob：*.ts'), msg(2, '先说结论：没问题'), msg(3, '调用工具 Bash：ls')]),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['group'])
    const group = groupsOf(grouped)[0]!
    expect(group.items).toHaveLength(3)
    expect(group.count).toBe(2)
    expect(group.narrations).toBe(1)
  })

  it('审批卡不进组也不打断组：解释句与卡之后的步骤同组，卡单独出现', () => {
    const grouped = groupToolSteps(
      buildTimelineItems(
        [
          msg(1, '我需要删掉临时目录'),
          msg(2, '调用工具 Bash：rm -rf tmp'),
          msg(3, '工具结果：已删除', 'user'),
          msg(4, '临时目录已清理干净'),
        ],
        [],
        [cardOf('req-1', '2026-01-02T00:00:02Z')],
        [],
      ),
    )
    // 卡不进组、按原位单独出现（解释句之后、回答之前），组跨卡合成一条。
    expect(grouped.map((item) => item.kind)).toEqual(['group', 'card', 'message'])
    const group = groupsOf(grouped)[0]!
    expect(group.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([1, 2, 3])
    // 卡之后的这句是回答，留在组外。
    expect(seqOf(grouped[2]!)).toBe(4)
  })

  it('决策痕迹同卡：不进组、不打断组', () => {
    const grouped = groupToolSteps(
      buildTimelineItems(
        [msg(1, '我先重启服务'), msg(2, '调用工具 Bash：restart'), msg(3, '工具结果：已重启', 'user'), msg(4, '服务已恢复')],
        [],
        [],
        [traceOf('req-1', '2026-01-02T00:00:02Z')],
      ),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['group', 'trace', 'message'])
    expect(groupsOf(grouped)[0]!.items).toHaveLength(3)
  })

  it('没有工具步骤的段不成组：叙述与审批卡都按原顺序原样通过', () => {
    const grouped = groupToolSteps(
      buildTimelineItems(
        [msg(1, '我先说明一下'), msg(2, '继续说明'), msg(3, '再补充一句')],
        [],
        [cardOf('req-1', '2026-01-02T00:00:02Z')],
        [],
      ),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['message', 'card', 'message', 'message'])
  })

  it('用户消息隔断并结束过程：前段收组、后段另起组，两段各自的回答留在外面', () => {
    const grouped = groupToolSteps(
      timelineOf([
        msg(1, '先查一下日志'),
        msg(2, '调用工具 Bash：tail log'),
        msg(3, '日志里没有错误记录'),
        msg(4, '再查一下数据库', 'user'),
        msg(5, '好的，我去看数据库'),
        msg(6, '调用工具 Bash：select 1'),
        msg(7, '数据库连接正常'),
      ]),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['group', 'message', 'message', 'group', 'message'])
    expect(groupsOf(grouped)[0]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([1, 2])
    expect(groupsOf(grouped)[1]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([5, 6])
  })

  it('发送回显隔断：叙述被回显顶替后不进组', () => {
    // 回显顶替 seq=1 的持久化行：回显行照旧单独出现，后面的步骤另起组。
    const grouped = groupToolSteps(
      buildTimelineItems([msg(1, '好的，我去看数据库'), msg(2, '调用工具 Bash：select 1')], [echoOf('e1', 1)], [], []),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['echo', 'group'])
    expect(groupsOf(grouped)[0]!.narrations).toBe(0)
  })

  it('轮次结束行是一轮的终点：下一轮的叙述收进下一轮的组，上一轮的回答不受影响', () => {
    const grouped = groupToolSteps(
      timelineOf([
        msg(1, '调用工具 Bash：ls'),
        msg(2, '工具结果：done', 'user'),
        msg(3, '文件都在'),
        msg(4, '本轮结束（success，1 轮，耗时 2.6s）', 'system'),
        msg(5, '这轮我先列出文件'),
        msg(6, '调用工具 Glob：*.md'),
        msg(7, '找到了两个文档'),
      ]),
    )
    // 组 + 回答 + 轮次结束行 + 组 + 回答。
    expect(grouped.map((item) => item.kind)).toEqual(['group', 'message', 'message', 'group', 'message'])
    // 第一轮：步骤组 + 回答。
    expect(groupsOf(grouped)[0]!.items).toHaveLength(2)
    expect(seqOf(grouped[1]!)).toBe(3)
    expect(seqOf(grouped[2]!)).toBe(4)
    // 第二轮：叙述 + 步骤同组。
    expect(groupsOf(grouped)[1]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([5, 6])
  })

  it('isNarrationItem 只认 assistant 的普通正文（步骤行、系统行、用户行都不是叙述）', () => {
    const items = timelineOf([
      msg(1, '普通正文'),
      msg(2, '调用工具 Bash：ls'),
      msg(3, '本轮结束（success，1 轮，耗时 2.6s）', 'system'),
      msg(4, '用户说话', 'user'),
    ])
    expect(items.map(isNarrationItem)).toEqual([true, false, false, false])
  })

  it('空时间线进空组列表；输入数组与项不被改动', () => {
    expect(groupToolSteps([])).toEqual([])
    const items = timelineOf([msg(1, '调用工具 Glob：x')])
    const snapshot = JSON.parse(JSON.stringify(items)) as TimelineItem[]
    groupToolSteps(items)
    expect(items).toEqual(snapshot)
  })

  it('toolToolsOf 给摘要条的工具名片段（去重、保序）', () => {
    const items = timelineOf([
      msg(1, '调用工具 Glob：*.ts'),
      msg(2, '工具结果：3 个文件', 'user'),
      msg(3, '调用工具 Glob：*.vue'),
    ])
    expect(toolToolsOf(items)).toEqual(['Glob'])
    expect(toolToolsOf([])).toEqual([])
  })

  it('审批卡排在过程起点之前时不打断组：卡按原位出现，组条锚在第一条成员上', () => {
    // 卡 → 解释句 → 步骤 → 回答：卡原位（组条之前）单独出现，解释句与
    // 卡之后的步骤合成同一条组，回答留在外面。
    const grouped = groupToolSteps(
      buildTimelineItems(
        [
          msg(1, '我需要删掉临时目录'),
          msg(2, '调用工具 Bash：rm -rf tmp'),
          msg(3, '工具结果：已删除', 'user'),
          msg(4, '临时目录已清理干净'),
        ],
        [],
        [cardOf('req-1', '2026-01-02T00:00:01Z')],
        [],
      ),
    )
    expect(grouped.map((item) => item.kind)).toEqual(['card', 'group', 'message'])
    expect(groupsOf(grouped)[0]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([1, 2, 3])
    expect(seqOf(grouped[2]!)).toBe(4)
  })

  it('非轮末的系统行与图片占位都把一轮拆成两条过程组（隔断项原样通过）', () => {
    const turn = (middle: AgentMessage): AgentMessage[] => [
      msg(1, '先做第一件事'),
      msg(2, '调用工具 Bash：ls'),
      msg(3, '工具结果：done', 'user'),
      middle,
      msg(5, '接着做第二件事'),
      msg(6, '调用工具 Glob：*.md'),
      msg(7, '两件事都做完了'),
    ]
    const placeholder = JSON.stringify({
      v: 1, sid: 'abc', line: '01234567-89ab-cdef-0123-456789abcdef', n: 0,
      w: 640, h: 480, bytes: 2048, type: 'image/png', sha256: 'a'.repeat(64),
    })
    for (const middle of [msg(4, '本机安全策略已拒绝：Bash（deny 规则）', 'system'), msg(4, placeholder, 'user', 'image')]) {
      const grouped = groupToolSteps(timelineOf(turn(middle)))
      // 前段收组、隔断项原样通过、后段另起组、最后的回答留在外面。
      expect(grouped.map((item) => item.kind)).toEqual(['group', 'message', 'group', 'message'])
      expect(groupsOf(grouped)[0]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([1, 2, 3])
      expect(groupsOf(grouped)[1]!.items.map((item) => (item.kind === 'message' ? item.msg.seq : -1))).toEqual([5, 6])
      expect(seqOf(grouped[1]!)).toBe(4)
      expect(seqOf(grouped[3]!)).toBe(7)
    }
  })
})
