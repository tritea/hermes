// 每台助手上次选择的本地记忆（票 58，计划 §4.3）：单键一张表、带版本
// 前缀；纯函数 + 注入 Storage（测试不碰真 localStorage）。
//
// 记忆只是初值：读取方必须对照当前清单校验（chatModelModel 的
// resolveModelChoice/resolveEffortChoice），不在清单的旧值自动回退。

export const CHAT_MODEL_MEMORY_KEY = 'hermes.chatModel.v1'

export interface ChatModelChoice {
  // model 是清单里的 id（含保留值 default），空串表示不记录。
  model: string
  // effort 是 low|medium|high|max，或空串表示“不指定”。
  effort: string
}

// browserStorage 返回浏览器的 localStorage；隐私模式/无 window 时为
// undefined（调用方按“没有记忆”处理，不抛错）。
export function browserStorage(): Storage | undefined {
  try {
    return typeof window === 'undefined' ? undefined : window.localStorage
  } catch {
    return undefined
  }
}

// parseTable 把存储里的 JSON 宽松解析成表：不是对象、条目形状不对一律
// 丢弃（坏数据不能让模型选择整块失效）。
function parseTable(raw: string | null): Record<string, ChatModelChoice> {
  if (raw === null) return {}
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return {}
  }
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
  const table: Record<string, ChatModelChoice> = {}
  for (const [agentID, value] of Object.entries(parsed)) {
    if (value === null || typeof value !== 'object' || Array.isArray(value)) continue
    const record = value as Record<string, unknown>
    if (typeof record.model !== 'string') continue
    const effort = typeof record.effort === 'string' ? record.effort : ''
    table[agentID] = { model: record.model, effort }
  }
  return table
}

// readChatModelMemory 读一台助手的选择；没有/损坏返回 undefined。
export function readChatModelMemory(storage: Storage | undefined, agentID: string): ChatModelChoice | undefined {
  if (storage === undefined || agentID === '') return undefined
  let raw: string | null
  try {
    raw = storage.getItem(CHAT_MODEL_MEMORY_KEY)
  } catch {
    return undefined
  }
  return parseTable(raw)[agentID]
}

// writeChatModelMemory 写一台助手的选择：读整表、换掉这一条、整表写回
// （不可变约定；其他助手的选择不受影响）。存储不可用/写满时静默降级
// ——记忆是增强，不能挡住本次选择生效。
export function writeChatModelMemory(
  storage: Storage | undefined,
  agentID: string,
  choice: ChatModelChoice,
): void {
  if (storage === undefined || agentID === '') return
  try {
    const table = parseTable(storage.getItem(CHAT_MODEL_MEMORY_KEY))
    const next: Record<string, ChatModelChoice> = {
      ...table,
      [agentID]: { model: choice.model, effort: choice.effort },
    }
    storage.setItem(CHAT_MODEL_MEMORY_KEY, JSON.stringify(next))
  } catch {
    // 忽略：写不进去下次再写，界面行为不受影响。
  }
}