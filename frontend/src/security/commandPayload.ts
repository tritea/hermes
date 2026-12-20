// 指令签名载荷的规范构造（票 58，计划 §2.4）：与 Go 的 commandPayloadOf
// 逐字节一致——键只在非空时出现，因此老客户端签出的字节不变。
//
// 四个调用点（新建、续开、发消息、切换模型）一律经这里构造，禁止再手拼：
// 任何一处漏键都会是 invalid_signature。
//
// 语义提醒：网页的“默认”项**不产生任何键**——空 = 让远程助手用它配置的
// 默认模型（它再决定是否带 --model）。保留值 "default" 只是线上旧客户端
// 的兼容写法：这里同样视作“不指定”，避免绕过 agent.yaml 里的默认配置。

// modelForWire 把“默认”归一成空串：请求体与签名载荷都据此决定是否带键。
export function modelForWire(model: string | undefined): string {
  if (model === undefined || model === 'default') return ''
  return model
}

// pickChoice 返回只含非空取值的键片段（不可变：不碰输入）。
function pickChoice(model?: string, effort?: string): { model?: string; effort?: string } {
  const outgoingModel = modelForWire(model)
  return {
    ...(outgoingModel !== '' ? { model: outgoingModel } : {}),
    ...(effort !== undefined && effort !== '' ? { effort } : {}),
  }
}

export interface StartPayloadInput {
  cwd: string
  text: string
  model?: string
  effort?: string
}

export interface ResumePayloadInput {
  cwd: string
  fork: boolean
  session_id: string
  model?: string
  effort?: string
}

export interface SendPayloadInput {
  cwd: string
  session_row_id: string
  text: string
  model?: string
  effort?: string
}

export interface SetModelPayloadInput {
  session_row_id: string
  model?: string
  effort?: string
}

export interface StartPayload {
  cwd: string
  text: string
  model?: string
  effort?: string
}

export interface ResumePayload {
  cwd: string
  fork: boolean
  session_id: string
  model?: string
  effort?: string
}

export interface SendPayload {
  cwd: string
  session_row_id: string
  text: string
  model?: string
  effort?: string
}

export interface SetModelPayload {
  session_row_id: string
  model?: string
  effort?: string
}

// startPayload：{cwd, text[, model][, effort]}。
export function startPayload(input: StartPayloadInput): StartPayload {
  return { cwd: input.cwd, text: input.text, ...pickChoice(input.model, input.effort) }
}

// resumePayload：{cwd, fork, session_id[, model][, effort]}。
export function resumePayload(input: ResumePayloadInput): ResumePayload {
  return {
    cwd: input.cwd,
    fork: input.fork,
    session_id: input.session_id,
    ...pickChoice(input.model, input.effort),
  }
}

// sendPayload：{cwd, session_row_id, text[, model][, effort]}——取值来自会话
// 详情（服务器把行上的值放进帧，签名必须与帧一致）。
export function sendPayload(input: SendPayloadInput): SendPayload {
  return {
    cwd: input.cwd,
    session_row_id: input.session_row_id,
    text: input.text,
    ...pickChoice(input.model, input.effort),
  }
}

// setModelPayload：{session_row_id[, model][, effort]}。
export function setModelPayload(input: SetModelPayloadInput): SetModelPayload {
  return { session_row_id: input.session_row_id, ...pickChoice(input.model, input.effort) }
}

// InterjectPayloadInput 是插话载荷的入参（票 67）：session_row_id 是**本机
// 行** ID（详情 interject.local_session_id，不是页面行）；text 是服务器
// 收到的原文（首尾已 trim，调用方负责）。
export interface InterjectPayloadInput {
  session_row_id: string
  text: string
}

// interjectPayload：{session_row_id, text}——键固定两枚、恒在（与 Go 侧
// agent/signing.go 的 commandPayloadOf 对 instruction.interject 的取键一致，
// 键序 canonicalJSON 按字典序排：session_row_id 在前）。禁止再手拼。
export function interjectPayload(input: InterjectPayloadInput): { session_row_id: string; text: string } {
  return { session_row_id: input.session_row_id, text: input.text }
}