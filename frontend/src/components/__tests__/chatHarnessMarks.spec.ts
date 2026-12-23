// CLI 注入标签收敛的纯函数用例（remote-agent 票 76）：各家族单发、混合、
// 相邻合并、多段注记计数、残缺/未知标签原样保留、空白段丢弃、纯标注消息、
// 输入不被改动。组件层（渲染与 i18n 拼装）在 ChatTimelineRowHarnessMarks
// .spec.ts 与 SessionChatPanelLocalWindow.spec.ts。
import { describe, expect, it } from 'vitest'
import { parseHarnessMarks } from '@/components/chatHarnessMarks'

function kindsOf(segments: ReturnType<typeof parseHarnessMarks>): string[] {
  return segments.map((segment) => segment.kind)
}

describe('chatHarnessMarks 的各家族单发（票 76）', () => {
  it('ide_opened_file 现行格式：提取路径，原文进展开区', () => {
    const text =
      '<ide_opened_file>The user opened the file /home/me/app/src/main.ts in the IDE. This may or may not be related to the current task.</ide_opened_file>'
    const segments = parseHarnessMarks(text)
    expect(segments).toHaveLength(1)
    const mark = segments[0]
    expect(mark).toMatchObject({ kind: 'ide-open', file: '/home/me/app/src/main.ts' })
    expect(mark?.kind === 'ide-open' && mark.originals).toEqual([text])
    expect(mark?.kind === 'ide-open' && mark.fallback).toContain('The user opened the file')
  })

  it('ide_opened_file 旧版裸路径：整段就是路径', () => {
    const segments = parseHarnessMarks('<ide_opened_file>/home/me/app/src/main.ts</ide_opened_file>')
    expect(segments[0]).toMatchObject({ kind: 'ide-open', file: '/home/me/app/src/main.ts' })
  })

  it('ide_opened_file 格式变了提不出路径：file 为空，回退截断原文一行', () => {
    const segments = parseHarnessMarks(
      '<ide_opened_file>格式变了，这句话里没有路径 in the IDE. 另起一句。\n第二行</ide_opened_file>',
    )
    const mark = segments[0]
    expect(mark?.kind === 'ide-open' && mark.file).toBeNull()
    expect(mark?.kind === 'ide-open' && mark.fallback).toBe('格式变了，这句话里没有路径 in the IDE. 另起一句。')
  })

  it('ide_selection 本机冒号收尾句式：brief 文件名+行号（起止相同只给单行号），展开区全文', () => {
    const text =
      '<ide_selection>The user selected the lines 25 to 25 from e:\\Workspace\\golang\\services\\hermes\\reencrypt.go:\n```go\nfunc main() {}\n```</ide_selection>'
    const segments = parseHarnessMarks(text)
    expect(segments[0]).toMatchObject({ kind: 'ide-select', brief: 'reencrypt.go:25' })
    expect(segments[0]?.kind === 'ide-select' && segments[0].originals).toEqual([text])
  })

  it('ide_selection 旧变体（in the IDE 句式）：brief 文件名+起止行', () => {
    const text =
      '<ide_selection>The user selected the lines 3 to 7 from src/components/chat.vue in the IDE. This may or may not be related to the current task.</ide_selection>'
    const segments = parseHarnessMarks(text)
    expect(segments[0]).toMatchObject({ kind: 'ide-select', brief: 'chat.vue:3-7' })
  })

  it('ide_selection 未保存文件（无扩展名）冒号收尾：brief 取文件名', () => {
    const segments = parseHarnessMarks(
      '<ide_selection>The user selected the lines 5 to 9 from c:\\Users\\me\\AppData\\Local\\Temp\\Untitled-1:\n选中的文本</ide_selection>',
    )
    expect(segments[0]).toMatchObject({ kind: 'ide-select', brief: 'Untitled-1:5-9' })
  })

  it('ide_selection 提不出简报：brief 为空交给组件层省略', () => {
    const segments = parseHarnessMarks('<ide_selection>里面是选中的代码，不是固定句式</ide_selection>')
    expect(segments[0]).toMatchObject({ kind: 'ide-select', brief: null })
  })

  it('command 三连合并一段：命令是 /cmd args，展开区三段原文', () => {
    const message = '<command-message>model</command-message>'
    const name = '<command-name>/model</command-name>'
    const args = '<command-args>opus</command-args>'
    const segments = parseHarnessMarks(`${message}\n${name}\n${args}`)
    expect(segments).toHaveLength(1)
    const mark = segments[0]
    expect(mark?.kind === 'run' && mark.command).toBe('/model opus')
    expect(mark?.kind === 'run' && mark.hasOutput).toBe(false)
    expect(mark?.kind === 'run' && mark.originals).toEqual([message, name, args])
  })

  it('bash-input + bash-stdout 相邻合并：命令是裸命令、带输出', () => {
    const segments = parseHarnessMarks('<bash-input>git status</bash-input>\n<bash-stdout>On main</bash-stdout>')
    expect(segments).toHaveLength(1)
    const mark = segments[0]
    expect(mark?.kind === 'run' && mark.command).toBe('git status')
    expect(mark?.kind === 'run' && mark.hasOutput).toBe(true)
    expect(mark?.kind === 'run' && mark.originals).toHaveLength(2)
  })

  it('bash-input + local-command-stdout（新版命令输出）同样合并', () => {
    const segments = parseHarnessMarks('<bash-input>npm test</bash-input>\n<local-command-stdout>all green</local-command-stdout>')
    const mark = segments[0]
    expect(mark?.kind === 'run' && mark.command).toBe('npm test')
    expect(mark?.kind === 'run' && mark.hasOutput).toBe(true)
  })

  it('local-command-stdout 单发（无相邻命令）：原料为空，组件层显示“命令输出”', () => {
    const segments = parseHarnessMarks('<local-command-stdout>some output</local-command-stdout>')
    const mark = segments[0]
    expect(mark?.kind === 'run' && mark.command).toBeNull()
    expect(mark?.kind === 'run' && mark.hasOutput).toBe(true)
  })

  it('system-reminder / task-notification / Caveat 行 / local-command-caveat 各自成注记段', () => {
    const reminder = parseHarnessMarks('<system-reminder>保持简短</system-reminder>')
    expect(reminder[0]).toMatchObject({ kind: 'notes', count: 1 })
    expect(reminder[0]?.kind === 'notes' && reminder[0].originals[0]).toContain('<system-reminder>保持简短</system-reminder>')

    const notification = parseHarnessMarks('<task-notification>后台任务完成了</task-notification>')
    expect(notification[0]).toMatchObject({ kind: 'notes', count: 1 })

    const caveat = parseHarnessMarks('Caveat: The messages below were generated by the user while running local commands. DO NOT respond.')
    expect(caveat[0]).toMatchObject({ kind: 'notes', count: 1 })
    expect(caveat[0]?.kind === 'notes' && caveat[0].originals[0]).toContain('Caveat: The messages below')

    // 标签形态的命令注记（审查中1）：与裸行 Caveat 同族。
    const caveatTag = parseHarnessMarks(
      '<local-command-caveat>The command below was run directly in Claude Code by the user with the --dangerously-skip-permissions flag.</local-command-caveat>',
    )
    expect(caveatTag[0]).toMatchObject({ kind: 'notes', count: 1 })
    expect(caveatTag[0]?.kind === 'notes' && caveatTag[0].originals[0]).toContain('local-command-caveat')
  })

  it('local-command-caveat 与相邻注记合并计数（审查中1）', () => {
    const segments = parseHarnessMarks(
      '<local-command-caveat>命令注记</local-command-caveat>\n<system-reminder>另一段</system-reminder>',
    )
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({ kind: 'notes', count: 2 })
  })
})

describe('chatHarnessMarks 的混合与相邻合并（票 76）', () => {
  it('正文 + 注记 + 正文：按原顺序分段，正文原样保留', () => {
    const segments = parseHarnessMarks('帮我看看这个报错\n<system-reminder>语气简短</system-reminder>\n再给个修法')
    expect(kindsOf(segments)).toEqual(['text', 'notes', 'text'])
    expect(segments[0]).toMatchObject({ kind: 'text', text: '帮我看看这个报错\n' })
    expect(segments[2]).toMatchObject({ kind: 'text', text: '\n再给个修法' })
  })

  it('命令三连与相邻输出合并成一段运行标注', () => {
    const segments = parseHarnessMarks(
      '<command-message>model</command-message>\n<command-name>/model</command-name>\n<command-args>opus</command-args>\n<local-command-stdout>switched</local-command-stdout>',
    )
    expect(segments).toHaveLength(1)
    const mark = segments[0]
    expect(mark?.kind === 'run' && mark.command).toBe('/model opus')
    expect(mark?.kind === 'run' && mark.hasOutput).toBe(true)
    expect(mark?.kind === 'run' && mark.originals).toHaveLength(4)
  })

  it('Caveat 行与相邻的命令合并前单独成注记段（物理顺序在先）', () => {
    const caveat = 'Caveat: The messages below were generated by the user while running local commands.'
    const segments = parseHarnessMarks(`${caveat}\n<command-name>/clear</command-name>`)
    expect(kindsOf(segments)).toEqual(['notes', 'run'])
    expect(segments[0]).toMatchObject({ kind: 'notes', count: 1 })
    expect(segments[1]).toMatchObject({ kind: 'run', command: '/clear' })
  })

  it('多段注记计数：相邻的 reminder/task/Caveat 并成一组', () => {
    const caveat = 'Caveat: The messages below were generated by the user.'
    const segments = parseHarnessMarks(
      `<system-reminder>第一条</system-reminder>\n<task-notification>第二条</task-notification>\n${caveat}\n<system-reminder>第三条</system-reminder>`,
    )
    expect(segments).toHaveLength(1)
    const mark = segments[0]
    expect(mark?.kind === 'notes' && mark.count).toBe(4)
    expect(mark?.kind === 'notes' && mark.originals).toHaveLength(4)
    expect(mark?.kind === 'notes' && mark.originals[2]).toBe(caveat)
  })

  it('不同家族不相 merge：命令与注记各成一段', () => {
    const segments = parseHarnessMarks('<command-name>/model</command-name>\n<system-reminder>提示</system-reminder>')
    expect(kindsOf(segments)).toEqual(['run', 'notes'])
  })

  it('输出之后又来的命令另起一段：前一条命令先落段，单行各自完整（审查轻2）', () => {
    const segments = parseHarnessMarks(
      '<bash-input>git status</bash-input>\n<bash-stdout>On main</bash-stdout>\n\n<command-name>/model</command-name>',
    )
    expect(kindsOf(segments)).toEqual(['run', 'run'])
    expect(segments[0]).toMatchObject({ kind: 'run', command: 'git status', hasOutput: true })
    expect(segments[1]).toMatchObject({ kind: 'run', command: '/model', hasOutput: false })
    expect(segments[0]?.kind === 'run' && segments[0].originals).toHaveLength(2)
    expect(segments[1]?.kind === 'run' && segments[1].originals).toHaveLength(1)
  })
})

describe('chatHarnessMarks 的边界（票 76）', () => {
  it('成对 ``` 围栏是整段不透明文本：里面的已知标签不提取、围栏不被拆断（审查中3）', () => {
    const text = '```\n<system-reminder>x</system-reminder>\n```'
    const segments = parseHarnessMarks(text)
    expect(kindsOf(segments)).toEqual(['text'])
    expect(segments[0]).toMatchObject({ kind: 'text', text })
  })

  it('围栏外的正文照常解析：围栏保持完整、围栏外标签仍收敛（审查中3）', () => {
    const text = '看看这段\n```\n<system-reminder>围栏里</system-reminder>\n```\n<system-reminder>围栏外</system-reminder>'
    const segments = parseHarnessMarks(text)
    expect(kindsOf(segments)).toEqual(['text', 'notes'])
    const prose = segments[0]
    expect(prose?.kind === 'text' && prose.text).toContain('```')
    expect(prose?.kind === 'text' && prose.text).toContain('围栏里')
    expect(prose?.kind === 'text' && prose.text).toContain('看看这段')
    expect(segments[1]).toMatchObject({ kind: 'notes', count: 1 })
  })

  it('未闭合围栏不透明到结尾（审查中3）', () => {
    const text = '<system-reminder>开头</system-reminder>\n```\n<system-reminder>围栏里</system-reminder>'
    const segments = parseHarnessMarks(text)
    expect(kindsOf(segments)).toEqual(['notes', 'text'])
    const tail = segments[1]
    expect(tail?.kind === 'text' && tail.text).toContain('```')
    expect(tail?.kind === 'text' && tail.text).toContain('围栏里')
  })

  it('残缺标签（无闭合）原样保留成正文段，不猜测', () => {
    const text = '<system-reminder>只写了半个标签，没有闭合'
    const segments = parseHarnessMarks(text)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({ kind: 'text', text })
  })

  it('未知标签原样保留成正文段', () => {
    const text = '<future_tag>不知道的家族</future_tag>'
    const segments = parseHarnessMarks(text)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({ kind: 'text', text })
  })

  it('孤立闭合标签原样保留', () => {
    const text = '说完了</system-reminder>'
    const segments = parseHarnessMarks(text)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({ kind: 'text', text })
  })

  it('空白段丢弃：标签之间的纯空白不产生正文段', () => {
    const segments = parseHarnessMarks('  \n\t  <system-reminder>第一条</system-reminder>\n\n  \n再看看')
    expect(kindsOf(segments)).toEqual(['notes', 'text'])
    expect(segments[1]).toMatchObject({ kind: 'text', text: '\n\n  \n再看看' })
  })

  it('纯标注消息（正文为空）也要成立：只有标注段，没有正文段', () => {
    const segments = parseHarnessMarks('<system-reminder>背景说明</system-reminder>\n<system-reminder>另一段</system-reminder>')
    expect(kindsOf(segments)).toEqual(['notes'])
    expect(segments[0]).toMatchObject({ kind: 'notes', count: 2 })
  })

  it('无标签的普通消息返回单个正文段（渲染与不解析一致）', () => {
    const segments = parseHarnessMarks('普通的一句话提问')
    expect(segments).toEqual([{ kind: 'text', text: '普通的一句话提问' }])
  })

  it('空文本返回空分段数组', () => {
    expect(parseHarnessMarks('')).toEqual([])
  })

  it('返回的是全新分段：两次解析结果等值但不共享任何引用（审查轻1）', () => {
    const text = '<system-reminder>x</system-reminder> 正文'
    const first = parseHarnessMarks(text)
    const second = parseHarnessMarks(text)
    expect(first).toEqual(second)
    expect(first[0]).not.toBe(second[0])
    const a = first[0]
    const b = second[0]
    expect(a?.kind === 'notes' && b?.kind === 'notes').toBe(true)
    if (a?.kind === 'notes' && b?.kind === 'notes') {
      expect(a.originals).not.toBe(b.originals)
    }
  })
})
