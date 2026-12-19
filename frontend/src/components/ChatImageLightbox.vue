<script setup lang="ts">
// 全屏看图（票 56，spec 决策 62）：点预览图进入，进入时才取原图并显示
// 进度（Content-Length 给百分数，缺失走不定长），取不到停在提示上、可
// 重试或退出。手势全部用指针事件实现（不加依赖）：下滑关闭、双击放大/
// 还原、放大后单指拖动、双指捏合缩放。Teleport 到 body 独立于对话滚动
// 容器；打开期间锁正文滚动，卸载恢复。取图与释放复用 useChatImage（卸载
// 即撤销 objectURL，blob 不进任何缓存）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AgentMessage } from '@/api/schema'
import { useChatImage } from '@/composables/useChatImage'

const props = withDefaults(
  defineProps<{
    sessionID: string
    message: AgentMessage
    agentOnline?: boolean
    // previewUrl 是图片气泡已取到的预览 blob URL（票 56 审查）：原图取不到
    // 时垫在下面，用户至少还能看预览；没有预览才只显示提示。
    previewUrl?: string | null
  }>(),
  { agentOnline: true, previewUrl: null },
)

const emit = defineEmits<{ close: [] }>()

const { t } = useI18n({ useScope: 'global' })

const online = computed(() => props.agentOnline)
const { state, url, progress, target: stage, retry } = useChatImage({
  sessionID: props.sessionID,
  message: props.message,
  agentOnline: online,
  variant: 'original',
})

// —— 缩放与位移（手势的响应式输出）——
const scale = ref(1)
const tx = ref(0)
const ty = ref(0)
// settled 为真时启用过渡（松手回弹/双击缩放有动画，跟手时关闭）。
const settled = ref(true)
// fading 随下滑距离变淡的背景不透明度（1 = 不变淡）。
const fading = ref(1)

const imageStyle = computed(() => ({ transform: `translate(${tx.value}px, ${ty.value}px) scale(${scale.value})` }))

// percent 是进度百分数：Content-Length 缺失时为 null（不定长形态）。
const percent = computed(() => {
  const p = progress.value
  if (p === null || p.total === null || p.total <= 0) return null
  return Math.min(100, Math.round((p.received / p.total) * 100))
})

// MIN/MAX_SCALE 是捏合与双击的缩放边界（手机看图的常见区间）。
const MIN_SCALE = 1
const MAX_SCALE = 5
const DOUBLE_TAP_SCALE = 2.5
// CLOSE_THRESHOLD 是下滑关闭的位移阈值（约屏高两成，390×844 下实测够用）。
const CLOSE_THRESHOLD = 120
const FADE_DISTANCE = 300

// —— 手势簿记（非响应式的过程状态，指针驱动）——
const pointers = new Map<number, { x: number; y: number }>()
let gesture: 'none' | 'drag' | 'pan' | 'pinch' = 'none'
let pinchStartDist = 0
let pinchStartScale = MIN_SCALE
// 捏合按两指中点算：记录起始中点、起始位移与舞台中心（transform-origin
// 是元素中心，缩放要围绕中心换算，图才不会从指下滑走）。
let pinchStartMid = { x: 0, y: 0 }
let pinchStartTx = 0
let pinchStartTy = 0
let stageOrigin = { x: 0, y: 0 }
let panStart = { x: 0, y: 0, tx: 0, ty: 0 }

function distanceOf(points: Iterable<{ x: number; y: number }>): number {
  const [a, b] = [...points]
  if (a === undefined || b === undefined) return 0
  return Math.hypot(a.x - b.x, a.y - b.y)
}

// midpointOf 取两指中点（只有一指时就是它自己，供余一指切 pan 时重设）。
function midpointOf(points: Iterable<{ x: number; y: number }>): { x: number; y: number } {
  const [a, b] = [...points]
  if (a === undefined) return { x: 0, y: 0 }
  if (b === undefined) return { x: a.x, y: a.y }
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }
}

// originOf 取舞台中心的页面坐标（jsdom 没有布局时退化为 0,0）。
function originOf(): { x: number; y: number } {
  const el = stage.value
  if (el === null || typeof el.getBoundingClientRect !== 'function') return { x: 0, y: 0 }
  const rect = el.getBoundingClientRect()
  return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

function onPointerDown(ev: PointerEvent): void {
  const id = ev.pointerId ?? 0
  pointers.set(id, { x: ev.clientX, y: ev.clientY })
  if (pointers.size === 1) {
    gesture = scale.value > MIN_SCALE ? 'pan' : 'drag'
    panStart = { x: ev.clientX, y: ev.clientY, tx: tx.value, ty: ty.value }
    settled.value = false
    // move/up 挂 window：指针滑出图片元素也不丢轨迹（不依赖
    // setPointerCapture，jsdom/老环境没有）。
    window.addEventListener('pointermove', onWindowMove)
    window.addEventListener('pointerup', onWindowUp)
    window.addEventListener('pointercancel', onWindowUp)
    return
  }
  if (pointers.size === 2) {
    gesture = 'pinch'
    pinchStartDist = distanceOf(pointers.values())
    pinchStartScale = scale.value
    pinchStartMid = midpointOf(pointers.values())
    pinchStartTx = tx.value
    pinchStartTy = ty.value
    stageOrigin = originOf()
  }
}

function onWindowMove(ev: PointerEvent): void {
  const id = ev.pointerId ?? 0
  if (!pointers.has(id)) return
  pointers.set(id, { x: ev.clientX, y: ev.clientY })
  if (gesture === 'pinch') {
    if (pinchStartDist <= 0) return
    const next = clamp((pinchStartScale * distanceOf(pointers.values())) / pinchStartDist, MIN_SCALE, MAX_SCALE)
    // 保持“起始中点下的图内点”不动：t = m' - (s/s0)·(m0' - t0)。
    const mid = midpointOf(pointers.values())
    const ratio = next / pinchStartScale
    tx.value = mid.x - stageOrigin.x - ratio * (pinchStartMid.x - stageOrigin.x - pinchStartTx)
    ty.value = mid.y - stageOrigin.y - ratio * (pinchStartMid.y - stageOrigin.y - pinchStartTy)
    scale.value = next
    return
  }
  const dx = ev.clientX - panStart.x
  const dy = ev.clientY - panStart.y
  if (gesture === 'pan') {
    tx.value = panStart.tx + dx
    ty.value = panStart.ty + dy
    return
  }
  // 未放大的单指拖动：只跟竖直方向，越滑背景越淡（下滑关闭的跟手反馈）。
  ty.value = Math.max(0, dy)
  fading.value = clamp(1 - ty.value / FADE_DISTANCE, 0, 1)
}

function onWindowUp(ev: PointerEvent): void {
  pointers.delete(ev.pointerId ?? 0)
  // 捏合中抬起一指：手势切成拖动并按剩余指位重设起点，缩放保持——否则
  // 下一动只剩一个点、距离算成 0，缩放会被钳回 1（票 56 审查）。
  if (gesture === 'pinch' && pointers.size === 1) {
    const [remaining] = [...pointers.values()]
    if (remaining !== undefined) {
      gesture = scale.value > MIN_SCALE ? 'pan' : 'drag'
      panStart = { x: remaining.x, y: remaining.y, tx: tx.value, ty: ty.value }
      settled.value = false
      return
    }
  }
  if (pointers.size > 0) return
  window.removeEventListener('pointermove', onWindowMove)
  window.removeEventListener('pointerup', onWindowUp)
  window.removeEventListener('pointercancel', onWindowUp)
  settled.value = true
  if (gesture === 'drag' && ty.value > CLOSE_THRESHOLD) {
    resetGesture()
    emit('close')
    return
  }
  if (gesture === 'drag') {
    ty.value = 0
    fading.value = 1
  }
  // 缩回 1 时把位移一并归位，避免残留半个屏幕外的偏移。
  if (scale.value <= MIN_SCALE + 0.001) {
    scale.value = MIN_SCALE
    tx.value = 0
    ty.value = 0
  }
  gesture = 'none'
}

function resetGesture(): void {
  pointers.clear()
  gesture = 'none'
  settled.value = true
  fading.value = 1
}

function onDoubleClick(ev: MouseEvent): void {
  // 双击在放大与还原间切换；放大时锚在双击点上（点哪看哪）。
  if (scale.value > MIN_SCALE) {
    scale.value = MIN_SCALE
    tx.value = 0
    ty.value = 0
    return
  }
  // transform-origin 在元素中心：平移按“双击点相对中心”的坐标换算，
  // 否则会整体偏 (1-倍率)×中心距，靠边双击把图甩出屏幕（票 56 审查）。
  const origin = originOf()
  const ratio = DOUBLE_TAP_SCALE / scale.value
  const mx = ev.clientX - origin.x
  const my = ev.clientY - origin.y
  tx.value = mx - ratio * (mx - tx.value)
  ty.value = my - ratio * (my - ty.value)
  scale.value = DOUBLE_TAP_SCALE
}

// Esc 关闭（桌面习惯）；键盘事件挂 document，卸载即摘。
function onDocumentKeydown(ev: KeyboardEvent): void {
  if (ev.key === 'Escape') emit('close')
}

onMounted(() => {
  document.addEventListener('keydown', onDocumentKeydown)
  // 打开期间锁正文滚动（overlay 自身不滚）。
  document.body.style.overflow = 'hidden'
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onDocumentKeydown)
  document.body.style.overflow = ''
  window.removeEventListener('pointermove', onWindowMove)
  window.removeEventListener('pointerup', onWindowUp)
  window.removeEventListener('pointercancel', onWindowUp)
})
</script>

<template>
  <Teleport to="body">
    <div class="chat-lightbox" data-testid="chat-image-lightbox" role="dialog" aria-modal="true" :aria-label="t('chatImage.expand')">
      <!-- 背景：随下滑变淡（跟手）。舞台铺满整层、在上方接手势，背景收
           不到点击，关闭走按钮 / Esc / 下滑三条路。 -->
      <div class="chat-lightbox__backdrop" :style="{ opacity: fading }" aria-hidden="true"></div>
      <!-- 舞台：手势与原图都在这层。 -->
      <div ref="stage" class="chat-lightbox__stage" data-testid="chat-image-stage" @pointerdown="onPointerDown" @dblclick="onDoubleClick">
        <!-- 预览垫底（票 56 审查）：原图还在取或取不到时，用户至少能看预览。 -->
        <img
          v-if="props.previewUrl !== null && props.previewUrl !== ''"
          class="chat-lightbox__img chat-lightbox__preview"
          :src="props.previewUrl"
          :alt="t('chatImage.alt')"
          data-testid="chat-image-preview-base"
          draggable="false"
        />
        <img
          v-if="state === 'ready' && url !== null"
          class="chat-lightbox__img"
          :class="{ 'chat-lightbox__img--settled': settled }"
          :style="imageStyle"
          :src="url"
          :alt="t('chatImage.alt')"
          data-testid="chat-image-original"
          draggable="false"
        />
        <!-- 原图进度：有 Content-Length 走百分数，缺失走不定长条。 -->
        <div
          v-if="state === 'loading' || state === 'idle'"
          class="chat-lightbox__loading"
          data-testid="chat-image-progress"
          :data-indeterminate="percent === null ? 'true' : 'false'"
        >
          <div class="chat-lightbox__bar" :style="percent === null ? undefined : { width: `${percent}%` }"></div>
          <span class="chat-lightbox__loading-text">{{ t('chatImage.originalLoading') }}</span>
        </div>
        <!-- 取不到：停在提示上，可重试（原图文案与气泡分开）。 -->
        <div v-else-if="state === 'offline' || state === 'gone' || state === 'error'" class="chat-lightbox__note" data-testid="chat-image-note">
          <span>{{ t('chatImage.originalFailed') }}</span>
          <button type="button" class="chat-lightbox__retry" data-testid="chat-image-retry" @click="retry()">
            {{ t('chatImage.retry') }}
          </button>
        </div>
      </div>
      <button type="button" class="chat-lightbox__close" :aria-label="t('chatImage.close')" data-testid="chat-image-close" @click="emit('close')">
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
          <path d="M4 4l8 8M12 4l-8 8" />
        </svg>
      </button>
    </div>
  </Teleport>
</template>

<style lang="scss" scoped>
// 全屏层（票 56）：深色底、居中原图；不做“保存到手机”，关闭靠按钮/Esc/
// 下滑三条路。
.chat-lightbox {
  position: fixed;
  inset: 0;
  z-index: 60;
}

.chat-lightbox__backdrop {
  position: absolute;
  inset: 0;
  background: rgb(0 0 0 / 92%);
}

.chat-lightbox__stage {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  touch-action: none;
}

.chat-lightbox__img {
  max-width: 100%;
  max-height: 100%;
  user-select: none;

  &--settled {
    transition: transform 180ms var(--ease);
  }
}

// 预览垫底：绝对定位居中，原图（或进度/提示）叠在它上面。
.chat-lightbox__preview {
  position: absolute;
  inset: 0;
  margin: auto;
  opacity: 0.85;
}

.chat-lightbox__loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  width: min(60%, 260px);
}

.chat-lightbox__bar {
  height: 3px;
  border-radius: 999px;
  background: rgb(255 255 255 / 85%);
  transition: width 150ms linear;

  @at-root [data-indeterminate='true'] & {
    width: 40%;
    animation: chat-lightbox-sweep 1.1s ease-in-out infinite;
  }
}

@keyframes chat-lightbox-sweep {
  from {
    transform: translateX(-120%);
  }
  to {
    transform: translateX(320%);
  }
}

.chat-lightbox__loading-text,
.chat-lightbox__note {
  color: rgb(255 255 255 / 75%);
  font-size: var(--fs-12);
}

.chat-lightbox__note {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-3);
}

.chat-lightbox__retry {
  border: 1px solid rgb(255 255 255 / 40%);
  background: none;
  border-radius: var(--radius-sm);
  padding: 4px 14px;
  font-size: var(--fs-12);
  color: rgb(255 255 255 / 90%);
  cursor: pointer;

  &:focus-visible {
    outline: 2px solid var(--accent-ring);
    outline-offset: 2px;
  }
}

.chat-lightbox__close {
  position: absolute;
  top: max(env(safe-area-inset-top), var(--sp-2));
  right: max(env(safe-area-inset-right), var(--sp-2));
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border: none;
  border-radius: 999px;
  background: rgb(255 255 255 / 12%);
  color: rgb(255 255 255 / 90%);
  cursor: pointer;

  svg {
    width: 16px;
    height: 16px;
  }

  &:focus-visible {
    outline: 2px solid var(--accent-ring);
    outline-offset: 2px;
  }
}
</style>
