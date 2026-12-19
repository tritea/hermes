// 实时图片的取图逻辑（票 56，ADR-0015，spec 决策 60–62）：占位 JSON 的
// 解析与本地校验、按消息 id（缺失时按 seq 兜底定位）取图。单独成文件是
// 因为取图与既有 endpoints.ts 分属两张并行票（当时 60 在改，本票不碰）——
// 取图需要的类型、schema 与调用都收在这里；二进制通道的鉴权与续期在
// client.fetchBlob（同一份实现，requestBlob 共用）。
//
// 字节通道的约定（ADR-0015）：取到的图只在网页内存里（blob），响应带
// no-store，不进浏览器磁盘缓存与 PWA 缓存；离开对话即随组件卸载释放。
import { z } from 'zod'
import { ApiError, fetchBlob, request } from '@/api/client'
import type { AgentMessage } from '@/api/schema'

// ImagePlaceholder 是 content_type=image 消息里的占位视图（plan §2.1）：
// 只有定位材料（记录文件键、行 uuid、行内序号）与元数据，不含任何像素。
export interface ImagePlaceholder {
  v: number
  sid: string
  line: string
  n: number
  w: number
  h: number
  bytes: number
  type: string
  sha256: string
}

// SessionImageVariant 是取图的两个变体（api.md 第 8 节）：preview 是电脑
// 上现缩的长边 ≤1600 预览，original 是记录里的原字节。
export type SessionImageVariant = 'preview' | 'original'

// ImageProgress 是流式取图的进度（received/total，total 缺失为 null）。
export interface ImageProgress {
  received: number
  total: number | null
}

// 占位结构的 schema（封闭字段；服务端按同一契约严格解析，网页侧宽松收——
// 形态不对按“不是图片占位”降级成占位卡，不打挂消息流）。
const imagePlaceholderSchema = z.object({
  v: z.number(),
  sid: z.string(),
  line: z.string(),
  n: z.number(),
  w: z.number(),
  h: z.number(),
  bytes: z.number(),
  type: z.string(),
  sha256: z.string(),
})

// sid 与 sha256 的形态来自代理侧契约（agent/imageinfo.go 的
// validTranscriptKey 与 sha256 的 64 位小写 hex；line 是 36 位 uuid）：
// 本地再验一遍，防穿越材料连请求都不发。
const SID_RE = /^[A-Za-z0-9-]{1,64}$/
const SHA256_RE = /^[0-9a-f]{64}$/
const LINE_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

// imagePlaceholderOf 解析一条图片占位消息的 text：结构、版本（只认 v=1，
// 服务端加字段必须升版）或定位材料形态不对都返回 null——调用方按旧的
// “暂不支持”分支降级，绝不渲染半理解的占位。
export function imagePlaceholderOf(text: string): ImagePlaceholder | null {
  let raw: unknown
  try {
    raw = JSON.parse(text) as unknown
  } catch {
    return null
  }
  const parsed = imagePlaceholderSchema.safeParse(raw)
  if (!parsed.success) return null
  const p = parsed.data
  if (p.v !== 1) return null
  if (!SID_RE.test(p.sid) || !LINE_RE.test(p.line) || !SHA256_RE.test(p.sha256)) return null
  if (p.n < 0 || p.w < 0 || p.h < 0 || p.bytes < 0) return null
  return p
}

// isImageMessage 一条消息是不是可取图的占位：content_type=image 且占位
// 可解析。版本不对的占位走旧占位卡分支（schema.ts 头注的同一降级约定）。
export function isImageMessage(msg: Pick<AgentMessage, 'content_type' | 'text'>): boolean {
  return msg.content_type === 'image' && imagePlaceholderOf(msg.text) !== null
}

// 定位那一页的 schema：只需要 id 与 seq（api.md 第 6 节的回应键）。
const messageIDPageSchema = z.object({
  messages: z.array(z.object({ id: z.string(), seq: z.number(), content_type: z.string() })),
  has_more: z.boolean(),
})

// resolveImageMessageID 把消息 seq 换成消息 ID（取图路径按 message_id 定
// 位）。服务端的消息回应本来就带 id（agentMessageSchema 已收），只有旧
// 服务端缺 id 键的消息才走到这里——after=seq-1&limit=1 恰好命中这一条
// （seq 在每个会话里从 1 连续递增），兜底请求只在真缺 id 时发生。
async function resolveImageMessageID(sessionID: string, seq: number): Promise<string> {
  const after = seq - 1
  if (after < 0) throw new ApiError(404, 'not_found', '图片不在消息记录里')
  const page = await request({
    method: 'GET',
    path: `/sessions/${sessionID}/messages?after=${after}&limit=1`,
    schema: messageIDPageSchema,
  }).then((r) => r.data)
  const hit = page.messages[0]
  if (hit === undefined || hit.seq !== seq) {
    throw new ApiError(404, 'not_found', '图片不在消息记录里')
  }
  return hit.id
}

// MAX_IMAGE_BYTES 是网页侧的防御上限（服务端原图上限 25MiB，略放宽挡
// 异常响应）：超限中止读取，不把无界字节读进内存。
const MAX_IMAGE_BYTES = 32 * 1024 * 1024

// IMAGE_CONTENT_TYPES 是网页侧可渲染的媒体类型白名单（与服务端
// session_image.go 的白名单同口径，不含 svg）：只看 Content-Type 会把
// 缺失类型与服务端兜底回的 octet-stream 放进来——不在名单里一律拒收。
const IMAGE_CONTENT_TYPES = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  'image/avif',
  'image/bmp',
])

// fetchChatImage 取一张实时图片：优先用消息自带的 id（服务端回应本来就
// 带），缺失（旧服务端）才按 seq 兜底定位一次；之后按变体取字节。进度
// 由 client.fetchBlob 的流式读取上报（全屏看图的原图进度条用）。
export async function fetchChatImage(
  sessionID: string,
  message: Pick<AgentMessage, 'id' | 'seq'>,
  variant: SessionImageVariant,
  onProgress?: (p: ImageProgress) => void,
): Promise<Blob> {
  const messageID =
    message.id !== undefined && message.id !== ''
      ? message.id
      : await resolveImageMessageID(sessionID, message.seq)
  const blob = await fetchBlob(`/sessions/${sessionID}/messages/${messageID}/image?variant=${variant}`, {
    accept: 'image/*',
    onProgress,
    maxBytes: MAX_IMAGE_BYTES,
  })
  // 媒体类型走白名单（票 56 审查）：svg、octet-stream 与缺失类型都不能
  // 进图片渲染通道。服务端已清洗过一遍，这里是网页侧的双保险。
  if (!IMAGE_CONTENT_TYPES.has(blob.type.toLowerCase())) {
    throw new ApiError(0, 'unsupported_media_type', '这类图片不能显示')
  }
  return blob
}
