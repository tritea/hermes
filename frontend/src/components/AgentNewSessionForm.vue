<script setup lang="ts">
// 新建远程会话的内联表单（remote-agent 票 05，spec 3.11）：选在线代理→
// 选白名单根目录→（票 12）可选子目录→首条消息。纯展示组件：选项与可用
// 性由调用方计算（票 17 起是 /sessions 页的底部弹层：代理与根按所在层级
// 预填，子目录列表按选中根拉取 /agent/dirs），这里只渲染与回传选择。
// 不用 <form> 提交语义：jsdom 不派发按钮触发的 submit 事件（测试点不
// 到），textarea 里回车本就是换行，直接走按钮 click。
import { useI18n } from 'vue-i18n'
import type { AgentDir, AgentProxy } from '@/api/schema'
import { proxyDisplayName } from '@/components/agentPanelModel'

const props = defineProps<{
  // agents 仅在线代理（契约：新建只能发给在线代理）；folders 是选中代
  // 理的白名单根（目录下拉选项）。
  agents: AgentProxy[]
  folders: string[]
  agentId: string
  folder: string
  // subdirs 是选中根目录下的直属子目录（票 12，GET /agent/dirs）；subdir
  // 是当前选中的完整路径，空串表示“根目录本身”（白名单根放行其子树）。
  subdirs: AgentDir[]
  subdir: string
  text: string
  // canCreate 代理/目录/首条消息三者齐了才可提交；creating 锁重复提交。
  canCreate: boolean
  creating: boolean
}>()

const emit = defineEmits<{
  'update:agentId': [agentId: string]
  'update:folder': [folder: string]
  'update:subdir': [subdir: string]
  'update:text': [text: string]
  submit: []
  cancel: []
}>()

const { t } = useI18n({ useScope: 'global' })

function onAgentChange(event: Event): void {
  emit('update:agentId', (event.target as HTMLSelectElement).value)
}

function onFolderChange(event: Event): void {
  emit('update:folder', (event.target as HTMLSelectElement).value)
}

function onSubdirChange(event: Event): void {
  emit('update:subdir', (event.target as HTMLSelectElement).value)
}
</script>

<template>
  <div class="agent-form">
    <label class="agent-form__label">{{ t('agentPanel.agentLabel') }}</label>
    <select class="agent-form__select" data-testid="agent-form-agent" :value="props.agentId" @change="onAgentChange">
      <option v-for="proxy in props.agents" :key="proxy.agent_id" :value="proxy.agent_id">
        {{ proxyDisplayName(proxy) }}
      </option>
    </select>
    <label class="agent-form__label">{{ t('agentPanel.folderLabel') }}</label>
    <select class="agent-form__select" data-testid="agent-form-folder" :value="props.folder" @change="onFolderChange">
      <option v-for="folder in props.folders" :key="folder" :value="folder">{{ folder }}</option>
    </select>
    <!-- 子目录两级选择（票 12）：选根后出现；首项空值是“根目录本身”，
         其余是代理回报的直属子目录（name 展示、path 是完整路径作 cwd）。 -->
    <template v-if="props.folder !== ''">
      <label class="agent-form__label">{{ t('agentPanel.subdirLabel') }}</label>
      <select
        class="agent-form__select"
        data-testid="agent-form-subdir"
        :value="props.subdir"
        @change="onSubdirChange"
      >
        <option value="">{{ t('agentPanel.subdirRoot') }}</option>
        <option v-for="dir in props.subdirs" :key="dir.path" :value="dir.path">{{ dir.name }}</option>
      </select>
    </template>
    <label class="agent-form__label">{{ t('agentPanel.firstMessage') }}</label>
    <textarea
      rows="3"
      class="agent-form__text"
      data-testid="agent-form-text"
      :placeholder="t('agentPanel.firstMessagePlaceholder')"
      :value="props.text"
      @input="emit('update:text', ($event.target as HTMLTextAreaElement).value)"
    />
    <p v-if="props.agents.length === 0" class="agent-form__hint">{{ t('agentPanel.noOnlineAgent') }}</p>
    <div class="agent-form__actions">
      <van-button
        type="primary"
        size="small"
        :disabled="!props.canCreate || props.creating"
        data-testid="agent-form-submit"
        @click="emit('submit')"
      >{{ t('agentPanel.create') }}</van-button>
      <van-button size="small" plain data-testid="agent-form-cancel" @click="emit('cancel')">
        {{ t('common.cancel') }}
      </van-button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
// 表单卡片：与面板里代理行卡片同族（surface + 细边 + 小圆角）。原生
// select/textarea（HistoryView 筛选的同一形态），够用且可测。
.agent-form {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  padding: var(--sp-3);
  margin-bottom: var(--sp-2);

  &__label {
    display: block;
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin-bottom: 4px;
  }

  &__select,
  &__text {
    width: 100%;
    font-size: var(--fs-13);
    color: var(--ink-1);
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 6px 8px;
    margin-bottom: var(--sp-2);
  }

  &__text {
    resize: vertical;
  }

  &__hint {
    font-size: var(--fs-12);
    color: var(--warning);
    margin: 0 0 var(--sp-2);
  }

  &__actions {
    display: flex;
    gap: var(--sp-2);
  }
}
</style>
