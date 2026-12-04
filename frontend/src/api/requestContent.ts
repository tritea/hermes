// 请求正文的页面视图解析（api.md 第 7 节 content）：permission 保留原始
// tool_input，其中 Bash 请求把命令与模型给的描述分开；question 是
// questions 数组；plan 是计划全文。解析是防御性的：正文形态出乎意料时
// 退回原样 JSON 展示，绝不让详情页失败。
import { planContentSchema, questionContentSchema } from '@/api/schema'
import type { QuestionContent } from '@/api/schema'

// BashView 是 Bash 请求拆出来的两段：命令必显，描述可空（标注为模型所写）。
export interface BashView {
  command: string
  description: string | null
}

export interface PermissionContentView {
  bash: BashView | null
  rawText: string
}

export interface ContentView {
  permission: PermissionContentView | null
  questions: QuestionContent | null
  plan: string | null
  rawText: string
}

// parseContentView 把详情里的 content 解析成页面可用的视图。content 缺失
// 或不是对象时 rawText 为空串，页面显示占位文案。
export function parseContentView(kind: string, content: unknown): ContentView {
  const rawText = prettyJson(content)
  if (kind === 'question') {
    const parsed = questionContentSchema.safeParse(content)
    return { permission: null, questions: parsed.success ? parsed.data : null, plan: null, rawText }
  }
  if (kind === 'plan') {
    const parsed = planContentSchema.safeParse(content)
    return { permission: null, questions: null, plan: parsed.success ? parsed.data.plan : null, rawText }
  }
  return { permission: parsePermission(content), questions: null, plan: null, rawText }
}

// parsePermission 拆 Bash 的 command 与 description：字段缺失或类型不符
// 就丢弃该段（description 是模型附带的，可有可无）。
function parsePermission(content: unknown): PermissionContentView | null {
  if (content === null || typeof content !== 'object' || Array.isArray(content)) return null
  const record = content as Record<string, unknown>
  const command = readString(record.command)
  const description = readString(record.description)
  const bash: BashView | null =
    command === null ? null : { command, description: description === '' ? null : description }
  return { bash, rawText: prettyJson(content) }
}

function readString(value: unknown): string | null {
  return typeof value === 'string' && value !== '' ? value : null
}

function prettyJson(value: unknown): string {
  if (value === null || value === undefined) return ''
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}

// statusViewKind 把请求 kind 收敛成展示分支：未知类型按 permission 的
// 原样 JSON 展示。
export type RequestViewKind = 'permission' | 'question' | 'plan'

export function viewKindOf(kind: string): RequestViewKind {
  if (kind === 'question' || kind === 'plan') return kind
  return 'permission'
}
