// CLI 注入标签的收敛纯逻辑（remote-agent 票 76）：Claude Code 往 transcript
// 用户侧注入的上下文（IDE 打开/选中、slash 命令与命令输出、系统提示注记）
// 在网页上收敛成一行淡色小字 + 可展开的原文——时间线不再漏出标签原文，
// 信息也不丢（原文都在展开区）。解析对象是持久化 user 行的整段文本：代理
// 原样补传且历史回填批次没有 origin 标注，所以按 user 行统一处理，不看
// 来源（票 76 现状一节）。
//
// 纯函数：输入字符串不被改动，返回全新数组；未知/残缺标签一律原样留在
// 正文段（不猜测）——只有“已知名字 + 自己的闭合标签”才用非贪婪正则提取。
// 单行文案不在本模块拼装：这里只给原料（路径/命令/计数 + 展开区原文数组），
// 文案在组件层用 i18n 拼（zh/en 各自措辞）。

// HarnessSegment 是解析出的一条分段：
// - text：正文段（组件层照走 MarkdownBody 的消毒通道；空白段不会出现）；
// - ide-open：IDE 打开文件——file 是提取出的路径（旧版裸路径也算命中），
//   提不出时组件层回退 fallback（截断原文一行）；originals 是展开区原文；
// - ide-select：IDE 选中——brief 是“文件名:起-止行”（只提得出文件就只有
//   文件名），提不出为 null（组件层省略简报）；originals 是展开区全文；
// - run：命令与命令输出——相邻的命令家族（command-name/-message/-args、
//   旧版 bash-input）与输出标签（bash-stdout / local-command-stdout）合并
//   成一段；command 是“/cmd args”或裸命令，提不出为 null（组件层显示
//   “命令输出”）；hasOutput 标记有没有相邻的输出标签；originals 是展开区
//   原文；
// - notes：系统提示注记（system-reminder / task-notification / “Caveat:
//   The messages below…”注记行）合并计数——count 是段数，originals 逐段
//   进展开区（组件层段间画分隔线）。
export type HarnessSegment =
  | { kind: 'text'; text: string }
  | { kind: 'ide-open'; file: string | null; fallback: string; originals: readonly string[] }
  | { kind: 'ide-select'; brief: string | null; originals: readonly string[] }
  | { kind: 'run'; command: string | null; hasOutput: boolean; originals: readonly string[] }
  | { kind: 'notes'; count: number; originals: readonly string[] }

// —— 标签词汇（transcript 实样，只增不改）——
const NOTE_TAG_NAMES: ReadonlySet<string> = new Set([
  'system-reminder',
  'task-notification',
  'local-command-caveat',
])
const RUN_TAG_NAMES: ReadonlySet<string> = new Set([
  'command-name',
  'command-message',
  'command-args',
  'bash-input',
  'bash-stdout',
  'local-command-stdout',
])
// RUN_START_TAG_NAMES 是开启一条“运行”的标签（输出标签不算）：输出之后
// 又来一个开启标签，说明前一条命令已完整，要另起一段（审查轻2）。
const RUN_START_TAG_NAMES: ReadonlySet<string> = new Set([
  'command-name',
  'command-message',
  'command-args',
  'bash-input',
])
const OUTPUT_TAG_NAMES: ReadonlySet<string> = new Set(['bash-stdout', 'local-command-stdout'])

// “Caveat: The messages below…”是命令消息前的注记行首（整行进展开区）；
// 新版本同一件事换成闭合标签 <local-command-caveat>，两种形态都收（审查中1）。
const CAVEAT_LINE_PREFIX = 'Caveat: The messages below'

// TAG_SOURCE 只收已知家族的名字：闭合的已知标签才提取，非贪婪到本标签
// 自己的闭合；未知/残缺标签不命中 → 原样留在正文段（MarkdownBody 会把
// 尖括号转义成字面显示）。
const TAG_SOURCE =
  '<(ide_opened_file|ide_selection|local-command-caveat|command-name|command-message|command-args|bash-input|bash-stdout|local-command-stdout|system-reminder|task-notification)>([\\s\\S]*?)</\\1>'

// FenceSpan 是一段成对 ``` 围栏在整段文本里的区间（审查中3）：围栏是
// markdown 代码块，里面的已知标签是代码内容不是注入，整段原样进一个
// 正文段（不提取、不拆断）；未闭合的围栏不透明到结尾。
interface FenceSpan {
  readonly start: number
  readonly end: number
}

// collectFenceSpans 按行找围栏对：行首 ```（允许行首空白）开、下一个
// 行首 ``` 收；开而不闭到结尾。
function collectFenceSpans(text: string): readonly FenceSpan[] {
  const spans: FenceSpan[] = []
  const lines = text.split('\n')
  let openStart = -1
  let offset = 0
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index] ?? ''
    const lineStart = offset
    offset += line.length + 1
    if (!line.trimStart().startsWith('```')) continue
    if (openStart < 0) {
      openStart = lineStart
      continue
    }
    spans.push({ start: openStart, end: lineStart + line.length })
    openStart = -1
  }
  if (openStart >= 0) spans.push({ start: openStart, end: text.length })
  return spans
}

// —— 扫描的中间结构（不导出）——
interface TagNode {
  readonly kind: 'tag'
  readonly name: string
  readonly content: string
  readonly raw: string
}

interface TextNode {
  readonly kind: 'text'
  readonly value: string
}

type ScanNode = TagNode | TextNode

// tokenize 把整段文本切成文本节点与已知标签节点（各标签的内容不再二次
// 解析——嵌套的未知标签随内容留在该段原文里）。围栏区间里的标签命中
// 直接跳过（不设置节点、扫描位置推到围栏末尾），围栏原文随相邻文本合成
// 一个正文段（审查中3）。
function tokenize(text: string): readonly ScanNode[] {
  const tagRe = new RegExp(TAG_SOURCE, 'g')
  const fences = collectFenceSpans(text)
  const nodes: ScanNode[] = []
  let at = 0
  for (;;) {
    const match = tagRe.exec(text)
    if (match === null) break
    const fence = fences.find((span) => match.index >= span.start && match.index < span.end)
    if (fence !== undefined) {
      tagRe.lastIndex = fence.end
      continue
    }
    if (match.index > at) nodes.push({ kind: 'text', value: text.slice(at, match.index) })
    nodes.push({ kind: 'tag', name: match[1] ?? '', content: match[2] ?? '', raw: match[0] })
    at = match.index + match[0].length
  }
  if (at < text.length) nodes.push({ kind: 'text', value: text.slice(at) })
  return nodes
}

// splitCaveat 从文本块里摘出注记行（行首命中前缀，整行收窄后进注记组），
// 其余行原样拼回 rest。
function splitCaveat(value: string): { notes: readonly string[]; rest: string } {
  const notes: string[] = []
  const kept: string[] = []
  for (const line of value.split('\n')) {
    if (line.trimStart().startsWith(CAVEAT_LINE_PREFIX)) notes.push(line.trim())
    else kept.push(line)
  }
  return { notes, rest: kept.join('\n') }
}

// runCommandOf 从同族标签里提取单行原料：bash-input（旧版 `!` 命令）优先，
// 其次 command-name（内容自带斜杠）拼 command-args，再退 command-message。
function runCommandOf(tags: readonly TagNode[]): string | null {
  const input = tags.find((tag) => tag.name === 'bash-input')
  const inputText = input?.content.trim() ?? ''
  if (inputText !== '') return inputText
  const name = tags.find((tag) => tag.name === 'command-name')
  const nameText = name?.content.trim() ?? ''
  const args = tags.find((tag) => tag.name === 'command-args')
  const argsText = args?.content.trim() ?? ''
  if (nameText !== '') return argsText !== '' ? `${nameText} ${argsText}` : nameText
  const message = tags.find((tag) => tag.name === 'command-message')
  const messageText = message?.content.trim() ?? ''
  return messageText !== '' ? messageText : null
}

// openedFileOf 提取打开的路径：现行格式一句话里带路径；旧版内容就是裸
// 路径（单行、无空白）。都提不出返回 null（组件层回退截断原文一行）。
const OPENED_FILE_RE = /opened the file (.+?) in the IDE/

function openedFileOf(content: string): string | null {
  const fromSentence = OPENED_FILE_RE.exec(content)?.[1]?.trim() ?? ''
  if (fromSentence !== '') return fromSentence
  const bare = content.trim()
  if (bare !== '' && !/\s/.test(bare)) return bare
  return null
}

// selectedBriefOf 提取“文件名:起-止行”简报：只提得出文件就只有文件名，
// 都提不出返回 null（组件层省略简报）。路径用前瞻截断（审查中2）：真实
// 句式的路径收尾是“冒号+换行”（本机文件）或“ in the IDE.”（旧变体），
// 路径捕获停在终止符之前——不能用 `.` 收尾判定，不然文件名自带的点会把
// 路径截短（chat.vue → chat）、真实数据恒失配。起止行相同时只给单个行号
// （25 to 25 → 25）。
const SELECTED_LINES_RE =
  /selected the lines (\d+)(?:\s+to\s+(\d+))? from (?:file:)?(.+?)(?=(?:[:.])(?:\s|$)|\s+in\s+the\s+IDE\.?)/

function selectedBriefOf(content: string): string | null {
  const match = SELECTED_LINES_RE.exec(content)
  const start = match?.[1] ?? ''
  if (start === '') return null
  const end = match?.[2] ?? ''
  const path = match?.[3] ?? ''
  const file = path.split(/[\\/]/).pop()?.trim() ?? ''
  const range = end === '' || end === start ? start : `${start}-${end}`
  if (file === '') return range
  return `${file}:${range}`
}

// firstLineOf 截原文一行（首个非空行）——ide 打开提不出路径时的单行回退。
function firstLineOf(value: string): string {
  const line = value.split('\n').find((candidate) => candidate.trim() !== '')
  return line?.trim() ?? ''
}

// pushText 切正文段：注记行并入注记组（注记物理上在块首，先出），其余
// 非空文本才成段（空白段丢弃）。
function pushText(segments: HarnessSegment[], value: string): void {
  const { notes, rest } = splitCaveat(value)
  if (notes.length > 0) segments.push({ kind: 'notes', count: notes.length, originals: notes })
  if (rest.trim() !== '') segments.push({ kind: 'text', text: rest })
}

function pushIdeOpen(segments: HarnessSegment[], node: TagNode): void {
  segments.push({
    kind: 'ide-open',
    file: openedFileOf(node.content),
    fallback: firstLineOf(node.content),
    originals: [node.raw],
  })
}

function pushIdeSelect(segments: HarnessSegment[], node: TagNode): void {
  segments.push({
    kind: 'ide-select',
    brief: selectedBriefOf(node.content),
    originals: [node.raw],
  })
}

// flushNoteGroup 从 start（首个注记标签）起吸收相邻的注记家族：只含空白/
// 注记行的间隙跨过去，间隙里的注记行计入本组；遇到正文段或别的家族停，
// 停点节点交回主循环处理。返回停下的下标。
function flushNoteGroup(segments: HarnessSegment[], nodes: readonly ScanNode[], start: number): number {
  const first = nodes[start]
  if (first === undefined || first.kind !== 'tag') return start + 1
  const originals: string[] = [first.raw]
  let count = 1
  let pending: readonly string[] = []
  let i = start + 1
  while (i < nodes.length) {
    const node = nodes[i]
    if (node === undefined) break
    if (node.kind === 'text') {
      const { notes, rest } = splitCaveat(node.value)
      if (rest.trim() !== '') break
      pending = [...pending, ...notes]
      i += 1
      continue
    }
    if (!NOTE_TAG_NAMES.has(node.name)) break
    originals.push(...pending, node.raw)
    count += 1 + pending.length
    pending = []
    i += 1
  }
  originals.push(...pending)
  count += pending.length
  segments.push({ kind: 'notes', count, originals })
  return i
}

// flushRunGroup 从 start（首个命令/输入/输出标签）起吸收相邻的同族标签，
// 合并成一段“运行”标注；间隙里的注记行不属于本族——攒起来在本组前单独
// 成注记组（物理位置在本组之前）。输出标签之后又来命令族标签时，前一条
// 命令（命令+输出）已完整：先落一段、另起新段（审查轻2），不然两条命令
// 并成一段、单行只显示第一条。返回停下的下标。
function flushRunGroup(segments: HarnessSegment[], nodes: readonly ScanNode[], start: number): number {
  let tags: TagNode[] = []
  let gapNotes: readonly string[] = []
  let pending: readonly string[] = []
  let i = start
  const flushRun = (): void => {
    if (tags.length === 0) return
    if (gapNotes.length > 0) {
      segments.push({ kind: 'notes', count: gapNotes.length, originals: gapNotes })
      gapNotes = []
    }
    segments.push({
      kind: 'run',
      command: runCommandOf(tags),
      hasOutput: tags.some((tag) => OUTPUT_TAG_NAMES.has(tag.name)),
      originals: tags.map((tag) => tag.raw),
    })
    tags = []
  }
  while (i < nodes.length) {
    const node = nodes[i]
    if (node === undefined) break
    if (node.kind === 'text') {
      const { notes, rest } = splitCaveat(node.value)
      if (rest.trim() !== '') break
      pending = [...pending, ...notes]
      i += 1
      continue
    }
    if (!RUN_TAG_NAMES.has(node.name)) break
    gapNotes = [...gapNotes, ...pending]
    pending = []
    const last = tags[tags.length - 1]
    if (last !== undefined && OUTPUT_TAG_NAMES.has(last.name) && RUN_START_TAG_NAMES.has(node.name)) {
      flushRun()
    }
    tags.push(node)
    i += 1
  }
  gapNotes = [...gapNotes, ...pending]
  flushRun()
  return i
}

// mergeAdjacentNotes 把相邻的注记组并成一组计数（间隙注记与紧邻标签组
// 本来就是同一批系统提示）。
function mergeAdjacentNotes(segments: readonly HarnessSegment[]): HarnessSegment[] {
  const merged: HarnessSegment[] = []
  for (const segment of segments) {
    const last = merged[merged.length - 1]
    if (segment.kind === 'notes' && last?.kind === 'notes') {
      merged[merged.length - 1] = {
        kind: 'notes',
        count: last.count + segment.count,
        originals: [...last.originals, ...segment.originals],
      }
      continue
    }
    merged.push(segment)
  }
  return merged
}

// parseInto 主循环：按扫描顺序分段，各家族吸收相邻成员。
function parseInto(text: string): HarnessSegment[] {
  const segments: HarnessSegment[] = []
  const nodes = tokenize(text)
  let i = 0
  while (i < nodes.length) {
    const node = nodes[i]
    if (node === undefined) break
    if (node.kind === 'text') {
      pushText(segments, node.value)
      i += 1
      continue
    }
    if (NOTE_TAG_NAMES.has(node.name)) {
      i = flushNoteGroup(segments, nodes, i)
      continue
    }
    if (RUN_TAG_NAMES.has(node.name)) {
      i = flushRunGroup(segments, nodes, i)
      continue
    }
    if (node.name === 'ide_opened_file') pushIdeOpen(segments, node)
    else pushIdeSelect(segments, node) // ide_selection
    i += 1
  }
  return segments
}

// parseHarnessMarks 把一条 user 行文本解析成分段数组：正文段照走
// MarkdownBody，标注段由组件层拼单行文案并挂展开区。输入不被改动；
// 全文没有已知标签时返回单个正文段（渲染与不解析时一致）。
export function parseHarnessMarks(text: string): HarnessSegment[] {
  return mergeAdjacentNotes(parseInto(text))
}
