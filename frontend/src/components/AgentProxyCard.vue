<script setup lang="ts">
// L1 代理卡片（remote-agent 票 17，spec 决策 26）：/sessions 钻取式入口的
// 第一级。一张卡 = 一个代理：代理名（display 回退 agent_id）、在线/离线
// 徽标、运行中数（票 16 口径：服务端只数 running）、白名单根数与根目录
// 末段预览（最多 3 个 + 溢出 +N，完整路径挂 title）。在线卡可点进 L2（白
// 名单根目录列表）；离线卡禁用——新建/续开都发不进离线代理，如实不给点。
// 纯展示组件：数据由 SessionsView 提供，点击只上报 open 事件。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AgentProxy } from '@/api/schema'
import { folderOptions, proxyDisplayName } from '@/components/agentPanelModel'
import { groupLabel } from '@/components/chatWorkspaceModel'

// previewLimit 根目录预览的上限：再多会挤破卡片，溢出的折叠成 +N（完整
// 清单在 L2 里看）。
const previewLimit = 3

const props = defineProps<{ proxy: AgentProxy }>()

const emit = defineEmits<{ open: [] }>()

const { t } = useI18n({ useScope: 'global' })

// online 缺 online 键（旧服务端缺省）按离线处理，与 agentPanelModel 同一口径。
const online = computed(() => props.proxy.online === true)

// paused 是远程助手在本机急停（票 27）：卡片显示“已暂停”，对应对话禁用
// 发送；缺键按未暂停处理——离线条目带最后上报值照常展示（票 36），只有
// 旧服务端缺这个键。
const paused = computed(() => props.proxy.paused === true)

// folders 白名单根的去重副本（脏数据防御，folderOptions 同款）。
const folders = computed(() => folderOptions(props.proxy))

// preview 预览末段的前 3 个根：取值一次拼好，模板只渲染。
const preview = computed(() => folders.value.slice(0, previewLimit).map((folder) => ({ path: folder, label: groupLabel(folder) })))

// overflow 第 4 个起的根数量（无溢出为 0，不渲染）。
const overflow = computed(() => Math.max(0, folders.value.length - previewLimit))
</script>

<template>
  <!-- 卡片根元素用 button：在线卡整卡可点进 L2；离线卡 disabled 原生禁用
       （不可聚焦、不发点击），比“点了报错”诚实。 -->
  <button
    type="button"
    class="proxy-card"
    :class="{ 'proxy-card--offline': !online }"
    :disabled="!online"
    data-testid="agent-proxy-row"
    @click="emit('open')"
  >
    <span class="proxy-card__head">
      <span class="proxy-card__name" data-testid="proxy-card-name">{{ proxyDisplayName(props.proxy) }}</span>
      <span
        class="proxy-card__state"
        :class="online ? 'proxy-card__state--online' : 'proxy-card__state--offline'"
        data-testid="agent-proxy-state"
      >{{ online ? t('agentPanel.online') : t('agentPanel.offline') }}</span>
      <span v-if="paused" class="proxy-card__paused" data-testid="agent-proxy-paused">
        {{ t('agentPanel.paused') }}
      </span>
      <span class="proxy-card__running tabular" data-testid="agent-proxy-sessions">
        {{ t('agentPanel.runningSessions', { n: props.proxy.running_sessions ?? 0 }) }}
      </span>
    </span>
    <span class="proxy-card__meta">
      <span class="proxy-card__count tabular" data-testid="proxy-card-folder-count">
        {{ t('agentPanel.folderCount', { n: folders.length }) }}
      </span>
      <!-- 根目录预览：末段 + title 完整路径（票 16 的目录语言）；缺 folders
           键（旧服务端）整块不渲染。 -->
      <span v-if="preview.length > 0" class="proxy-card__folders" data-testid="agent-proxy-folders">
        <span v-for="folder in preview" :key="folder.path" class="proxy-card__folder tabular" :title="folder.path">
          {{ folder.label }}
        </span>
        <span v-if="overflow > 0" class="proxy-card__more tabular" data-testid="proxy-card-more">+{{ overflow }}</span>
      </span>
    </span>
  </button>
</template>

<style lang="scss" scoped>
// 卡片：与代理面板旧卡片、分组列表行同族（surface + 细边 + 小圆角），
// 离线整卡弱化但保留信息可读。
.proxy-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
  width: 100%;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  box-shadow: var(--shadow-xs);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--dur) var(--ease);

  &:hover {
    border-color: var(--accent);
  }

  &--offline,
  &--offline:hover {
    cursor: not-allowed;
    border-color: var(--border);
    opacity: 0.6;
  }

  &__head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 在线/离线徽标：与旧代理面板同一族（在线强调色、离线灰）。
  &__state {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    border-radius: 6px;
    padding: 1px 7px;

    &--online {
      background: var(--accent-tint);
      color: var(--accent-strong);
    }

    &--offline {
      background: var(--surface-2);
      color: var(--ink-4);
    }
  }

  // 已暂停（票 27）：警示色小徽标，与在线状态并列。
  &__paused {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    border-radius: 6px;
    padding: 1px 7px;
    background: var(--warning-tint);
    color: var(--warning);
  }

  &__running {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__meta {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__count {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__folders {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-1);
    min-width: 0;
    overflow: hidden;
  }

  &__folder {
    font-size: var(--fs-11);
    color: var(--ink-3);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__more {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }
}
</style>
