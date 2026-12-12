<script setup lang="ts">
// 代理面板（remote-agent 票 05，spec 3.11）：会话列表页顶部的远程代理
// 卡片——在线状态、白名单目录、运行中会话数一眼可读；面板内完成“新建
// 远程会话”（选在线代理→选白名单目录→首条消息）与“可续开”列表（本地
// 交互会话分叉续开，ADR-0014；代理托管的会话原地续开）。
//
// 降级（票 13 推送开关的模式）：代理接口 404/失败/没有任何代理时整块
// 面板隐藏，不占版面也不报错——面板是增强入口，不能挡住会话列表本身。
// 代理在线状态暂不接实时事件（票外），随页面挂载拉一次 + 手动刷新按钮。
// 表单与可续开列表是纯展示子组件（AgentNewSessionForm/AgentResumableList），
// 选择与派生判定集中在本组件（agentPanelModel 纯函数，单测覆盖）。
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { createAgentSession, listAgentDirs, listAgentProxies, listResumableSessions, resumeAgentSession } from '@/api/endpoints'
import type { AgentDir, AgentProxy, ResumableSession } from '@/api/schema'
import {
  folderOptions,
  isForkResume,
  onlineAgents,
  pickDefaultAgent,
  pickFolder,
  proxyDisplayName,
  resumeTargetId,
} from '@/components/agentPanelModel'
import AgentNewSessionForm from '@/components/AgentNewSessionForm.vue'
import AgentResumableList from '@/components/AgentResumableList.vue'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

// proxies 为 null 表示代理接口不可用（404/失败），面板整体隐藏。
const proxies = ref<AgentProxy[] | null>(null)
const formVisible = ref(false)
const selectedAgentId = ref('')
const selectedFolder = ref('')
// 子目录两级选择（票 12，spec 决策 17）：selectedSubdir 是所选子目录的
// 完整路径，空串表示“根目录本身”；subdirs 是当前根下的直属子目录选项。
const selectedSubdir = ref('')
const subdirs = ref<AgentDir[]>([])
const messageText = ref('')
const creating = ref(false)
const resumable = ref<ResumableSession[]>([])
const resumingId = ref('')

// visible 拿到至少一条代理（存在 purpose=agent 的接入）才显示；空列表
// 与 null 同样隐藏——没有代理的面板只剩一个打不通的表单。
const visible = computed(() => proxies.value !== null && proxies.value.length > 0)

// online 新建表单的可选代理：仅在线（契约）；离线行只展示状态。
const online = computed(() => onlineAgents(proxies.value ?? []))

// formAgent 当前选中的在线代理；可续开列表与新建都跟着这个选择走。
const formAgent = computed(() => online.value.find((proxy) => proxy.agent_id === selectedAgentId.value))

// effectiveFolder 创建与可续开实际用的目录（票 12）：选了子目录就是子目
// 录完整路径，否则是根目录本身（白名单根放行其全部子树）。
const effectiveFolder = computed(() =>
  selectedSubdir.value !== '' ? selectedSubdir.value : selectedFolder.value,
)

// canCreate 三个前置齐了才能提交：在线代理、白名单目录、非空白首条消息。
const canCreate = computed(
  () => formAgent.value !== undefined && selectedFolder.value !== '' && messageText.value.trim() !== '',
)

// loadResumable 按当前选择（含子目录）拉可续开列表；选择不完整（无在线
// 代理）时不打接口，展示空态。
async function loadResumable(): Promise<void> {
  if (selectedAgentId.value === '' || effectiveFolder.value === '') {
    resumable.value = []
    return
  }
  try {
    resumable.value = await listResumableSessions(selectedAgentId.value, effectiveFolder.value)
  } catch (err) {
    // 失败不能冒充“没有可续开”，弹服务端消息让用户可重试。
    resumable.value = []
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// loadSubdirs 按当前根拉直属子目录（票 12，GET /agent/dirs）：表单打开且
// 选定了根才拉（表单收起时不花请求）。失败降级为空列表——根目录本身仍可
// 选可创建，子目录只是增强，不挡创建；错误 toast 让用户可见。
async function loadSubdirs(): Promise<void> {
  const agentId = selectedAgentId.value
  const root = selectedFolder.value
  if (!formVisible.value || agentId === '' || root === '') {
    subdirs.value = []
    return
  }
  try {
    const rows = await listAgentDirs(agentId, root)
    // 竞态防御：等待期间代理/根已换，旧响应丢弃。
    if (selectedAgentId.value !== agentId || selectedFolder.value !== root) return
    subdirs.value = rows
    if (selectedSubdir.value !== '' && !rows.some((dir) => dir.path === selectedSubdir.value)) {
      // 当前子目录已不在新根下：回“根目录本身”，可续开随之重拉。
      selectedSubdir.value = ''
      void loadResumable()
    }
  } catch (err) {
    if (selectedAgentId.value !== agentId || selectedFolder.value !== root) return
    subdirs.value = []
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// 表单打开、换代理或换根目录时重拉子目录（单点触发：loadSubdirs 自己对
// 表单收起/选择不全的情形空转）。
watch(
  () => [formVisible.value, selectedAgentId.value, selectedFolder.value] as const,
  () => {
    void loadSubdirs()
  },
)

// refresh 拉代理列表并校正选择：当前代理仍在线就保留（目录仍在白名单也
// 保留），否则落默认（第一个在线代理）；随后可续开按新选择重拉。
async function refresh(): Promise<void> {
  try {
    const rows = await listAgentProxies()
    proxies.value = rows ?? null
  } catch {
    // 代理接口不可用整块隐藏（WHY 见文件头），错误不弹——增强入口降级。
    proxies.value = null
    return
  }
  if (!online.value.some((proxy) => proxy.agent_id === selectedAgentId.value)) {
    selectedAgentId.value = pickDefaultAgent(online.value)
  }
  selectedFolder.value = pickFolder(formAgent.value, selectedFolder.value)
  await loadResumable()
}

// onAgentChange 换代理：目录按白名单保留/回退，子目录选择失效（新代理
// 的子树不同），可续开随之重拉。
function onAgentChange(agentId: string): void {
  selectedAgentId.value = agentId
  selectedFolder.value = pickFolder(formAgent.value, selectedFolder.value)
  selectedSubdir.value = ''
  void loadResumable()
}

function onFolderChange(folder: string): void {
  selectedFolder.value = folder
  // 换根目录：子目录选择回“根目录本身”（空值），子目录选项由 watch 重拉。
  selectedSubdir.value = ''
  void loadResumable()
}

// onSubdirChange 选/回子目录：可续开列表按所选目录重拉（每个 cwd 有自己
// 的编码目录，票 12）。
function onSubdirChange(subdir: string): void {
  selectedSubdir.value = subdir
  void loadResumable()
}

// create 开新会话：folder 是所选目录（子目录或根目录本身，票 12）；服务
// 端经代理通道下发 session.start（cwd 在白名单子树内由两侧同一判定校验）；
// 成功即跳新会话的对话工作台（票 08 的 /chat/:id，独立视图 + 左侧列表可
// 切换），失败 toast 服务端消息（409 代理离线 / 白名单不符等契约错误都
// 带可读 message）。
async function create(): Promise<void> {
  if (!canCreate.value || creating.value) return
  creating.value = true
  try {
    const created = await createAgentSession({
      agent_id: selectedAgentId.value,
      folder: effectiveFolder.value,
      text: messageText.value.trim(),
    })
    router.push(`/chat/${resumeTargetId(created.claude_session_id, '')}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.createFailed'))
  } finally {
    creating.value = false
  }
}

// resume 续开：fork 按 interactive 判定（ADR-0014），跳返回会话（分叉后
// 是新 ID）的对话工作台；进行中的一次续开锁住其它按钮，避免重复下发。
async function resume(item: ResumableSession): Promise<void> {
  if (resumingId.value !== '') return
  resumingId.value = item.session_id
  try {
    const created = await resumeAgentSession(selectedAgentId.value, item.session_id, isForkResume(item))
    router.push(`/chat/${resumeTargetId(created.claude_session_id, item.session_id)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    resumingId.value = ''
  }
}

onMounted(() => {
  void refresh()
})
</script>

<template>
  <section v-if="visible" class="agent-panel" data-testid="agent-panel">
    <header class="agent-panel__head">
      <h2 class="agent-panel__title">{{ t('agentPanel.title') }}</h2>
      <van-button size="small" plain class="agent-panel__refresh" data-testid="agent-refresh" @click="refresh">
        {{ t('common.refresh') }}
      </van-button>
    </header>

    <div v-for="proxy in proxies" :key="proxy.agent_id" class="agent-panel__proxy" data-testid="agent-proxy-row">
      <div class="agent-panel__proxy-head">
        <span class="agent-panel__proxy-name">{{ proxyDisplayName(proxy) }}</span>
        <span
          class="agent-panel__state"
          :class="proxy.online === true ? 'agent-panel__state--online' : 'agent-panel__state--offline'"
          data-testid="agent-proxy-state"
        >{{ proxy.online === true ? t('agentPanel.online') : t('agentPanel.offline') }}</span>
        <span class="agent-panel__running tabular" data-testid="agent-proxy-sessions">
          {{ t('agentPanel.runningSessions', { n: proxy.running_sessions ?? 0 }) }}
        </span>
      </div>
      <div v-if="folderOptions(proxy).length > 0" class="agent-panel__folders" data-testid="agent-proxy-folders">
        <span v-for="folder in folderOptions(proxy)" :key="folder" class="agent-panel__folder tabular">{{ folder }}</span>
      </div>
    </div>

    <van-button
      block
      plain
      type="primary"
      class="agent-panel__new"
      data-testid="agent-new-session"
      @click="formVisible = !formVisible"
    >{{ t('agentPanel.newSession') }}</van-button>

    <AgentNewSessionForm
      v-if="formVisible"
      :agents="online"
      :folders="folderOptions(formAgent)"
      :agent-id="selectedAgentId"
      :folder="selectedFolder"
      :subdirs="subdirs"
      :subdir="selectedSubdir"
      :text="messageText"
      :can-create="canCreate"
      :creating="creating"
      @update:agent-id="onAgentChange"
      @update:folder="onFolderChange"
      @update:subdir="onSubdirChange"
      @update:text="messageText = $event"
      @submit="create"
      @cancel="formVisible = false"
    />

    <AgentResumableList :items="resumable" :resuming="resumingId !== ''" @resume="resume" />
  </section>
</template>

<style lang="scss" scoped>
.agent-panel {
  padding: var(--sp-3) var(--sp-4) 0;
  max-width: var(--col-max);
  margin: 0 auto;
  width: 100%;

  &__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: var(--sp-2);
  }

  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0;
  }

  &__proxy {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--sp-2) var(--sp-3);
    margin-bottom: var(--sp-2);
    box-shadow: var(--shadow-xs);
  }

  &__proxy-head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__proxy-name {
    font-weight: 600;
    color: var(--ink-1);
  }

  // 在线/离线徽标：在线用强调色，离线灰。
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

  &__running {
    flex-shrink: 0;
    margin-left: auto;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__folders {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-2);
    margin-top: var(--sp-1);
  }

  &__folder {
    font-size: var(--fs-11);
    color: var(--ink-3);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__new {
    margin-bottom: var(--sp-2);
  }
}
</style>
