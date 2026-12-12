<script setup lang="ts">
// 可续开列表（remote-agent 票 05，spec 3.11 / ADR-0014）：代理对白名单
// 目录下本地 transcripts 的扫描结果。interactive=true 的条目是本地终端
// 交互会话——续开将 --fork-session 分叉出新会话 ID，行上带“将分叉”标记；
// 代理托管的会话原地续开，无标记。纯展示组件：数据与续开动作由
// AgentPanel 提供（选择代理/目录联动在那边）。
import { useI18n } from 'vue-i18n'
import type { ResumableSession } from '@/api/schema'
import { isForkResume } from '@/components/agentPanelModel'

const props = defineProps<{
  items: ResumableSession[]
  // resuming 有一次续开进行中时锁住所有行按钮，避免重复下发。
  resuming: boolean
}>()

const emit = defineEmits<{ resume: [item: ResumableSession] }>()

const { t } = useI18n({ useScope: 'global' })

// 行展示名：display_name 是后端扫 transcript 派生的展示名，缺键或空串
// （schema 缺省容错）回退会话 ID。
function rowName(item: ResumableSession): string {
  return item.display_name !== undefined && item.display_name !== '' ? item.display_name : item.session_id
}
</script>

<template>
  <div class="agent-resumable" data-testid="agent-resumable">
    <h3 class="agent-resumable__title">{{ t('agentPanel.resumable') }}</h3>
    <p v-if="props.items.length === 0" class="agent-resumable__empty" data-testid="agent-resumable-empty">
      {{ t('agentPanel.resumableEmpty') }}
    </p>
    <div v-for="item in props.items" :key="item.session_id" class="agent-resumable__row" data-testid="agent-resumable-item">
      <div class="agent-resumable__main">
        <div class="agent-resumable__head">
          <span class="agent-resumable__name">{{ rowName(item) }}</span>
          <span v-if="isForkResume(item)" class="agent-resumable__fork" data-testid="agent-resume-fork">
            {{ t('agentPanel.forkMark') }}
          </span>
        </div>
        <p v-if="item.summary !== ''" class="agent-resumable__summary">{{ item.summary }}</p>
        <!-- 归属子目录（票 13，spec 决策 18）：子树扫描后每条有自己的归属
             目录，行上直接标出来（完整路径在 title 提示）；缺键（旧服务端）
             不渲染。 -->
        <p
          v-if="item.folder !== undefined && item.folder !== ''"
          class="agent-resumable__folder"
          data-testid="agent-resume-folder"
          :title="item.folder"
        >{{ item.folder }}</p>
      </div>
      <van-button
        size="small"
        plain
        type="primary"
        :disabled="props.resuming"
        data-testid="agent-resume"
        @click="emit('resume', item)"
      >{{ t('agentPanel.resume') }}</van-button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.agent-resumable {
  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0 0 var(--sp-1);
  }

  &__empty {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: 0;
  }

  &__row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--sp-2) var(--sp-3);
    margin-bottom: var(--sp-2);
    box-shadow: var(--shadow-xs);
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 分叉标记（ADR-0014）：交互会话续开会分叉出新会话，与“子代理”标记
  // 同族的警示色小徽标。
  &__fork {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--warning);
    background: var(--warning-tint);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__summary {
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin: 2px 0 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 归属子目录（票 13）：比摘要更弱一档的路径行，窄行整行截断不换行。
  &__folder {
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
    margin: 2px 0 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}
</style>
