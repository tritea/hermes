// 记住上次选中的助手（票 55，桌面三栏的默认选中）：localStorage 记
// agent_id，读写都做存储不可用（隐私模式等）的防御——记不住就退化为
// “默认第一个”。工作台写入（用户点选与自动选中），侧栏读取。
const AGENT_MEMORY_KEY = 'hermes.chat.agent'

export function rememberAgent(id: string): void {
  try {
    window.localStorage.setItem(AGENT_MEMORY_KEY, id)
  } catch {
    // 记不住可接受：下次回到默认第一个。
  }
}

export function recallAgent(): string {
  try {
    return window.localStorage.getItem(AGENT_MEMORY_KEY) ?? ''
  } catch {
    return '' // 存储不可用：默认第一个
  }
}
