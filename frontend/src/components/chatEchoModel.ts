// 发送回显的对账纯逻辑（remote-agent 票 10，spec 决策 14）：用户消息发出
// 后立刻在消息流出现（乐观 UI），服务端回放（role=user 的持久化行）到达
// 后按「文本相同 + seq 大于发送时刻水位」对账——副本转“已送达”而不是
// 删掉，用户才有“那边收到了”的确认感；对不上账（POST 失败）的副本标
// “发送失败”允许就地重发。服务端仍是消息的唯一权威：对账成功后回显行
// 顶替（渲染层隐藏）同 seq 的持久化行，不产生重复。
import type { AgentMessage } from '@/api/schema'
import type { SayRoute } from '@/api/conversationSchema'

// ChatEcho 是一条待对账的本地回显副本。sentAfterSeq 是发送时刻本地已有
// 的最大 seq：回放行必须比它新才认定是这条消息的落库——历史里同文本的
// 旧消息不会误伤（票 10 对账规则的 seq 门）。
export interface ChatEcho {
  id: string
  text: string
  status: 'sending' | 'sent' | 'failed'
  sentAfterSeq: number
  matchedSeq: number | null
  // wasEnded 记发送时会话是否已结束（claude 进程退出）：这类消息走代理
  // 的自动续开（ADR-0014 原地续开），送达后给一次性提示。
  wasEnded: boolean
  // wasRunning 记发送时会话是否正在生成（票 32，对话即队列）：这类消息
  // 由服务端并入当前轮（steering），对账转 sent 后回显标“已并入当前轮”
  // 而非普通“已送达”——用户看得出这条是插进进行中的一轮。
  wasRunning: boolean
  // rejectCode 是远程助手拒绝这条消息的原因码（票 27，封闭词汇）：
  // 非空表示 failed 是“未送达：<原因>”，而不是普通发送失败。
  rejectCode?: string
  // route 是票 73 统一发话回应里的路由结果（web_direct/web_resume/inbox/
  // queued；缺省空串 = 无标注）。网页路径的标注只留在本次页面的回显副本上
  // （不落库，刷新后不保留）；指令路径的回显会被撤掉、由指令气泡渲染。
  route?: SayRoute | ''
}

// makeEcho 构造一条发送中的副本。id 由调用方生成（crypto.randomUUID）。
// route 缺省为空串（回应未到/旧服务端）。
export function makeEcho(
  id: string,
  text: string,
  sentAfterSeq: number,
  wasEnded: boolean,
  wasRunning: boolean,
  route: SayRoute | '' = '',
): ChatEcho {
  return { id, text, status: 'sending', sentAfterSeq, matchedSeq: null, wasEnded, wasRunning, route }
}

// setEchoRoute 把统一发话回应里的 route 写到指定回显副本上（票 73）：
// 命中且变化时换成新对象，其余副本保持原引用；输入数组与对象不被改动。
// 没有命中或 route 未变时原样返回（幂等）。
export function setEchoRoute(echoes: ChatEcho[], id: string, route: SayRoute | ''): ChatEcho[] {
  let changed = false
  const next = echoes.map((echo) => {
    if (echo.id !== id || (echo.route ?? '') === route) return echo
    changed = true
    return { ...echo, route }
  })
  return changed ? next : echoes
}

// reconcileEchoes 把回放行对到副本上：消息按 seq 升序扫描，每条
// role=user、文本相同且 seq 大于副本水位的行，分配给最老一条还在
// sending 且未对账的副本——同文本连发两条也能一一配对，同一行不重复
// 消费。返回新数组；对账的副本是新对象（不改原引用），未对账的保持原
// 引用；messages 数组不被改动。幂等：已 sent/failed 的副本不再参与，
// 翻页与事件交叠重复拉到同一行也不会二次配对。
export function reconcileEchoes(echoes: ChatEcho[], messages: AgentMessage[]): ChatEcho[] {
  // taken 记本轮已被配走的消息 seq：一条回放行只对一条副本。
  const taken = new Set<number>()
  let changed = false
  const next = echoes.map((echo) => {
    if (echo.status !== 'sending' || echo.matchedSeq !== null) return echo
    const hit = messages.find(
      (m) => m.role === 'user' && m.text === echo.text && m.seq > echo.sentAfterSeq && !taken.has(m.seq),
    )
    if (hit === undefined) return echo
    taken.add(hit.seq)
    changed = true
    return { ...echo, status: 'sent' as const, matchedSeq: hit.seq }
  })
  return changed ? next : echoes
}

// failPendingEcho 把最早一条仍在等待回执（sending）的副本转成“未送达”
// （票 27）：远程助手拒绝了 message.send，不会再有回放行到达——继续显示
// “发送中”就是假象。一条拒绝事件对应一条消息（事件载荷没有文本），多条
// 在途时按发送顺序各拒一条。返回新数组；没有在途副本时原样返回。
export function failPendingEcho(echoes: ChatEcho[], rejectCode: string): ChatEcho[] {
  const index = echoes.findIndex((echo) => echo.status === 'sending')
  if (index === -1) return echoes
  const next = [...echoes]
  next[index] = { ...next[index]!, status: 'failed' as const, rejectCode }
  return next
}
