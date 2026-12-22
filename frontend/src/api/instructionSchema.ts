// 指令条目（api.md 第 8 节，InstructionView 形态）。单独成文件是为了让
// conversationSchema（票 73 的 say 回应）能引用它而不与 schema.ts 形成
// 循环依赖；schema.ts 原样再导出，既有 import 不变。
import { z } from 'zod'

export const instructionSchema = z.object({
  id: z.string(),
  body: z.string(),
  status: z.string(),
  created_via: z.string(),
  // 送达时机（ADR-0008）：旧服务端缺键时按默认"下一轮结束"收。
  on_stop: z.boolean().default(true),
  on_prompt: z.boolean().default(false),
  created_at: z.iso.datetime(),
  delivered_at: z.iso.datetime().nullable(),
  delivered_via: z.string(),
})

export type Instruction = z.infer<typeof instructionSchema>
