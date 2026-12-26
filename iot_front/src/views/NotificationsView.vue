<script setup>
// 告警通知：配置通知渠道（机器人、Webhook、邮件）和按等级逐级升级的通知策略。
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { Plus, RefreshCw, Search, Send, Trash2 } from '@lucide/vue'
import { api, notifyError } from '../api'
import { can } from '../permissions'
import { errorMessage } from '../presentation'
import { confirmDelete } from '../deleteAction'
import { UiMessage } from '../ui/feedback.js'
import { alarmLevels, alarmTypes } from '../labels'
import {
  channelForm,
  channelPayload,
  channelTypes,
  defaultMobileBodyTemplate,
  blankStage,
  policyForm,
  policyPayload,
  stageSummary
} from '../notifications'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import { clientPagination } from '../listPagination'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose, trackDialogForm } from '../composables/unsavedGuard.js'
defineEmits(['navigate'])

const tab = ref('policies')
const channels = ref([]),
  policies = ref([]),
  loading = ref(false),
  loadError = ref('')
const options = reactive({ users: [], roles: [] })
const dialog = ref(''),
  saving = ref(false),
  saveError = ref('')
const channel = reactive(channelForm()),
  policy = reactive(policyForm())
const testing = ref(''),
  testTarget = reactive({ emails: '', mobiles: '' })
const typeInfo = computed(() => channelTypes.find(item => item.value === channel.type) || channelTypes[0])
const channelName = id => channels.value.find(item => item.id === id)?.name || id
const typeLabel = type => channelTypes.find(item => item.value === type)?.label || type
// 渠道与策略接口一次返回全部记录，表格在前端分页；页签与页码在刷新或切换菜单后恢复。
const policyPage = ref(1),
  policyPageSize = ref(10),
  channelPage = ref(1),
  channelPageSize = ref(10),
  keyword = ref('')
const togglingPolicies = reactive(new Set())
const togglingChannels = reactive(new Set())
usePageState('notifications', { tab, policyPage, policyPageSize, channelPage, channelPageSize })
watch(keyword, () => {
  policyPage.value = 1
  channelPage.value = 1
})
const filteredPolicies = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return policies.value
  return policies.value.filter(item =>
    [
      item.name,
      ...(item.levels || []).map(l => alarmLevels[l] || l),
      ...(item.stages || []).flatMap(s => (s.channelIds || []).map(channelName))
    ].some(v => String(v || '').toLowerCase().includes(q))
  )
})
const filteredChannels = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return channels.value
  return channels.value.filter(item =>
    [item.name, typeLabel(item.type), item.config?.host, item.config?.from, item.config?.urlHint].some(v =>
      String(v || '')
        .toLowerCase()
        .includes(q)
    )
  )
})
const { paged: shownPolicies, total: policyTotal } = clientPagination(filteredPolicies, policyPage, policyPageSize)
const { paged: shownChannels, total: channelTotal } = clientPagination(filteredChannels, channelPage, channelPageSize)
// 渠道与策略弹窗关闭前检查未保存的修改。
const channelGuard = trackDialogForm(
  computed(() => dialog.value === 'channel'),
  () => channel
)
const policyGuard = trackDialogForm(
  computed(() => dialog.value === 'policy'),
  () => policy
)
async function closeDialog() {
  if (saving.value) return
  const guard = dialog.value === 'channel' ? channelGuard : dialog.value === 'policy' ? policyGuard : null
  if (await confirmClose(Boolean(guard?.dirty()))) dialog.value = ''
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const [c, p, o] = await Promise.all([
      api('/api/v1/notifications/channels'),
      api('/api/v1/notifications/policies'),
      api('/api/v1/notifications/options')
    ])
    channels.value = c.items || []
    policies.value = p.items || []
    Object.assign(options, o)
  } catch (e) {
    loadError.value = errorMessage(e) || '读取告警通知配置失败'
  } finally {
    loading.value = false
  }
}

function openChannel(value) {
  Object.assign(channel, channelForm(value))
  saveError.value = ''
  dialog.value = 'channel'
}
function openPolicy(value) {
  Object.assign(policy, policyForm(value))
  saveError.value = ''
  dialog.value = 'policy'
}

async function save() {
  if (saving.value) return
  saving.value = true
  saveError.value = ''
  try {
    const isChannel = dialog.value === 'channel'
    const value = isChannel ? channelPayload(channel) : policyPayload(policy)
    const base = isChannel ? '/api/v1/notifications/channels' : '/api/v1/notifications/policies'
    await api(value.version ? `${base}/${encodeURIComponent(value.id)}` : base, {
      method: value.version ? 'PUT' : 'POST',
      body: JSON.stringify(value)
    })
    dialog.value = ''
    UiMessage.success('已保存')
    await load()
  } catch (e) {
    saveError.value = e.message || '保存失败'
  } finally {
    saving.value = false
  }
}

function remove(kind, row) {
  return confirmDelete({ label: row.name, path: `/api/v1/notifications/${kind}/${encodeURIComponent(row.id)}`, onDeleted: load })
}

async function togglePolicyEnabled(row, nextEnabled) {
  if (!can('PUT /api/v1/notifications/policies/:id') || togglingPolicies.has(row.id)) return
  const previous = row.enabled
  togglingPolicies.add(row.id)
  row.enabled = nextEnabled
  try {
    const payload = policyPayload({ ...policyForm(row), enabled: nextEnabled })
    const updated = await api(`/api/v1/notifications/policies/${encodeURIComponent(row.id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload)
    })
    if (updated?.version != null) row.version = updated.version
    UiMessage.success(nextEnabled ? '通知策略已启用' : '通知策略已停用')
  } catch (e) {
    row.enabled = previous
    notifyError(e)
  } finally {
    togglingPolicies.delete(row.id)
  }
}

async function toggleChannelEnabled(row, nextEnabled) {
  if (!can('PUT /api/v1/notifications/channels/:id') || togglingChannels.has(row.id)) return
  const previous = row.enabled
  togglingChannels.add(row.id)
  row.enabled = nextEnabled
  try {
    const payload = channelPayload({ ...channelForm(row), enabled: nextEnabled })
    const updated = await api(`/api/v1/notifications/channels/${encodeURIComponent(row.id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload)
    })
    if (updated?.version != null) row.version = updated.version
    UiMessage.success(nextEnabled ? '通知渠道已启用' : '通知渠道已停用')
  } catch (e) {
    row.enabled = previous
    notifyError(e)
  } finally {
    togglingChannels.delete(row.id)
  }
}

function openTest(row) {
  testing.value = row.id
  testTarget.emails = ''
  testTarget.mobiles = ''
  dialog.value = 'test'
}
async function sendTest() {
  saving.value = true
  saveError.value = ''
  try {
    const split = v =>
      v
        .split(/[,，\s]+/)
        .map(item => item.trim())
        .filter(Boolean)
    await api(`/api/v1/notifications/channels/${encodeURIComponent(testing.value)}/test`, {
      method: 'POST',
      body: JSON.stringify({ emails: split(testTarget.emails), mobiles: split(testTarget.mobiles) })
    })
    dialog.value = ''
    UiMessage.success('测试消息已发送，请在接收端确认')
  } catch (e) {
    saveError.value = e.message || '发送失败'
  } finally {
    saving.value = false
  }
}

function addStage() {
  const last = policy.stages[policy.stages.length - 1]
  policy.stages.push(blankStage((last?.delaySeconds || 0) + 300))
}

const channelActions = row => [
  { key: 'test', label: '测试', permission: 'POST /api/v1/notifications/channels/:id/test', onClick: () => openTest(row) },
  { key: 'edit', label: '编辑', permission: 'PUT /api/v1/notifications/channels/:id', onClick: () => openChannel(row) },
  {
    key: 'delete',
    label: '删除',
    type: 'danger',
    permission: 'DELETE /api/v1/notifications/channels/:id',
    onClick: () => remove('channels', row)
  }
]
const policyActions = row => [
  { key: 'edit', label: '编辑', permission: 'PUT /api/v1/notifications/policies/:id', onClick: () => openPolicy(row) },
  {
    key: 'delete',
    label: '删除',
    type: 'danger',
    permission: 'DELETE /api/v1/notifications/policies/:id',
    onClick: () => remove('policies', row)
  }
]
onMounted(load)
</script>

<template>
  <div class="notify-page">
    <ui-tabs v-model="tab">
      <ui-tab-pane name="policies" label="通知策略" />
      <ui-tab-pane name="channels" label="通知渠道" />
    </ui-tabs>
    <FilterBar>
      <ui-input
        v-model="keyword"
        class="notify-search"
        clearable
        maxlength="64"
        :placeholder="tab === 'policies' ? '搜索策略名称或关联渠道' : '搜索渠道名称、类型或地址'"
        :aria-label="tab === 'policies' ? '搜索通知策略' : '搜索通知渠道'"
      >
        <template #prefix><Search /></template>
      </ui-input>
      <span class="notify-hint">{{
        tab === 'policies'
          ? '告警首次上报时按策略立即通知；超过等待时间仍未确认则逐级升级，确认、恢复或关闭后停止。'
          : '凭据 AES-256-GCM 加密落库且只写不读；支持企微/钉钉/飞书、邮件、Webhook 及短信/语音 HTTP 模板网关。'
      }}</span>
      <template #actions>
        <ui-button :loading="loading" @click="load"><RefreshCw />刷新</ui-button>
        <ui-button
          v-if="tab === 'policies'"
          v-permission="'POST /api/v1/notifications/policies'"
          type="primary"
          :disabled="!channels.length"
          :title="!channels.length ? '请先在“通知渠道”中添加至少一个渠道' : ''"
          @click="openPolicy()"
          ><Plus />新增策略</ui-button
        >
        <ui-button v-else v-permission="'POST /api/v1/notifications/channels'" type="primary" @click="openChannel()"
          ><Plus />新增渠道</ui-button
        >
      </template>
    </FilterBar>
    <div v-if="tab === 'policies' && !loading && !channels.length && !loadError" class="ui-alert ui-alert--info notify-guide-banner" role="status">
      <div class="ui-alert__body">
        <p class="ui-alert__title">请先在“通知渠道”中添加至少一个通知渠道（如钉钉、企微、Webhook），再创建告警通知策略。</p>
      </div>
      <ui-button
        size="small"
        type="primary"
        @click="
          () => {
            tab = 'channels'
            if (can('POST /api/v1/notifications/channels')) openChannel()
          }
        "
        >立即添加渠道</ui-button
      >
    </div>

    <DataTableCard
      v-if="tab === 'policies'"
      :title="`通知策略 · ${policyTotal} 条`"
      :error="loadError"
      :page="policyPage"
      :page-size="policyPageSize"
      :total="policyTotal"
      @retry="load"
      @update:page="value => (policyPage = value)"
      @update:page-size="
        value => {
          policyPageSize = value
          policyPage = 1
        }
      "
    >
      <ui-table :data="shownPolicies" :loading="loading" empty-text="暂无通知策略">
        <ui-table-column label="策略" min-width="160"
          ><template #default="{ row }"
            ><strong>{{ row.name }}</strong
            ><small class="notify-subline"
              >{{ row.levels?.length ? row.levels.map(l => alarmLevels[l] || l).join('、') : '全部等级'
              }}{{ row.alarmTypes?.length ? ` · ${row.alarmTypes.length} 种类型` : ''
              }}{{ row.quietStart && row.quietEnd ? ` · 静默 ${row.quietStart}-${row.quietEnd}` : '' }}</small
            ></template
          ></ui-table-column
        >
        <ui-table-column label="通知步骤" min-width="320"
          ><template #default="{ row }"
            ><ol class="notify-stages">
              <li v-for="(stage, index) in row.stages" :key="index">{{ stageSummary(stage, index, channelName) }}</li>
            </ol></template
          ></ui-table-column
        >
        <ui-table-column label="状态" width="130"
          ><template #default="{ row }"
            ><ui-switch
              v-if="can('PUT /api/v1/notifications/policies/:id')"
              :model-value="Boolean(row.enabled)"
              :disabled="togglingPolicies.has(row.id)"
              :active-text="row.enabled ? '启用' : ''"
              :inactive-text="row.enabled ? '' : '停用'"
              @update:model-value="val => togglePolicyEnabled(row, val)"
            />
            <StatusDot v-else :tone="row.enabled ? 'success' : 'neutral'" :label="row.enabled ? '启用' : '停用'" /></template
        ></ui-table-column>
        <ui-table-column label="操作" width="150" fixed="right" align="right"
          ><template #default="{ row }"><RowActions :actions="policyActions(row)" /></template
        ></ui-table-column>
      </ui-table>
    </DataTableCard>
    <DataTableCard
      v-else
      :title="`通知渠道 · ${channelTotal} 个`"
      :error="loadError"
      :page="channelPage"
      :page-size="channelPageSize"
      :total="channelTotal"
      @retry="load"
      @update:page="value => (channelPage = value)"
      @update:page-size="
        value => {
          channelPageSize = value
          channelPage = 1
        }
      "
    >
      <ui-table :data="shownChannels" :loading="loading" empty-text="暂无通知渠道">
        <ui-table-column label="渠道" min-width="180"
          ><template #default="{ row }"
            ><strong>{{ row.name }}</strong
            ><small class="notify-subline">{{ typeLabel(row.type) }}</small></template
          ></ui-table-column
        >
        <ui-table-column label="地址" min-width="220"
          ><template #default="{ row }">{{
            row.type === 'smtp' ? `${row.config.host}:${row.config.port} · ${row.config.from}` : row.config.urlHint || '—'
          }}</template></ui-table-column
        >
        <ui-table-column label="状态" width="130"
          ><template #default="{ row }"
            ><ui-switch
              v-if="can('PUT /api/v1/notifications/channels/:id')"
              :model-value="Boolean(row.enabled)"
              :disabled="togglingChannels.has(row.id)"
              :active-text="row.enabled ? '启用' : ''"
              :inactive-text="row.enabled ? '' : '停用'"
              @update:model-value="val => toggleChannelEnabled(row, val)"
            />
            <StatusDot v-else :tone="row.enabled ? 'success' : 'neutral'" :label="row.enabled ? '启用' : '停用'" /></template
        ></ui-table-column>
        <ui-table-column label="操作" width="210" fixed="right" align="right"
          ><template #default="{ row }"><RowActions :actions="channelActions(row)" /></template
        ></ui-table-column>
      </ui-table>
    </DataTableCard>

    <ui-dialog
      :model-value="dialog === 'channel'"
      :title="channel.version ? '编辑通知渠道' : '新增通知渠道'"
      width="min(640px,94vw)"
      @update:model-value="value => value || closeDialog()"
    >
      <ui-alert v-if="saveError" type="error" :title="saveError" :closable="false" class="notify-gap" />
      <ui-form label-position="top" :disabled="saving">
        <div class="notify-grid">
          <ui-form-item label="名称" required
            ><ui-input v-model="channel.name" maxlength="64" placeholder="例如：消防值班群"
          /></ui-form-item>
          <ui-form-item label="类型" required
            ><ui-select v-model="channel.type" :disabled="Boolean(channel.version)"
              ><ui-option v-for="item in channelTypes" :key="item.value" :value="item.value" :label="item.label" /></ui-select
          ></ui-form-item>
        </div>
        <template v-if="channel.type === 'smtp'">
          <div class="notify-grid">
            <ui-form-item label="SMTP 服务器" required
              ><ui-input v-model="channel.config.host" placeholder="smtp.example.com"
            /></ui-form-item>
            <ui-form-item label="端口" required><ui-input-number v-model="channel.config.port" :min="1" :max="65535" /></ui-form-item>
            <ui-form-item label="加密方式"
              ><ui-select v-model="channel.config.security"
                ><ui-option value="tls" label="TLS（465）" /><ui-option value="starttls" label="STARTTLS（587）" /><ui-option
                  value="none"
                  label="不加密（仅内网中继）" /></ui-select
            ></ui-form-item>
            <ui-form-item label="发件人邮箱" required
              ><ui-input v-model="channel.config.from" placeholder="alarm@example.com"
            /></ui-form-item>
            <ui-form-item label="登录用户名"><ui-input v-model="channel.config.username" autocomplete="off" /></ui-form-item>
            <ui-form-item label="登录密码"
              ><ui-input
                v-model="channel.secret.password"
                type="password"
                show-password
                autocomplete="new-password"
                :placeholder="channel.secretSet ? '已保存，留空保持不变' : ''"
            /></ui-form-item>
          </div>
        </template>
        <template v-else>
          <ui-form-item
            :label="channel.type === 'sms' || channel.type === 'voice' ? '网关请求地址' : channel.type === 'webhook' ? 'Webhook 地址' : '机器人地址'"
            :required="!channel.version"
            ><ui-input
              v-model="channel.secret.url"
              autocomplete="off"
              :placeholder="channel.secretSet ? `已保存（${channel.config.urlHint}），留空保持不变` : typeInfo.urlHint"
          /></ui-form-item>
          <template v-if="channel.type === 'sms' || channel.type === 'voice'">
            <div class="notify-grid">
              <ui-form-item label="请求方法">
                <ui-select v-model="channel.config.method">
                  <ui-option value="POST" label="POST" />
                  <ui-option value="PUT" label="PUT" />
                  <ui-option value="GET" label="GET（参数拼在 URL）" />
                </ui-select>
              </ui-form-item>
              <ui-form-item label="Content-Type">
                <ui-select v-model="channel.config.contentType">
                  <ui-option value="application/json" label="application/json" />
                  <ui-option value="application/x-www-form-urlencoded" label="application/x-www-form-urlencoded" />
                </ui-select>
              </ui-form-item>
              <ui-form-item label="认证请求头名（可选）">
                <ui-input v-model="channel.config.authHeader" placeholder="Authorization 或 X-API-Key" />
              </ui-form-item>
              <ui-form-item label="认证令牌 / API Key（加密保存）">
                <ui-input
                  v-model="channel.secret.authToken"
                  type="password"
                  show-password
                  autocomplete="new-password"
                  :placeholder="channel.secretSet ? '已保存，留空保持不变' : '例如：Bearer xxx'"
                />
              </ui-form-item>
            </div>
            <ui-form-item label="请求体模板（留空使用标准 JSON；支持 {{mobile}} {{alarmTitle}} {{deviceName}} {{location}} {{level}} {{url}}）">
              <ui-input
                v-model="channel.config.bodyTemplate"
                type="textarea"
                :rows="3"
                maxlength="4000"
                :placeholder="defaultMobileBodyTemplate"
              />
              <ui-button size="small" text type="primary" @click="channel.config.bodyTemplate = defaultMobileBodyTemplate">
                填入默认 JSON 模板
              </ui-button>
            </ui-form-item>
          </template>
          <ui-form-item v-if="typeInfo.sign" label="签名密钥"
            ><ui-input
              v-model="channel.secret.signSecret"
              type="password"
              show-password
              autocomplete="new-password"
              :placeholder="channel.secretSet ? '留空保持不变' : '开启加签或网关 HMAC 校验时填写'"
          /></ui-form-item>
        </template>
        <div class="notify-switch"><span>启用</span><ui-switch v-model="channel.enabled" /></div>
      </ui-form>
      <template #footer
        ><ui-button :disabled="saving" @click="closeDialog">取消</ui-button
        ><ui-button type="primary" :loading="saving" @click="save">保存</ui-button></template
      >
    </ui-dialog>

    <ui-dialog
      :model-value="dialog === 'policy'"
      :title="policy.version ? '编辑通知策略' : '新增通知策略'"
      width="min(820px,96vw)"
      @update:model-value="value => value || closeDialog()"
    >
      <ui-alert v-if="saveError" type="error" :title="saveError" :closable="false" class="notify-gap" />
      <ui-form label-position="top" :disabled="saving">
        <div class="notify-grid">
          <ui-form-item label="策略名称" required
            ><ui-input v-model="policy.name" maxlength="64" placeholder="例如：火警逐级通知"
          /></ui-form-item>
          <ui-form-item label="告警等级（不选表示全部）"
            ><ui-select v-model="policy.levels" multiple clearable
              ><ui-option v-for="(name, value) in alarmLevels" :key="value" :value="value" :label="name" /></ui-select
          ></ui-form-item>
          <ui-form-item label="告警类型（不选表示全部）"
            ><ui-select v-model="policy.alarmTypes" multiple clearable filterable allow-create
              ><ui-option value="INSPECTION_SUMMARY" label="智能巡检摘要" />
              <ui-option v-for="(name, value) in alarmTypes" :key="value" :value="value" :label="name" /></ui-select
          ></ui-form-item>
          <div class="notify-switches">
            <div class="notify-switch"><span>启用策略</span><ui-switch v-model="policy.enabled" /></div>
            <div class="notify-switch"><span>告警恢复时通知第 1 级</span><ui-switch v-model="policy.notifyRecovery" /></div>
          </div>
          <ui-form-item label="静默开始时间（可选）">
            <ui-time-picker v-model="policy.quietStart" clearable placeholder="例如 23:00" aria-label="静默开始时间" />
          </ui-form-item>
          <ui-form-item label="静默结束时间（可选）">
            <ui-time-picker v-model="policy.quietEnd" clearable placeholder="例如 07:00" aria-label="静默结束时间" />
          </ui-form-item>
        </div>
        <p class="notify-quiet-hint">静默时段仅抑制非紧急通知，紧急火警（CRITICAL）永不静默。</p>
        <section v-for="(stage, index) in policy.stages" :key="index" class="notify-stage">
          <header>
            <strong>第 {{ index + 1 }} 级</strong>
            <span v-if="index === 0">告警首次上报后立即发送</span>
            <span v-else class="notify-delay"
              >未确认 <ui-input-number v-model="stage.delaySeconds" :min="60" :max="86400" :step="60" size="small" /> 秒后发送</span
            >
            <ui-button v-if="index > 0" text size="small" type="danger" @click="policy.stages.splice(index, 1)"><Trash2 />删除</ui-button>
          </header>
          <div class="notify-grid">
            <ui-form-item label="通知渠道" required
              ><ui-select v-model="stage.channelIds" multiple
                ><ui-option
                  v-for="item in channels"
                  :key="item.id"
                  :value="item.id"
                  :label="`${item.name}（${typeLabel(item.type)}）`" /></ui-select
            ></ui-form-item>
            <ui-form-item label="平台用户（须能查看该设备告警）"
              ><ui-select v-model="stage.users" multiple filterable clearable
                ><ui-option
                  v-for="item in options.users"
                  :key="item.id"
                  :value="item.id"
                  :label="item.contact ? item.name : `${item.name}（未填写联系方式）`" /></ui-select
            ></ui-form-item>
            <ui-form-item label="角色"
              ><ui-select v-model="stage.roles" multiple clearable
                ><ui-option v-for="item in options.roles" :key="item.id" :value="item.id" :label="item.name" /></ui-select
            ></ui-form-item>
            <ui-form-item label="其他邮箱（逗号分隔）"
              ><ui-input
                :model-value="Array.isArray(stage.emails) ? stage.emails.join(', ') : stage.emails"
                @update:model-value="v => (stage.emails = v)"
            /></ui-form-item>
            <ui-form-item label="其他手机号（短信/语音外呼与机器人 @ 提醒，逗号分隔）"
              ><ui-input
                :model-value="Array.isArray(stage.mobiles) ? stage.mobiles.join(', ') : stage.mobiles"
                @update:model-value="v => (stage.mobiles = v)"
            /></ui-form-item>
          </div>
        </section>
        <ui-button v-if="policy.stages.length < 8" @click="addStage"><Plus />添加升级级别</ui-button>
      </ui-form>
      <template #footer
        ><ui-button :disabled="saving" @click="closeDialog">取消</ui-button
        ><ui-button type="primary" :loading="saving" @click="save">保存</ui-button></template
      >
    </ui-dialog>

    <ui-dialog
      :model-value="dialog === 'test'"
      title="发送测试消息"
      width="min(520px,94vw)"
      @update:model-value="
        v => {
          if (!v && !saving) dialog = ''
        }
      "
    >
      <ui-alert v-if="saveError" type="error" :title="saveError" :closable="false" class="notify-gap" />
      <ui-form label-position="top" :disabled="saving">
        <ui-form-item label="测试邮箱（邮件渠道必填）"><ui-input v-model="testTarget.emails" placeholder="多个以逗号分隔" /></ui-form-item>
        <ui-form-item label="测试手机号（短信/语音渠道必填，或机器人 @ 提醒）"><ui-input v-model="testTarget.mobiles" placeholder="多个以逗号分隔" /></ui-form-item>
      </ui-form>
      <template #footer
        ><ui-button :disabled="saving" @click="dialog = ''">取消</ui-button
        ><ui-button type="primary" :loading="saving" @click="sendTest"><Send />发送</ui-button></template
      >
    </ui-dialog>
  </div>
</template>

<style scoped>
.notify-page {
  display: grid;
  min-width: 0;
}
.notify-page > .ui-tabs {
  margin-bottom: var(--space-4);
}
.notify-page > .ui-alert {
  margin-bottom: var(--space-4);
}
.notify-search {
  width: 240px;
}
.notify-hint,
.notify-subline {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.notify-subline {
  display: block;
}
.notify-stages {
  margin: 0;
  padding-left: 18px;
}
.notify-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 0 var(--space-4);
}
.notify-stage {
  display: grid;
  gap: var(--space-2);
  margin-bottom: var(--space-3);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.notify-stage header {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.notify-stage header span {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}
.notify-delay {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.notify-switch {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  min-height: 32px;
}
.notify-switches {
  display: grid;
  gap: var(--space-2);
  align-content: end;
  padding-bottom: var(--space-3);
}
.notify-quiet-hint {
  margin: calc(-1 * var(--space-2)) 0 var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.notify-gap {
  margin-bottom: var(--space-3);
}
.notify-guide-banner {
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
</style>
