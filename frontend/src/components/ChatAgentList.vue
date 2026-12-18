<script setup lang="ts">
// 侧栏第一层：助手列表（票 55，spec 决策 65）。每台电脑一行平面行——
// 在线点 + 名称 + 第二行“N 个对话 · M 个进行中”（离线写“离线”）；选中
// 浅色底、按压深一档；触屏行高不低于 --row-touch。纯展示：数据与选中
// 由侧栏传入，点行上抛 select；没有助手时空态引导去接入码页（票 18
// 语义随迁）。
import { useI18n } from 'vue-i18n'
import type { AgentProxy } from '@/api/schema'
import ChatEmptyHint from '@/components/ChatEmptyHint.vue'
import { proxyDisplayName } from '@/components/agentPanelModel'

const props = defineProps<{
  proxies: readonly AgentProxy[]
  // counts 助手名下的已知远程对话数（按 agent_id 查）：列表首页现成的
  // token_name 字段对照助手名（chatSidebarModel.assistantSessionCount）。
  counts: Readonly<Record<string, number>>
  // activeCounts 助手名下活跃（运行中或等你确认）的对话数（审查④）：
  // “M 个进行中”与助手的 running_sessions 快照取大——快照是权威总数，
  // 首页分页可能只看到其中一部分。
  activeCounts: Readonly<Record<string, number>>
  selectedId: string
}>()

const emit = defineEmits<{ select: [id: string]; openAccess: [] }>()

const { t } = useI18n({ useScope: 'global' })

// countOf / activeCountOf 取一个助手的计数：键缺（还没算到）按 0。
function countOf(proxy: AgentProxy): number {
  return props.counts[proxy.agent_id] ?? 0
}

function activeCountOf(proxy: AgentProxy): number {
  return Math.max(props.activeCounts[proxy.agent_id] ?? 0, proxy.running_sessions ?? 0)
}
</script>

<template>
  <div class="chat-agent-list" data-testid="chat-agent-list">
    <!-- 无助手：空态即引导（票 18 语义随迁）——去电脑上启动，或去接入码页。 -->
    <ChatEmptyHint
      v-if="props.proxies.length === 0"
      :text="t('agentPanel.noAgentGuide')"
      data-testid="chat-agent-guide"
    >
      <van-button size="small" round plain type="primary" data-testid="chat-agent-guide-access" @click="emit('openAccess')">
        {{ t('agentPanel.goAccess') }}
      </van-button>
    </ChatEmptyHint>
    <button
      v-for="proxy in props.proxies"
      v-else
      :key="proxy.agent_id"
      type="button"
      class="chat-agent-list__row"
      :class="{ 'chat-agent-list__row--selected': proxy.agent_id === props.selectedId }"
      :data-agent-id="proxy.agent_id"
      data-testid="chat-agent-row"
      @click="emit('select', proxy.agent_id)"
    >
      <span
        class="chat-agent-list__dot"
        :class="{ 'chat-agent-list__dot--on': proxy.online === true }"
        :data-online="proxy.online === true ? 'true' : 'false'"
        data-testid="chat-agent-dot"
      ></span>
      <span class="chat-agent-list__main">
        <span class="chat-agent-list__name" data-testid="chat-agent-name">{{ proxyDisplayName(proxy) }}</span>
        <span class="chat-agent-list__meta" data-testid="chat-agent-meta">
          <template v-if="proxy.online === true">
            <span data-testid="chat-agent-count">{{ t('chatSidebar.agentMeta', { n: countOf(proxy), m: activeCountOf(proxy) }) }}</span>
          </template>
          <template v-else>
            <span data-testid="chat-agent-offline-row">{{ t('chatSidebar.agentOffline') }}</span>
          </template>
        </span>
      </span>
      <!-- 内联 SVG 右箭头（票 55：不引入图标库），安静的第三档灰。 -->
      <svg class="chat-agent-list__arrow" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M6 3.5 10.5 8 6 12.5" />
      </svg>
    </button>
  </div>
</template>

<style lang="scss" scoped>
// 助手列表（票 55）：去卡片改平面行——无描边无投影，选中浅色底，按压
// 深一档；行高触屏不低于 --row-touch（桌面 52px 更舒展）。
.chat-agent-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  // 与树同口径的容器查询：窄侧栏里行内标题优先。
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 2px;
  // 底部让位（票 55 修复）：最后一个助手能滚到手机标签栏上方。
  padding: var(--sp-2) var(--sp-2) calc(var(--tabbar-height) + var(--sp-3));

  // 可见的细滚动条（与消息流同口径）：助手多时能看出还能滚。
  scrollbar-width: thin;
  scrollbar-color: var(--border-strong) transparent;

  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  &::-webkit-scrollbar-track {
    background: transparent;
  }

  &::-webkit-scrollbar-thumb {
    border-radius: 999px;
    background: var(--border-strong);

    &:hover {
      background: var(--ink-3);
    }
  }

  &__row {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    width: 100%;
    min-height: max(var(--row-touch), 52px);
    padding: 9px var(--sp-2);
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    text-align: left;
    cursor: pointer;
    transition: background var(--dur) var(--ease);

    // 按压深一档（票 55：选中浅色底、按压深一档）。
    &:active {
      background: var(--accent-tint-strong);
    }

    &--selected,
    &--selected:active {
      background: var(--accent-tint);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: -2px;
    }
  }

  &__dot {
    flex: none;
    width: 8px;
    height: 8px;
    margin-top: 6px;
    border-radius: 50%;
    background: var(--ink-4);

    &--on {
      background: var(--success);
    }
  }

  &__main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  &__name {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 第二行（票 55）：“N 个对话 · M 个进行中”或“离线”——辅助文字不浅于
  // 第三档灰（可读性底线）。
  &__meta {
    font-size: var(--fs-12);
    color: var(--ink-3);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  &__arrow {
    flex: none;
    width: 14px;
    height: 14px;
    margin-top: 4px;
    color: var(--ink-3);
  }
}
</style>
