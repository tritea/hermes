// 可选模型与推理强度的纯逻辑（票 58，计划 §4.1/§4.2）：清单展示、初值
// 解析（本机记忆 → 助手缺省 → “默认”）、选择校验、芯片可用性与“下一轮
// 生效”。组件只做接线与请求，行为都在这里用单测钉死。
import type { AgentProxy } from '@/api/schema'
import type { ChatModelChoice } from '@/components/chatModelMemory'
import type { Translate } from '@/components/chatWorkspaceModel'

// MODEL_DEFAULT 是保留 id：不带 --model（与“空串 = 不带该键”不同）。
export const MODEL_DEFAULT = 'default'

// EFFORT_LEVELS 是封闭词汇（与 Go 的 EffortLevels 同表）。
export const EFFORT_LEVELS = ['low', 'medium', 'high', 'max'] as const

export interface SwitchAvailability {
  disabled: boolean
  // reasonKey 非空表示点芯片时该给的白话提示（i18n 键）。
  reasonKey: string
}

function offeredModels(proxy: AgentProxy | undefined): Array<{ id: string; label: string }> {
  return (proxy?.models ?? []).map((item) => ({ id: item.id, label: item.label ?? '' }))
}

// offersModels 决定头部芯片是否出现：有清单才有下拉/芯片；空清单 = 今天
// 的形态（老远程助手）。
export function offersModels(proxy: AgentProxy | undefined): boolean {
  return offeredModels(proxy).length > 0
}

// offersModelCreation 决定新建面板是否渲染两个下拉：计划 §4.1 要求模型与
// 推理强度都非空才出现（只有一半会让用户以为能选完整）。
export function offersModelCreation(proxy: AgentProxy | undefined): boolean {
  return offersModels(proxy) && effortOptions(proxy).length > 0
}

// modelOptions 是界面的模型选项：只要助手有清单，“默认”就固定排第一
// （独立于清单是否上报了 default 项）——选中 = 不传 model/effort，由远程
// 助手配置的默认模型兜底。其余按助手上报的顺序展示。
export function modelOptions(proxy: AgentProxy | undefined): Array<{ id: string; label: string }> {
  const offered = offeredModels(proxy)
  if (offered.length === 0) return []
  const explicit = offered.find((item) => item.id === MODEL_DEFAULT)
  const rest = offered.filter((item) => item.id !== MODEL_DEFAULT)
  return [{ id: MODEL_DEFAULT, label: explicit?.label ?? '' }, ...rest]
}

// modelOptionLabel 是选项文案：清单给了 label 就用它（“默认（当前：…）”），
// 否则“默认”走界面词、其余回退 id。
export function modelOptionLabel(option: { id: string; label: string }, t: Translate): string {
  if (option.id === MODEL_DEFAULT && option.label === '') return t('chatModel.defaultModel')
  return option.label !== '' ? option.label : option.id
}

// effortOptions 返回允许的推理强度（顺序即展示顺序）。
export function effortOptions(proxy: AgentProxy | undefined): string[] {
  return [...(proxy?.efforts ?? [])]
}

// isOfferedModel 校验一个模型 id 是否在当前清单内。
export function isOfferedModel(proxy: AgentProxy | undefined, model: string): boolean {
  if (model === '') return false
  const offered = offeredModels(proxy)
  // “默认”是界面固定项：只要助手报过清单就成立。
  if (model === MODEL_DEFAULT) return offered.length > 0
  return offered.some((item) => item.id === model)
}

// isOfferedEffort 校验推理强度：空串合法（表示不指定），其余必须在清单内。
export function isOfferedEffort(proxy: AgentProxy | undefined, effort: string): boolean {
  return effort === '' || effortOptions(proxy).includes(effort)
}

// resolveModelChoice 解析初值：记忆里的 id 在清单内 → 用它；否则助手缺省
// （default_model）在清单内 → 用它；否则清单里的“默认”项 → 再否则第一项。
export function resolveModelChoice(proxy: AgentProxy | undefined, remembered?: ChatModelChoice): string {
  const ids = modelOptions(proxy).map((item) => item.id)
  if (remembered !== undefined && ids.includes(remembered.model)) return remembered.model
  const fallback = proxy?.default_model ?? ''
  if (fallback !== '' && ids.includes(fallback)) return fallback
  if (ids.includes(MODEL_DEFAULT)) return MODEL_DEFAULT
  return ids[0] ?? ''
}

// resolveEffortChoice 解析初值：记忆里明确选过（含空串“不指定”）且仍合法
// → 用它；否则助手缺省在清单内 → 用它；否则不指定。
export function resolveEffortChoice(proxy: AgentProxy | undefined, remembered?: ChatModelChoice): string {
  const efforts = effortOptions(proxy)
  if (remembered !== undefined && (remembered.effort === '' || efforts.includes(remembered.effort))) {
    return remembered.effort
  }
  const fallback = proxy?.default_effort ?? ''
  return efforts.includes(fallback) ? fallback : ''
}

// initialChoice 一次给出新建面板/切换面板的初值。
export function initialChoice(proxy: AgentProxy | undefined, remembered?: ChatModelChoice): ChatModelChoice {
  return {
    model: resolveModelChoice(proxy, remembered),
    effort: resolveEffortChoice(proxy, remembered),
  }
}

// modelLabel 是模型展示名：清单 label 优先；空值/“default”回退清单里的
// “默认”项，再回退界面词“默认”；清单外的旧取值原样显示 id（不猜）。
export function modelLabel(proxy: AgentProxy | undefined, model: string, t: Translate): string {
  const id = model === '' ? MODEL_DEFAULT : model
  const offered = offeredModels(proxy).find((item) => item.id === id)
  if (offered !== undefined && offered.label !== '') return offered.label
  if (id === MODEL_DEFAULT) return t('chatModel.defaultModel')
  return id
}

// effortLabel 是推理强度展示名：空 = “默认（不指定）”，已知四档走词条，
// 未知值原样显示（服务端新增档位时旧前端也不空白）。
export function effortLabel(effort: string, t: Translate): string {
  if (effort === '') return t('chatModel.defaultEffort')
  return (EFFORT_LEVELS as readonly string[]).includes(effort) ? t(`chatModel.effort_${effort}`) : effort
}

// switchAvailability 是芯片的可用性：在途、暂停、离线各有原因；离线时
// 芯片仍显示（点了给提示），但不可打开面板。
export function switchAvailability(proxy: AgentProxy | undefined, switching: boolean): SwitchAvailability {
  if (!offersModels(proxy)) return { disabled: true, reasonKey: '' }
  if (switching) return { disabled: true, reasonKey: 'chatModel.switching' }
  if (proxy?.paused === true) return { disabled: true, reasonKey: 'chatModel.paused' }
  if (proxy?.online !== true) return { disabled: true, reasonKey: 'chatModel.offline' }
  return { disabled: false, reasonKey: '' }
}

// nextTurnPending：切换成功时若这一轮仍在跑，代理要等下一轮才重启进程
// （计划 §3）——界面如实标注“下一轮生效”，这一轮结束后收起。
export function nextTurnPending(switched: ChatModelChoice | null, running: boolean): boolean {
  return switched !== null && running
}