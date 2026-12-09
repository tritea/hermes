// 提醒正文的 markdown 渲染（消毒优先）。
//
// WHY：Notice body 来自 hook/机器产出（Claude 的最后一轮回复），属于不可
// 信内容——绝不能把原文直接塞给模板的 HTML 绑定。这里固定两道工序、顺序
// 不可换：marked 先把 markdown 解析成 HTML，DOMPurify 再按白名单消毒
// （先消毒再解析挡不住 markdown 标记里藏的 HTML）。白名单里没有
// script/iframe/img 与事件属性，javascript: 等危险协议由 DOMPurify 默认
// URI 规则剥除；链接经 afterSanitizeAttributes 钩子统一加
// target="_blank" 与 rel="noopener noreferrer"。图片刻意不进白名单：
// 外链图片意味着向不可信域发请求（追踪像素/探测），markdown 图片只保留
// alt 文本即可读。
import { Marked } from 'marked'
import DOMPurify, { type Config } from 'dompurify'

// 独立 Marked 实例：不污染全局 marked 配置，别的模块将来要用默认行为也
// 不受影响。breaks: true——聊天式输出里单个换行也断行（与 GitHub 评论
// 一致）；gfm: true 是默认值，写明便于读。
const parser = new Marked({ gfm: true, breaks: true })

// 消毒白名单：ALLOWED_* 是整体替换式清单，写进来的标签/属性才活下来。
// 标签只放行 markdown 常见排版元素；属性只放行链接三件套（href/target/
// rel）与可选 title——事件属性（onclick 等）天然进不来。
const SANITIZE_CONFIG = {
  ALLOWED_TAGS: [
    'p',
    'br',
    'strong',
    'em',
    'del',
    's',
    'code',
    'pre',
    'ul',
    'ol',
    'li',
    'h1',
    'h2',
    'h3',
    'h4',
    'h5',
    'h6',
    'blockquote',
    'hr',
    'a',
    'table',
    'thead',
    'tbody',
    'tr',
    'th',
    'td',
  ],
  ALLOWED_ATTR: ['href', 'target', 'rel', 'title'],
} satisfies Config

// 链接加固（防反向 tabnabbing）：消毒后给所有锚点统一 _blank +
// noopener noreferrer。钩子是 DOMPurify 实例级全局，本模块是仓库里唯一
// 的消毒入口，模块加载时挂一次即可。
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName !== 'A') return
  node.setAttribute('target', '_blank')
  node.setAttribute('rel', 'noopener noreferrer')
})

// renderMarkdown 把不可信 markdown 渲染成可安全交给模板 HTML 绑定的
// 字符串（全站唯一许可的绑定点是提醒详情正文，受源码安全扫描约束）。
export function renderMarkdown(body: string): string {
  // async 恒为 false，parse 返回 string；万一将来配置漂移返回了 Promise，
  // 宁可不渲染也不把未知对象塞进 DOM。
  const html = parser.parse(body, { async: false })
  if (typeof html !== 'string') return ''
  // trim 掉 marked 输出末尾的换行，避免容器里多出空白文本节点。
  return DOMPurify.sanitize(html, SANITIZE_CONFIG).trim()
}
