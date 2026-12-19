<script setup lang="ts">
// 过程组（票 55 相邻步骤 → 票 62 过程组，spec 决策 69）：一轮之内的过程
// 叙述与工具步骤收成一条默认收起的紧凑条——带叙述写“过程 · 执行了 3 步
// · Glob、Bash”，只有步骤保持“已执行 3 步 · Glob、Bash”；点开按原顺序
// 看每句叙述与每一步——叙述整句经 MarkdownBody 消毒渲染，步骤行照旧
// （调用行一行摘要；结果行默认再折叠、点击展开才进消毒通道，XSS 面不变）。
// 纯展示：分组在 chatToolGroups（纯函数），折叠状态由面板维护。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TimelineItem } from '@/components/chatTimeline'
import { isNarrationItem } from '@/components/chatToolGroups'
import { toolStepOfMessage } from '@/components/chatToolSteps'
import type { ToolStep } from '@/components/chatToolSteps'
import MarkdownBody from '@/components/MarkdownBody.vue'

const props = defineProps<{
  // items 组内的过程成员（工具步骤或过程叙述的 message 项，原顺序）。
  items: readonly TimelineItem[]
  // expanded 组条是否展开（面板按 key 记忆）。
  expanded: boolean
  // expandedResults 已展开的工具结果行（按 seq，组内结果行的二级折叠）。
  expandedResults: ReadonlySet<number>
}>()

const emit = defineEmits<{ toggle: []; toggleResult: [seq: number] }>()

const { t } = useI18n({ useScope: 'global' })

// stepOf 取某条步骤消息的步骤视图（组内恒非空，防御式收窄）。
function stepOf(item: TimelineItem): ToolStep | null {
  return item.kind === 'message' ? toolStepOfMessage(item.msg) : null
}

// stepCallOf / stepResultOf 是模板友好的收窄视图（判别联合在模板表达式里
// 无法跨插值收窄，沿用面板旧做法按 kind 拆开）。
function stepCallOf(item: TimelineItem): { toolName: string; rest: string } | null {
  const step = stepOf(item)
  return step?.kind === 'call' ? { toolName: step.toolName, rest: step.rest } : null
}

function stepResultOf(item: TimelineItem): { isError: boolean; rest: string } | null {
  const step = stepOf(item)
  return step?.kind === 'result' ? { isError: step.isError, rest: step.rest } : null
}

// isErrorOf 展开态结果行的警示标记（✗ 与摘要转红）。
function isErrorOf(item: TimelineItem): boolean {
  return stepResultOf(item)?.isError === true
}

// seqOf / textOf 模板友好的收窄（组内都是 message 项，防御式兜底）。
function seqOf(item: TimelineItem): number {
  return item.kind === 'message' ? item.msg.seq : 0
}

function textOf(item: TimelineItem): string {
  return item.kind === 'message' ? item.msg.text : ''
}

// narrationCount 组内过程叙述的条数（票 62）：决定摘要条文案与展开态的
// 提示行——0 表示只有步骤的旧形态。
const narrationCount = computed(() => props.items.filter((item) => isNarrationItem(item)).length)

// summary 摘要条的文案：只有步骤时保持票 55 的“已执行 N 步 · 工具名、
// 工具名”；带过程叙述的组换“过程 · 执行了 N 步 · 工具名”（票 62）。
// N 只数调用（审查⑤：一次调用 + 它的结果是一步）；连接符按语言取
//（审查⑭：中文顿号、英文逗号）。
const summary = computed(() => {
  const tools = props.items
    .map((item) => stepCallOf(item)?.toolName ?? '')
    .filter((name) => name !== '')
    .filter((name, index, all) => all.indexOf(name) === index)
  const calls = props.items.filter((item) => stepCallOf(item) !== null).length
  const key = narrationCount.value > 0 ? 'chatProcess.bar' : 'sessions.chatStepsSummary'
  return t(key, { n: calls, tools: tools.join(t('sessions.chatStepsSeparator')) })
})
</script>

<template>
  <div class="chat-steps">
    <button
      type="button"
      class="chat-steps__bar"
      :aria-expanded="props.expanded ? 'true' : 'false'"
      :title="props.expanded ? t('sessions.chatStepCollapse') : t('sessions.chatStepExpand')"
      data-testid="chat-tool-group"
      @click="emit('toggle')"
    >
      <!-- 内联 SVG 步骤图标（票 55：不引入图标库）。 -->
      <svg class="chat-steps__icon" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M4.2 5.2 6.9 8l-2.7 2.8M8.8 11.3h3.1" />
      </svg>
      <span class="chat-steps__text">{{ summary }}</span>
      <svg
        class="chat-steps__chev"
        :class="{ 'chat-steps__chev--open': props.expanded }"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="M3.5 6 8 10.5 12.5 6" />
      </svg>
    </button>

    <!-- 展开态：组内成员按原顺序渲染——过程叙述整句进消毒通道，步骤行
         照旧（调用行 / 可折叠的结果行）；带叙述时顶部给一句提示。 -->
    <template v-if="props.expanded">
      <div v-if="narrationCount > 0" class="chat-steps__hintline" data-testid="chat-process-hint">
        {{ t('chatProcess.expandedHint') }}
      </div>
      <template v-for="item in props.items" :key="seqOf(item)">
        <!-- 过程叙述行（票 62）：完整消息文本经 MarkdownBody（renderMarkdown
             消毒通道）渲染；只在组展开时出现——折叠态不进消毒通道，XSS 面
             不变。 -->
        <div v-if="isNarrationItem(item)" class="chat-steps__narration" data-testid="chat-process-narration">
          <MarkdownBody :text="textOf(item)" />
        </div>
        <div
          v-else-if="stepOf(item) !== null"
          class="chat-steps__item"
          :class="{ 'chat-steps__item--error': isErrorOf(item) }"
          :data-step-kind="stepOf(item)?.kind"
          data-testid="chat-tool-step"
        >
          <!-- 调用行：短工具名 + 参数摘要（一行，超长省略）。 -->
          <div v-if="stepCallOf(item) !== null" class="chat-steps__line">
            <span class="chat-steps__mark" aria-hidden="true">·</span>
            <span class="chat-steps__tool">{{ stepCallOf(item)?.toolName }}</span>
            <span class="chat-steps__args">{{ stepCallOf(item)?.rest }}</span>
          </div>
          <!-- 结果行：✓/✗ 标记 + 一行摘要；整行可点，展开/收起。 -->
          <button
            v-else
            type="button"
            class="chat-steps__line chat-steps__toggle"
            :aria-expanded="props.expandedResults.has(seqOf(item)) ? 'true' : 'false'"
            :title="props.expandedResults.has(seqOf(item)) ? t('sessions.chatStepCollapse') : t('sessions.chatStepExpand')"
            data-testid="chat-tool-result-toggle"
            @click="emit('toggleResult', seqOf(item))"
          >
            <span class="chat-steps__mark" aria-hidden="true">{{ stepResultOf(item)?.isError ? '✗' : '✓' }}</span>
            <span class="chat-steps__args">{{ stepResultOf(item)?.rest }}</span>
            <span class="chat-steps__hint">{{ props.expandedResults.has(seqOf(item)) ? t('sessions.chatStepCollapse') : t('sessions.chatStepExpand') }}</span>
          </button>
          <!-- 展开的原文：完整消息文本经 MarkdownBody（renderMarkdown 消毒
               通道），折叠态完全不渲染——XSS 面不变。 -->
          <MarkdownBody
            v-if="stepResultOf(item) !== null && props.expandedResults.has(seqOf(item))"
            class="chat-steps__body"
            :text="textOf(item)"
          />
        </div>
      </template>
    </template>
  </div>
</template>

<style lang="scss" scoped>
// 折叠条（票 55）：一行安静的描边小条，与正文气泡明显区分；150ms 过渡。
.chat-steps {
  align-self: flex-start;
  min-width: 0;
  max-width: 86%;
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);

  &__bar {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    gap: 7px;
    padding: 6px 11px;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface);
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

  &__icon {
    flex: none;
    width: 14px;
    height: 14px;
    color: var(--ink-3);
  }

  &__text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__chev {
    flex: none;
    width: 12px;
    height: 12px;
    // 可读性下限（审查⑬）：不浅于第三档灰。
    color: var(--ink-3);
    transition: transform var(--dur) var(--ease);

    &--open {
      transform: rotate(180deg);
    }
  }

  // 展开态的步骤行（票 11 的弱化语言原样保留）：小一号、等宽、淡色。
  &__item {
    min-width: 0;
    max-width: 100%;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }

  &__line {
    display: inline-flex;
    align-items: baseline;
    gap: var(--sp-1);
    min-width: 0;
    max-width: 100%;
    font-family: var(--font-mono);
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: left;
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  &__mark {
    flex: none;
    // 可读性下限（审查⑬）：✓/✗ 与步骤点不浅于第三档灰。
    color: var(--ink-3);
  }

  &__tool {
    flex: none;
    font-weight: 600;
    color: var(--ink-2);
  }

  &__args {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 结果行整行可点（展开/收起）：复位按钮默认样式后与调用行同观感。
  &__toggle {
    border: none;
    background: none;
    padding: 0;
    margin: 0;
    cursor: pointer;
    transition: color var(--dur) var(--ease);

    &:hover {
      color: var(--ink-2);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: 2px;
      border-radius: var(--radius-sm);
    }
  }

  &__hint {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  // 出错结果：✗ 与摘要转警示红（chatToolSteps 的 isError 判定）。
  &__item--error {
    .chat-steps__mark,
    .chat-steps__args {
      color: var(--danger);
    }
  }

  // 展开的原文块：无气泡底色的引用形态（左侧竖线 + 极浅底）。
  &__body {
    max-width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border-left: 2px solid var(--border-strong);
    border-radius: 0 var(--radius-md) var(--radius-md) 0;
    background: var(--surface-2);
    color: var(--ink-2);
    font-size: var(--fs-12);
  }

  // 过程叙述行（票 62）：比正文气泡小一号、淡一档的普通文本——它是这轮
  // 工作的旁白，不是回答；可读性下限同审查⑬（不浅于第三档灰）。
  &__narration {
    min-width: 0;
    max-width: 100%;
    color: var(--ink-2);
    font-size: var(--fs-12);
    line-height: 1.6;
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  // 展开后的提示（票 62）：一行淡色小字，说明组里是这轮工作的经过。
  &__hintline {
    font-size: var(--fs-12);
    color: var(--ink-3);
  }
}
</style>
