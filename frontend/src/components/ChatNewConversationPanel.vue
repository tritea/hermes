<script setup lang="ts">
// 新对话面板（remote-agent 票 45，spec 决策 51）：选助手（多个时）→ 选
// 文件夹（允许的根逐层展开；子目录分页取 GET /agent/dirs）→ 第一条消息 →
// 创建并进入对话。沿用既有能力：签名判定（要求签名而未配对时禁用并提示
// 去配对/用 HTTPS）、服务端错误消息 toast、创建后跳新对话。
// 契约限制（票 43）：子目录列举只接受白名单根，所以“逐层”实际是一层
// （根 → 直属子目录）——代理侧不会再往下列，这里不假装能继续展开。
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { AGENT_PAGE_LIMIT, createAgentSession, listAgentDirs } from '@/api/endpoints'
import type { AgentDir, AgentProxy } from '@/api/schema'
import { folderOptions, proxyDisplayName, resumeTargetId } from '@/components/agentPanelModel'
import {
  browserStorage,
  readChatModelMemory,
  writeChatModelMemory,
} from '@/components/chatModelMemory'
import {
  effortOptions,
  initialChoice,
  modelOptionLabel,
  modelOptions,
  offersModelCreation,
} from '@/components/chatModelModel'
import { groupLabel } from '@/components/chatWorkspaceModel'
import { modelForWire, startPayload } from '@/security/commandPayload'
import { commandAuth, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_START } from '@/security/signing'

const props = defineProps<{
  open: boolean
  // agents 仅在线助手（契约：新对话只能发给在线助手）。
  agents: AgentProxy[]
}>()

const emit = defineEmits<{ close: []; created: [id: string] }>()

const { t } = useI18n({ useScope: 'global' })

const agentId = ref('')
// root 当前展开的根（dirs 是按它取的）；folder 是最终用来建会话的目录
// （根本身或某个子目录的完整路径）。
const root = ref('')
const folder = ref('')
const dirs = ref<AgentDir[]>([])
const dirsTotal = ref(0)
const dirsLoading = ref(false)
const text = ref('')
const creating = ref(false)
const signing = ref<ProxySigningState>(UNSIGNED_STATE)
// 票 58：模型与推理强度的当前选择（助手没有清单时两个下拉不渲染，取值
// 恒为空串，请求体因此不带新字段——与旧行为同字节）。
const model = ref('')
const effort = ref('')

const agent = computed(() => props.agents.find((item) => item.agent_id === agentId.value))
const roots = computed(() => folderOptions(agent.value))
const canCreate = computed(
  () => agent.value !== undefined && folder.value !== '' && text.value.trim() !== '' && !signing.value.blocked,
)
const hasMoreDirs = computed(() => dirs.value.length < dirsTotal.value)
// showModelChoices：模型与推理强度都非空才渲染（计划 §4.1）；老远程助手
// 没有清单 → 不渲染，面板与今天完全一致。
const showModelChoices = computed(() => offersModelCreation(agent.value))

// applyChoice 解析当前助手的初值：本机记忆 → 助手缺省 → “默认”。
function applyChoice(proxy: AgentProxy | undefined): void {
  const remembered = readChatModelMemory(browserStorage(), proxy?.agent_id ?? '')
  const choice = initialChoice(proxy, remembered)
  model.value = choice.model
  effort.value = choice.effort
}

// refreshSigning 拿当前助手的签名要求（未配对 + 要求 all → 禁用并提示）。
async function refreshSigning(): Promise<void> {
  signing.value = await proxySigningStateOf(agent.value)
}

// reset 打开面板时回到起点：第一个在线助手、它的第一个文件夹、空消息。
function reset(): void {
  agentId.value = props.agents[0]?.agent_id ?? ''
  root.value = folderOptions(agent.value)[0] ?? ''
  folder.value = root.value
  dirs.value = []
  dirsTotal.value = 0
  text.value = ''
  applyChoice(agent.value)
  void refreshSigning()
}

watch(
  () => props.open,
  (open) => {
    if (open) reset()
  },
  { immediate: true },
)

watch(agent, () => {
  void refreshSigning()
})

// onAgentChange 换助手：文件夹回到新助手第一个根，子目录清空。原生 select
// 的 change 事件（与既有表单同一形态）。
function onAgentChange(event: Event): void {
  agentId.value = (event.target as HTMLSelectElement).value
  root.value = folderOptions(agent.value)[0] ?? ''
  folder.value = root.value
  dirs.value = []
  dirsTotal.value = 0
  applyChoice(agent.value)
}

// onModelChange/onEffortChange：原生 select 的 change 事件（与既有一致）。
function onModelChange(event: Event): void {
  model.value = (event.target as HTMLSelectElement).value
}

function onEffortChange(event: Event): void {
  effort.value = (event.target as HTMLSelectElement).value
}

// loadDirs 按（助手, 根）取一页直属子目录（offset=0 覆盖，否则追加）。
// 竞态防御：等待期间助手或根已换，旧响应丢弃。
async function loadDirs(path: string, offset: number): Promise<void> {
  const forAgent = agentId.value
  if (forAgent === '' || path === '') return
  dirsLoading.value = true
  try {
    const page = await listAgentDirs(forAgent, path, { offset, limit: AGENT_PAGE_LIMIT })
    if (agentId.value !== forAgent || root.value !== path) return
    dirs.value = offset === 0 ? page.items : [...dirs.value, ...page.items]
    dirsTotal.value = page.total
  } catch (err) {
    if (agentId.value !== forAgent || root.value !== path) return
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    dirsLoading.value = false
  }
}

// chooseRoot 选根并展开：根本身立即可用，子目录列表异步补上。
function chooseRoot(path: string): void {
  root.value = path
  folder.value = path
  dirs.value = []
  dirsTotal.value = 0
  void loadDirs(path, 0)
}

// chooseDir 选子目录：建会话的目录换成子目录完整路径（根放行其子树）。
function chooseDir(dir: AgentDir): void {
  folder.value = dir.path
}

// loadMoreDirs 子目录分页：按已取条数推进。
function loadMoreDirs(): void {
  void loadDirs(root.value, dirs.value.length)
}

// create 建会话：签名（已配对时）→ POST /agent/sessions → 上抛新行 ID 由
// 侧栏导航；失败 toast 服务端消息（离线/目录不符等契约错误都带可读文案）。
async function create(): Promise<void> {
  if (!canCreate.value || creating.value) return
  creating.value = true
  try {
    const value = text.value.trim()
    // 记忆保留界面上的选择（“默认”存成保留 id，下次仍选“默认”）；线上
    // 请求与签名载荷把它归一成空串——两个键都不出现，由远程助手用它配置
    // 的默认模型决定是否带 --model。
    const memoryChoice = { model: model.value, effort: effort.value }
    const wireModel = modelForWire(memoryChoice.model)
    const payload = startPayload({ cwd: folder.value, text: value, model: memoryChoice.model, effort: memoryChoice.effort })
    const auth = await commandAuth(signing.value, SIGN_ACTION_START, payload)
    const created = await createAgentSession({
      agent_id: agentId.value,
      folder: folder.value,
      text: value,
      ...(wireModel !== '' ? { model: wireModel } : {}),
      ...(memoryChoice.effort !== '' ? { effort: memoryChoice.effort } : {}),
      auth,
    })
    const createdFor = agent.value
    if (createdFor !== undefined) writeChatModelMemory(browserStorage(), createdFor.agent_id, memoryChoice)
    emit('created', resumeTargetId(created.claude_session_id, ''))
    emit('close')
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.createFailed'))
  } finally {
    creating.value = false
  }
}
</script>

<template>
  <div v-if="props.open" class="chat-new" data-testid="chat-new-panel">
    <div class="chat-new__backdrop" aria-hidden="true" @click="emit('close')"></div>
    <section class="chat-new__sheet" role="dialog" aria-modal="true">
      <h2 class="chat-new__title">{{ t('chatSidebar.newTitle') }}</h2>

      <template v-if="props.agents.length > 1">
        <label class="chat-new__label">{{ t('agentPanel.agentLabel') }}</label>
        <select class="chat-new__select" data-testid="chat-new-agent" :value="agentId" @change="onAgentChange">
          <option v-for="item in props.agents" :key="item.agent_id" :value="item.agent_id">
            {{ proxyDisplayName(item) }}
          </option>
        </select>
      </template>

      <!-- 票 58：模型与推理强度（助手有清单才出现；默认 = 不带参数）。 -->
      <template v-if="showModelChoices">
        <label class="chat-new__label">{{ t('chatModel.model') }}</label>
        <select class="chat-new__select" data-testid="chat-new-model" :value="model" @change="onModelChange">
          <option v-for="option in modelOptions(agent)" :key="option.id" :value="option.id">
            {{ modelOptionLabel(option, t) }}
          </option>
        </select>
        <label class="chat-new__label">{{ t('chatModel.effort') }}</label>
        <select class="chat-new__select" data-testid="chat-new-effort" :value="effort" @change="onEffortChange">
          <option value="">{{ t('chatModel.defaultEffort') }}</option>
          <option v-for="level in effortOptions(agent)" :key="level" :value="level">
            {{ t(`chatModel.effort_${level}`) }}
          </option>
        </select>
      </template>

      <label class="chat-new__label">{{ t('chatSidebar.newPickFolder') }}</label>
      <div class="chat-new__roots">
        <div v-for="rootPath in roots" :key="rootPath" class="chat-new__root-group">
          <button
            type="button"
            class="chat-new__root"
            :class="{ 'is-selected': folder === rootPath }"
            :data-path="rootPath"
            data-testid="chat-new-root"
            @click="chooseRoot(rootPath)"
          >
            <span class="chat-new__root-name" :title="rootPath">{{ groupLabel(rootPath) }}</span>
            <span class="chat-new__root-use">{{ t('chatSidebar.newUseRoot') }}</span>
          </button>
          <!-- 根展开后的直属子目录（分页）；选中即用子目录完整路径。 -->
          <div v-if="root === rootPath" class="chat-new__dirs">
            <button
              v-for="dir in dirs"
              :key="dir.path"
              type="button"
              class="chat-new__dir"
              :class="{ 'is-selected': folder === dir.path }"
              :data-path="dir.path"
              data-testid="chat-new-dir"
              @click="chooseDir(dir)"
            >{{ dir.name }}</button>
            <p v-if="dirsLoading" class="chat-new__hint">{{ t('common.loading') }}</p>
            <p v-else-if="dirs.length === 0" class="chat-new__hint">{{ t('chatSidebar.newDirsEmpty') }}</p>
            <button v-if="hasMoreDirs && !dirsLoading" type="button" class="chat-new__more" data-testid="chat-new-more" @click="loadMoreDirs">
              {{ t('chatSidebar.newDirsMore') }}
            </button>
          </div>
        </div>
      </div>
      <p v-if="roots.length === 0" class="chat-new__hint">{{ t('agentPanel.noFolders') }}</p>

      <!-- 签名要求（票 24 语义随迁）：要求签名而未配对时禁用创建并说明去哪配。 -->
      <p v-if="signing.blocked" class="chat-new__blocked" data-testid="chat-new-signing">
        {{ t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing') }}
      </p>

      <label class="chat-new__label">{{ t('chatSidebar.newFirstMessage') }}</label>
      <textarea
        class="chat-new__text"
        rows="3"
        data-testid="chat-new-text"
        :placeholder="t('chatSidebar.newPlaceholder')"
        :value="text"
        @input="text = ($event.target as HTMLTextAreaElement).value"
      />
      <p v-if="props.agents.length === 0" class="chat-new__hint" data-testid="chat-new-hint">
        {{ t('chatSidebar.newNoAgents') }}
      </p>

      <div class="chat-new__actions">
        <van-button
          size="small"
          type="primary"
          data-testid="chat-new-submit"
          :disabled="!canCreate || creating"
          @click="create"
        >{{ t('chatSidebar.newCreate') }}</van-button>
        <van-button size="small" plain data-testid="chat-new-cancel" @click="emit('close')">
          {{ t('common.cancel') }}
        </van-button>
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
// 底部面板：与动作面板同一形态（遮罩 + 贴底卡片），高度随内容、内部滚动。
.chat-new {
  position: fixed;
  inset: 0;
  z-index: 110;
  display: flex;
  flex-direction: column;
  justify-content: flex-end;

  &__backdrop {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.4);
  }

  &__sheet {
    position: relative;
    max-width: 640px;
    width: 100%;
    max-height: 88vh;
    overflow-y: auto;
    margin: 0 auto;
    padding: var(--sp-4) var(--sp-4) calc(var(--sp-4) + 8px);
    background: var(--surface);
    border-radius: var(--radius-lg) var(--radius-lg) 0 0;
    box-shadow: var(--shadow-md);
  }

  &__title {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
  }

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

  &__root-group {
    margin-bottom: var(--sp-1);
  }

  &__root {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    color: var(--ink-1);
    font-size: var(--fs-13);
    text-align: left;
    cursor: pointer;

    &.is-selected {
      border-color: var(--accent);
      color: var(--accent-strong);
    }
  }

  &__root-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 600;
  }

  &__root-use {
    flex-shrink: 0;
    // 可读性下限（审查⑬）：辅助文字不小于 12px。
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__dirs {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    padding: var(--sp-2) 0 0 var(--sp-3);
  }

  &__dir {
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    color: var(--ink-2);
    font-size: var(--fs-12);
    padding: 2px var(--sp-2);
    cursor: pointer;

    &.is-selected {
      border-color: var(--accent);
      color: var(--accent-strong);
    }
  }

  &__more {
    border: none;
    background: transparent;
    color: var(--accent-strong);
    font-size: var(--fs-12);
    cursor: pointer;
  }

  &__hint {
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin: var(--sp-1) 0;
  }

  &__blocked {
    margin: var(--sp-1) 0;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    background: var(--warning-tint);
    color: var(--warning);
    font-size: var(--fs-12);
  }

  &__actions {
    display: flex;
    gap: var(--sp-2);
  }
}
</style>