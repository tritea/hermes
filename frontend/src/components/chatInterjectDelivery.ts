// 插话送达文本（票 67 审查修复 2）：服务器把一条插话交给 Claude Code 时，
// Stop 回应里的 reason 不是光秃秃的正文，而是“固定说明 + 换行 + 正文”。
// 文字与服务器逐字一致——对应 model/instruction.go 的 instructionDeliveryHead
// 与 instructionHeadSeparator（FrameInstructionDelivery 的拼法，由
// services/instructions/delivery.go 在送达时调用）。回显去重按整段对，不再
// 按正文全等，避免误吞电脑上随手输入的同文短句。
// 两边任何一处改了固定说明，chatInterjectModel.spec 的对拍用例会先红。
export const INTERJECTION_DELIVERY_HEAD = '用户通过 Hermes 补充了以下指令，请当作用户本人的要求继续执行：'

// INTERJECTION_DELIVERY_SEPARATOR 固定说明与第一条正文之间的换行
// （服务器 instructionHeadSeparator = "\n"）。
export const INTERJECTION_DELIVERY_SEPARATOR = '\n'

// interjectionEchoText 一条指令单独送达时记录文件里可能出现的整段文本
// （固定说明 + 换行 + 正文；多条合并送达以空行分隔，不属于“某一条已送达
// 插话的正文”的整段匹配）。
export function interjectionEchoText(body: string): string {
  return `${INTERJECTION_DELIVERY_HEAD}${INTERJECTION_DELIVERY_SEPARATOR}${body}`
}