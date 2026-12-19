<script setup lang="ts">
// 图片气泡（票 56，ADR-0015）：content_type=image 的占位消息按占位里的
// 宽高先占位（比例固定，加载中不跳动），滚到可见才取预览图（骨架态），
// 取到后点开进全屏看图。占位状态——离线/图已不在/失败——各有一句白话，
// 离线不发无谓请求、恢复在线自动补图；取图与状态机在 useChatImage +
// api/images（blob 只在内存，卸载即释放）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AgentMessage } from '@/api/schema'
import { imagePlaceholderOf } from '@/api/images'
import { useChatImage } from '@/composables/useChatImage'

const props = withDefaults(
  defineProps<{
    sessionID: string
    message: AgentMessage
    // agentOnline 面板侧的在线判定（未知按在线处理）。
    agentOnline?: boolean
  }>(),
  { agentOnline: true },
)

// expand 带上已取到的预览 URL：全屏看图在原图取不到时用它垫底（票 56
// 审查），用户至少还能看预览。
const emit = defineEmits<{ expand: [previewUrl: string | null] }>()

const { t } = useI18n({ useScope: 'global' })

// placeholder 是占位元数据（宽高驱动占位比例）；解析不出按一般失败兜底
// ——正常路径里 ChatTimelineRow 已用 isImageMessage 分流，这里只防手滑。
const placeholder = computed(() => imagePlaceholderOf(props.message.text))

// agentOnline 用 ref 包一层给状态机（面板 prop 是响应式来源）。
const online = computed(() => props.agentOnline)

const { state, url, target, retry } = useChatImage({
  sessionID: props.sessionID,
  message: props.message,
  agentOnline: online,
})

// aspectStyle 占位比例：宽高都有才定比例（占位里 0 值按兜底最小高度）。
const aspectStyle = computed(() => {
  const p = placeholder.value
  if (p === null || p.w <= 0 || p.h <= 0) return undefined
  return { aspectRatio: `${p.w} / ${p.h}` }
})

const noteText = computed(() => {
  if (state.value === 'offline') return t('chatImage.offline')
  if (state.value === 'gone') return t('chatImage.gone')
  return t('chatImage.failed')
})
</script>

<template>
  <figure ref="target" class="chat-image" data-testid="chat-image-bubble" :data-state="state">
    <!-- 预览图就绪：点开进全屏看图（原图进入时才取）。 -->
    <button
      v-if="state === 'ready' && url !== null"
      type="button"
      class="chat-image__frame"
      :aria-label="t('chatImage.expand')"
      :title="t('chatImage.expand')"
      data-testid="chat-image-expand"
      @click="emit('expand', url)"
    >
      <img
        class="chat-image__img"
        :src="url"
        :alt="t('chatImage.alt')"
        :width="placeholder?.w ?? undefined"
        :height="placeholder?.h ?? undefined"
        data-testid="chat-image-preview"
      />
    </button>
    <!-- 占位框：骨架（加载中）或状态说明（离线/已不在/失败）。 -->
    <div v-else class="chat-image__frame chat-image__frame--placeholder" :style="aspectStyle">
      <div
        v-if="state === 'loading' || state === 'idle'"
        class="chat-image__skeleton"
        data-testid="chat-image-skeleton"
        role="status"
        :aria-label="t('chatImage.loading')"
      ></div>
      <div v-else class="chat-image__note" data-testid="chat-image-note" :data-state="state">
        <span class="chat-image__note-text">{{ noteText }}</span>
        <button type="button" class="chat-image__retry" data-testid="chat-image-retry" @click="retry()">
          {{ t('chatImage.retry') }}
        </button>
      </div>
    </div>
  </figure>
</template>

<style lang="scss" scoped>
// 图片气泡（票 56）：固定比例的框（占位宽高给出 aspect-ratio，宽高未知
// 时兜底最小高度），加载中是安静的骨架条；气泡宽度限在列内、手机优先。
.chat-image {
  min-width: 0;
  max-width: min(100%, 420px);
  margin: 0;
}

.chat-image__frame {
  display: block;
  width: 100%;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-2);
  overflow: hidden;
}

.chat-image__frame--placeholder {
  aspect-ratio: var(--chat-image-ratio, 4 / 3);
  min-height: 96px;
  display: flex;
  align-items: center;
  justify-content: center;
}

.chat-image__img {
  display: block;
  width: 100%;
  height: auto;
}

// 骨架（加载中）：与占位框同比例的浅色动画块。
.chat-image__skeleton {
  width: 100%;
  height: 100%;
  background: linear-gradient(100deg, var(--surface-2) 40%, var(--border) 50%, var(--surface-2) 60%);
  background-size: 200% 100%;
  animation: chat-image-shimmer 1.2s linear infinite;
}

@keyframes chat-image-shimmer {
  from {
    background-position: 200% 0;
  }
  to {
    background-position: -200% 0;
  }
}

// 占位状态（离线/已不在/失败）：一行淡色说明 + 次级重试钮。
.chat-image__note {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-1);
  padding: var(--sp-2) var(--sp-3);
  text-align: center;
}

.chat-image__note-text {
  font-size: var(--fs-12);
  color: var(--ink-3);
  overflow-wrap: anywhere;
}

.chat-image__retry {
  border: 1px solid var(--border);
  background: none;
  border-radius: var(--radius-sm);
  padding: 2px 10px;
  font-size: var(--fs-12);
  color: var(--ink-2);
  cursor: pointer;
  transition: border-color var(--dur) var(--ease), color var(--dur) var(--ease);

  &:hover {
    border-color: var(--border-strong);
    color: var(--ink-1);
  }

  &:focus-visible {
    outline: 2px solid var(--accent-ring);
    outline-offset: 2px;
  }
}
</style>
