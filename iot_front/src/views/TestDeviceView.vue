<script setup>
import { statusLabel } from '../presentation'
import { computed, onMounted, reactive, ref } from 'vue'
import { UiMessage } from '../ui/feedback.js'
import { can } from '../permissions'
import { api, formatTime, notifyError, parseJSON, pretty, session } from '../api'
import { alarmType, label, messageTypeLabel, tagType, parsers } from '../labels'
import FilterBar from '../components/layout/FilterBar.vue'

const emit = defineEmits(['navigate'])

const templateNames = { data: '正常数据', alarm: '报警数据', recovery: '恢复数据', event: '事件数据' }
const templateDescriptions = {
  data: '用于验证设备上报、解析、设备在线状态和属性历史。',
  alarm: '温度超过 80℃ 且 smoke=true，设备告警会直接进入告警中心；匹配规则可额外提供类型、等级和联动。',
  recovery: '温度恢复到安全值且 smoke=false，用于验证告警自动恢复。',
  event: '带 event 节点的事件上报，用于验证事件消息类型。'
}
const templateOrder = Object.keys(templateNames)
const templates = reactive({ data: '', alarm: '', recovery: '', event: '' })
const activeTemplate = ref('data')
const device = ref(null)
const product = ref(null)
const protocolPackage = ref(null)
const credential = ref(null)
const loading = ref(false)
const sending = ref('')
const result = ref(null)
const history = ref([])

const currentTemplate = computed({
  get: () => templates[activeTemplate.value],
  set: value => {
    templates[activeTemplate.value] = value
  }
})
const currentTemplateName = computed(() => templateNames[activeTemplate.value])

function storageKey() {
  return `iot:test-device-templates:v2:${session.tenant || 'default'}:${session.user || 'anonymous'}`
}

// 本地保存模板只是便利功能；存储不可用或已满时不能影响发送。
function saveTemplates() {
  try {
    localStorage.setItem(storageKey(), JSON.stringify({ ...templates }))
  } catch {
    // 忽略存储错误，模板仍保留在当前页面。
  }
}

function restoreTemplates() {
  try {
    const value = JSON.parse(localStorage.getItem(storageKey()) || '{}')
    for (const key of templateOrder) if (typeof value[key] === 'string' && value[key].trim()) templates[key] = value[key]
  } catch {
    // Ignore an invalid local draft and keep the server defaults.
  }
}

function applyServerTemplates(value) {
  for (const key of templateOrder) {
    if (value?.[key]) templates[key] = pretty(value[key])
  }
}

function resetLocalTemplates() {
  try {
    localStorage.removeItem(storageKey())
  } catch {
    // 忽略存储错误，重新准备后仍会覆盖页面中的模板。
  }
  prepare(true)
}

function preparedStateKey() {
  return `iot:test-device-state:v1:${session.tenant || 'default'}:${session.user || 'anonymous'}`
}

function savePreparedState() {
  if (!device.value) return
  try {
    sessionStorage.setItem(
      preparedStateKey(),
      JSON.stringify({ device: device.value, product: product.value, protocolPackage: protocolPackage.value })
    )
  } catch {
    // 忽略存储错误
  }
}

function restorePreparedState() {
  try {
    const raw = JSON.parse(sessionStorage.getItem(preparedStateKey()) || 'null')
    if (raw?.device?.id) {
      device.value = raw.device
      product.value = raw.product || null
      protocolPackage.value = raw.protocolPackage || null
    }
  } catch {
    // 忽略无效缓存
  }
}

async function prepare(reset = false) {
  if (loading.value || sending.value) return
  loading.value = true
  try {
    const data = await api('/api/v1/test-devices/provision', { method: 'POST', body: JSON.stringify({ reset }) })
    device.value = data.device
    product.value = data.product
    protocolPackage.value = data.protocolPackage
    credential.value = data.credential || null
    savePreparedState()
    applyServerTemplates(data.templates)
    if (!reset) restoreTemplates()
    if (reset) saveTemplates()
    if (reset) {
      history.value = []
      result.value = null
      UiMessage.success('测试设备和默认报文已准备完成')
    }
  } catch (error) {
    notifyError(error)
  } finally {
    loading.value = false
  }
}

function uniqueMessageId(kind) {
  return `raw_test_${kind}_${Date.now()}_${Math.random().toString(16).slice(2, 8)}`
}

function wait(ms) {
  return new Promise(resolve => setTimeout(resolve, ms))
}

// 解析是异步的：PARSED 与 FAILED 为最终结果，UNPARSED 或暂未归档时按退避间隔继续确认，
// 累计约 10 秒仍无结果则返回最后一次读取并标记为未确认，不无限显示“处理中”。
const rawPollDelays = [150, 300, 500, 800, 1200, 1500, 2000, 2000, 2000]
const finalParseStatuses = ['PARSED', 'FAILED']
async function loadRawDetail(messageId) {
  let last = null,
    lastError = null
  for (let attempt = 0; ; attempt += 1) {
    try {
      const detail = await api(`/api/v1/raw-messages/${encodeURIComponent(messageId)}`)
      if (detail?.standardMessage || finalParseStatuses.includes(detail?.parseStatus)) return detail
      last = detail
    } catch (error) {
      lastError = error
    }
    if (attempt >= rawPollDelays.length) break
    await wait(rawPollDelays[attempt])
  }
  return { ...(last || {}), unconfirmed: true, readError: last ? '' : lastError?.message || '' }
}

function parseOutcome(rawDetail) {
  if (rawDetail?.parseStatus === 'PARSED' || rawDetail?.standardMessage) return 'parsed'
  if (rawDetail?.parseStatus === 'FAILED') return 'failed'
  return 'unconfirmed'
}

// 只把本次发送之后产生、再次触发或恢复的告警归到这条报文，避免把历史告警算作本次结果。
function relatedAlarmsFor(items, kind, messageId, since) {
  return (items || []).filter(item => {
    if (item.triggerId === messageId) return true
    if (item.deviceId !== device.value?.id) return false
    if (kind === 'alarm') return Number(item.lastTriggeredAt || item.firstTriggeredAt || 0) >= since
    if (kind === 'recovery') return Number(item.recoveredAt || 0) >= since
    return false
  })
}

async function sendTemplate(kind) {
  if (sending.value || loading.value) return
  if (!device.value) return UiMessage.warning('测试设备还没有准备好')
  let body
  try {
    body = parseJSON(templates[kind], `${templateNames[kind]}模板`)
    if (!body || Array.isArray(body) || typeof body !== 'object') throw new Error('报文必须是结构化数据对象')
    if (!body.payload || typeof body.payload !== 'object') throw new Error('报文必须包含 payload 对象')
    if (!body.messageId || String(body.messageId).includes('<unique>')) body.messageId = uniqueMessageId(kind)
    if (!body.payload.id || String(body.payload.id).includes('<unique>')) body.payload.id = body.messageId
    if (!Number(body.payload.timestamp)) body.payload.timestamp = Date.now()
  } catch (error) {
    notifyError(error)
    return
  }

  sending.value = kind
  const sendStartedAt = Date.now()
  try {
    saveTemplates()
    // 测试报文走受权限保护的调试接收接口，再以归档结果确认解析状态。
    const response = await api(`/api/v1/device-registry/${encodeURIComponent(device.value.id)}/debug`, {
      method: 'POST',
      body: JSON.stringify(body)
    })
    const messageId = response.archive?.messageId || response.messageId || body.messageId
    // 优先使用服务端接收时间比较告警时间，避免浏览器与服务器时钟不一致。
    const since = Number(response.archive?.receivedAt) || sendStartedAt
    const record = {
      id: `${messageId}-${Date.now()}`,
      kind,
      messageId,
      sentAt: Date.now(),
      state: 'pending',
      messageType: '—',
      alarm: false
    }
    history.value = [record, ...history.value].slice(0, 8)
    result.value = { kind, messageId, response, rawDetail: null, alarms: [], sentAt: record.sentAt, state: 'pending' }
    UiMessage.success(`${templateNames[kind]}已发送，正在确认解析结果`)
    let rawDetail = null,
      alarms = [],
      note = ''
    try {
      rawDetail = await loadRawDetail(messageId)
      const alarmData = await api(`/api/v1/alarms?deviceId=${encodeURIComponent(device.value.id)}&limit=20`)
      alarms = relatedAlarmsFor(alarmData.items, kind, messageId, since)
    } catch (error) {
      note = error?.message || String(error)
    }
    const state = parseOutcome(rawDetail)
    const finished = {
      ...record,
      state,
      parseError: rawDetail?.parseError || '',
      messageType: rawDetail?.standardMessage?.messageType || '—',
      alarm: alarms.some(item => item.status === 'ACTIVE')
    }
    history.value = history.value.map(item => (item.id === record.id ? finished : item))
    if (result.value?.messageId === messageId)
      result.value = { ...result.value, rawDetail, alarms, state, note: note || rawDetail?.readError || '' }
  } catch (error) {
    result.value = { kind, error: error?.message || String(error), sentAt: Date.now() }
    notifyError(error)
  } finally {
    sending.value = ''
  }
}

const historyStates = {
  pending: { type: 'info', text: '确认中' },
  failed: { type: 'danger', text: '解析失败' },
  unconfirmed: { type: 'warning', text: '未确认' }
}
function historyTag(item) {
  if (item.alarm) return { type: 'danger', text: '已触发告警' }
  if (item.state === 'parsed') return { type: 'success', text: messageTypeLabel(item.messageType) }
  return historyStates[item.state] || historyStates.unconfirmed
}
function parseStateText(value) {
  if (value?.state === 'pending') return '确认中'
  if (value?.state === 'unconfirmed') return '未确认（约 10 秒内未得到解析结果，可到原始报文中查看）'
  return value?.rawDetail?.parseStatus ? statusLabel(value.rawDetail.parseStatus) : '已提交'
}

function resultDetail(value) {
  return value?.rawDetail || value?.response || { error: value?.error || '暂无结果' }
}

const protocolReleases = ref([])
const selectedProtocolKey = ref('')
const protocolPayload = ref('{\n  "deviceId": "test-001",\n  "temperature": 68.5\n}')
const protocolTesting = ref(false)
const protocolPreviewResult = ref(null)
const selectedProtocolRelease = computed(() => protocolReleases.value.find(r => r.key === selectedProtocolKey.value) || null)
const selectedProtocolFaultCodes = computed(() => {
  const fc = selectedProtocolRelease.value?.artifact?.faultCodes
  return fc && typeof fc === 'object' ? Object.entries(fc) : []
})

async function loadProtocolReleases() {
  if (!can('POST /api/v2/protocols/:id/releases/:version/preview')) return
  try {
    const res = await api('/api/v2/protocols')
    const list = []
    for (const def of res.items || []) {
      for (const rel of def.releases || []) {
        if (rel.status === 'PUBLISHED' && rel.parserType === 'go_protocol_parser') {
          list.push({
            key: `${rel.protocolId}@${rel.version}`,
            label: `${def.definition?.name || rel.protocolId} (${rel.protocolId}@${rel.version})`,
            protocolId: rel.protocolId,
            version: rel.version,
            payloadFormat: rel.payloadFormat || 'json',
            artifact: rel.artifact || {}
          })
        }
      }
    }
    protocolReleases.value = list
    if (!selectedProtocolKey.value && list.length) selectedProtocolKey.value = list[0].key
  } catch {
    /* 无协议查看权限时静默跳过 */
  }
}

async function runProtocolPreview() {
  const rel = selectedProtocolRelease.value
  if (!rel || protocolTesting.value) return
  protocolTesting.value = true
  protocolPreviewResult.value = null
  try {
    const raw = protocolPayload.value.trim()
    let payload = raw
    if (rel.payloadFormat.toLowerCase() === 'json') {
      payload = parseJSON(raw, '协议包测试报文')
    }
    const preview = await api(
      `/api/v2/protocols/${encodeURIComponent(rel.protocolId)}/releases/${encodeURIComponent(rel.version)}/preview`,
      {
        method: 'POST',
        body: JSON.stringify(
          rel.payloadFormat.toLowerCase() === 'hex' && raw.includes('\n')
            ? {
                operation: 'ingress',
                chunks: raw
                  .split(/\r?\n/)
                  .map(s => s.trim())
                  .filter(Boolean),
                readOnly: true
              }
            : { payload, readOnly: true }
        )
      }
    )
    protocolPreviewResult.value = preview.operationResult
    if (preview.operationResult?.frames?.some(f => f.decodeError)) UiMessage.warning('部分报文解码失败，请查看结果')
    else if (preview.operationResult?.needMore) UiMessage.warning('最后一帧不完整，请补充数据')
    else UiMessage.success('协议包解码测试完成')
  } catch (error) {
    protocolPreviewResult.value = { error: error?.message || String(error) }
    notifyError(error)
  } finally {
    protocolTesting.value = false
  }
}

onMounted(() => {
  restorePreparedState()
  restoreTemplates()
  void loadProtocolReleases()
})
</script>

<template>
  <div class="test-device-view">
    <FilterBar>
      <p class="test-device-hint">
        {{
          can('POST /api/v1/test-devices/provision')
            ? '平台标准协议调试：发送报文会写入测试设备数据，模拟结果不代表现场验收。'
            : '当前账号没有准备测试设备的权限。'
        }}
      </p>
      <template #actions>
        <ui-button v-permission="'menu:devices'" plain type="primary" @click="emit('navigate', 'devices')">查看设备管理</ui-button>
        <ui-button v-permission="'menu:alarms'" plain type="primary" @click="emit('navigate', 'alarms')">打开告警中心</ui-button>
        <span class="toolbar-divider" aria-hidden="true" />
        <ui-button
          v-if="device"
          v-permission="'POST /api/v1/test-devices/provision'"
          :disabled="!!sending"
          :loading="loading"
          @click="resetLocalTemplates"
          >恢复默认配置</ui-button
        >
        <ui-button
          v-permission="'POST /api/v1/test-devices/provision'"
          type="primary"
          :disabled="!!sending"
          :loading="loading"
          @click="prepare(false)"
          >{{ device ? '重新准备测试设备' : '准备测试设备' }}</ui-button
        >
      </template>
    </FilterBar>

    <ui-alert
      v-if="device"
      title="设备告警直接进入告警中心"
      description="测试设备不会自动创建告警规则；发送报警数据会直接产生设备告警。若存在匹配规则，则按规则提供告警类型、等级和联动动作。"
      type="info"
      :closable="false"
      show-icon
    />

    <div v-if="device" class="test-device-layout top-gap">
      <section class="test-device-workbench">
        <ui-card shadow="never" class="surface-card">
          <template #header>
            <div class="card-header">
              <div><strong>测试设备</strong><small>已绑定测试模板、已发布协议包，可开始模拟发送</small></div>
              <ui-tag type="success" round>模拟资源已准备</ui-tag>
            </div>
          </template>
          <div class="test-device-summary">
            <div>
              <span>设备名称</span><strong>{{ device.name }}</strong
              ><small>{{ device.id }}</small>
            </div>
            <div>
              <span>设备模板 / 协议</span><strong>{{ product?.name }}</strong
              ><small>{{ label(parsers, protocolPackage?.parserType, '自定义协议') }} · {{ protocolPackage?.version }}</small>
            </div>
            <div><span>告警处理</span><strong>直接告警 + 可选规则</strong><small>设备主动告警无需规则，规则可补充联动</small></div>
          </div>
          <ui-descriptions :column="1" border>
            <ui-descriptions-item label="设备标识"
              ><code>{{ device.id }}</code></ui-descriptions-item
            >
            <ui-descriptions-item label="接入密钥"
              ><code>{{ device.accessKey }}</code></ui-descriptions-item
            >
            <ui-descriptions-item label="设备状态"
              ><ui-tag :type="tagType(device.status)" round>{{ statusLabel(device.status) }}</ui-tag></ui-descriptions-item
            >
            <ui-descriptions-item label="报警模板条件">temperature &gt; 80 且 smoke = true</ui-descriptions-item>
          </ui-descriptions>
          <ui-alert
            v-if="credential"
            class="top-gap"
            title="设备凭证已生成"
            description="密钥只在本次准备时返回，请仅在本地测试环境保存；页面内发送数据不需要手动填写凭证。"
            type="info"
            :closable="false"
            show-icon
          />
          <div v-if="credential" class="credential-box top-gap">
            <span>设备密钥</span><code>{{ credential.secret }}</code>
          </div>
        </ui-card>

        <ui-card shadow="never" class="surface-card template-card">
          <template #header>
            <div class="card-header">
              <div>
                <strong>报文模板</strong><small>{{ templateDescriptions[activeTemplate] }}</small>
              </div>
              <ui-tag effect="plain" round>{{ currentTemplateName }}</ui-tag>
            </div>
          </template>
          <div class="template-switcher" role="tablist" aria-label="测试报文类型">
            <button
              v-for="key in templateOrder"
              :key="key"
              type="button"
              :class="{ active: activeTemplate === key }"
              @click="activeTemplate = key"
            >
              {{ templateNames[key] }}
            </button>
          </div>
          <ui-input
            v-model="currentTemplate"
            class="template-editor"
            type="textarea"
            :rows="18"
            spellcheck="false"
            aria-label="可编辑报文模板"
          />
          <div class="template-actions">
            <ui-button
              v-permission="'POST /api/v1/device-registry/:id/debug'"
              type="primary"
              :loading="sending === activeTemplate"
              @click="sendTemplate(activeTemplate)"
              >发送{{ currentTemplateName }}</ui-button
            >
            <span>支持直接修改报文内容；带 <code>&lt;unique&gt;</code> 的消息标识会在发送时自动替换。</span>
          </div>
        </ui-card>

        <ui-card shadow="never" class="surface-card quick-send-card">
          <template #header
            ><div class="card-header">
              <div><strong>快捷发送</strong><small>不打开编辑器也可以直接验证典型链路</small></div>
            </div></template
          >
          <div class="quick-send-grid">
            <button
              v-permission="'POST /api/v1/device-registry/:id/debug'"
              type="button"
              class="quick-send normal"
              :disabled="Boolean(sending)"
              @click="sendTemplate('data')"
            >
              <strong>发送正常数据</strong><small>属性上报 · 在线状态</small>
            </button>
            <button
              v-permission="'POST /api/v1/device-registry/:id/debug'"
              type="button"
              class="quick-send danger"
              :disabled="Boolean(sending)"
              @click="sendTemplate('alarm')"
            >
              <strong>发送报警数据</strong><small>高温 + 烟雾 · 直接入告警中心</small>
            </button>
            <button
              v-permission="'POST /api/v1/device-registry/:id/debug'"
              type="button"
              class="quick-send warning"
              :disabled="Boolean(sending)"
              @click="sendTemplate('recovery')"
            >
              <strong>发送恢复数据</strong><small>安全值 · 自动恢复</small>
            </button>
            <button
              v-permission="'POST /api/v1/device-registry/:id/debug'"
              type="button"
              class="quick-send event"
              :disabled="Boolean(sending)"
              @click="sendTemplate('event')"
            >
              <strong>发送事件数据</strong><small>心跳事件 · 事件解析</small>
            </button>
          </div>
        </ui-card>
      </section>

      <aside class="test-device-side">
        <ui-card shadow="never" class="surface-card">
          <template #header><strong>建议测试顺序</strong></template>
          <ui-steps direction="vertical" :active="0">
            <ui-step title="发送正常数据" description="确认原始报文归档、标准消息和设备在线状态。" />
            <ui-step title="发送报警数据" description="确认设备告警直接进入告警中心，并验证规则联动（如已配置）。" />
            <ui-step title="发送恢复数据" description="确认告警从活动中变为已恢复。" />
            <ui-step title="修改模板再发送" description="验证自定义字段、事件和异常报文。" />
          </ui-steps>
        </ui-card>

        <ui-card shadow="never" class="surface-card">
          <template #header
            ><div class="card-header"><strong>最近发送</strong><small>本次打开页面的记录</small></div></template
          >
          <ui-empty v-if="!history.length" description="还没有发送记录" :image-size="58" />
          <div v-for="item in history" :key="item.id" class="send-history-item">
            <div>
              <strong>{{ templateNames[item.kind] }}</strong
              ><small>{{ formatTime(item.sentAt) }} · {{ item.messageId }}</small>
            </div>
            <ui-tag :type="historyTag(item).type" round :title="item.parseError || undefined">{{ historyTag(item).text }}</ui-tag>
          </div>
        </ui-card>

        <ui-card v-if="result" shadow="never" class="surface-card result-card">
          <template #header
            ><div class="card-header">
              <strong>最近一次结果</strong><ui-tag v-if="result.kind" effect="plain" round>{{ templateNames[result.kind] }}</ui-tag>
            </div></template
          >
          <ui-alert v-if="result.error" title="发送失败" :description="result.error" type="error" :closable="false" show-icon />
          <template v-else>
            <ui-descriptions :column="1" border>
              <ui-descriptions-item label="消息编号"
                ><code>{{ result.messageId }}</code></ui-descriptions-item
              >
              <ui-descriptions-item label="解析状态">{{ parseStateText(result) }}</ui-descriptions-item>
              <ui-descriptions-item v-if="result.rawDetail?.parseError" label="失败原因">{{
                result.rawDetail.parseError
              }}</ui-descriptions-item>
              <ui-descriptions-item label="标准消息"
                ><span v-if="result.rawDetail?.standardMessage" class="result-msg-type"
                  ><span>{{ messageTypeLabel(result.rawDetail.standardMessage.messageType) }}</span
                  ><code>{{ result.rawDetail.standardMessage.messageType }}</code></span
                ><template v-else>{{ result.state === 'pending' ? '等待处理' : '未生成' }}</template></ui-descriptions-item
              >
              <ui-descriptions-item label="关联告警">{{
                result.alarms?.length
                  ? `${result.alarms.length} 条 · ${alarmType(result.alarms[0].alarmType)}`
                  : result.state === 'pending'
                    ? '确认中'
                    : '本次发送后暂无'
              }}</ui-descriptions-item>
            </ui-descriptions>
            <p v-if="result.note" class="muted-text top-gap">结果读取未完成：{{ result.note }}</p>
            <pre class="result-json">{{ pretty(resultDetail(result)) }}</pre>
          </template>
        </ui-card>
      </aside>
    </div>

    <ui-card v-else v-loading="loading" shadow="never" class="surface-card loading-card"
      ><ui-empty :description="loading ? '正在准备当前租户的测试设备…' : '尚未准备模拟资源，点击“准备测试设备”后开始平台标准协议调试。'"
    /></ui-card>

    <ui-card v-if="protocolReleases.length" shadow="never" class="surface-card top-gap">
      <template #header>
        <div class="card-header">
          <span>已上传协议包在线解码测试（方案 A）</span>
          <ui-select
            v-model="selectedProtocolKey"
            :disabled="protocolTesting"
            @change="protocolPreviewResult = null"
            placeholder="选择协议包版本"
            style="width: 300px"
          >
            <ui-option v-for="item in protocolReleases" :key="item.key" :value="item.key" :label="item.label" />
          </ui-select>
        </div>
      </template>
      <div v-if="selectedProtocolFaultCodes.length" class="muted-text" style="margin-bottom: 10px">
        故障码词典：{{ selectedProtocolFaultCodes.map(([k, v]) => `${k}=${v}`).join('；') }}
      </div>
      <p v-if="selectedProtocolRelease?.payloadFormat?.toLowerCase() === 'hex'">
        单行直接解码，多行按同一连接依次拆帧。依次输入报警帧与正常帧，可核对各部件告警标志由 true 变为 false。预览不写入业务告警。
      </p>
      <ui-input v-model="protocolPayload" type="textarea" :rows="5" placeholder="输入原始 JSON 或十六进制报文" />
      <div class="top-gap">
        <ui-button
          v-permission="'POST /api/v2/protocols/:id/releases/:version/preview'"
          type="primary"
          :loading="protocolTesting"
          @click="runProtocolPreview"
          >执行协议包解码测试</ui-button
        >
      </div>
      <pre v-if="protocolPreviewResult" class="result-json top-gap">{{ pretty(protocolPreviewResult) }}</pre>
    </ui-card>
  </div>
</template>

<style scoped>
.test-device-hint {
  flex: 1 1 320px;
  margin: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.test-device-layout {
  display: grid;
  grid-template-columns: minmax(0, 1.45fr) minmax(300px, 0.75fr);
  gap: 16px;
  align-items: start;
}
.test-device-workbench,
.test-device-side {
  display: grid;
  gap: 16px;
  min-width: 0;
}
.test-device-view code {
  overflow-wrap: anywhere;
  word-break: break-word;
}
.test-device-summary {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 10px;
  margin-bottom: 16px;
}
.test-device-summary > div {
  min-width: 0;
  padding: 13px;
  border-radius: 0.625rem;
  background: var(--surface-muted);
}
.test-device-summary span,
.test-device-summary small,
.credential-box span {
  display: block;
  color: var(--text-muted);
  font-size: 12px;
}
.test-device-summary strong {
  display: block;
  margin: 7px 0 3px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 14px;
}
.credential-box {
  display: grid;
  gap: 6px;
  padding: 12px;
  border: 1px solid var(--warning);
  border-radius: 0.625rem;
  background: var(--surface-muted);
}
.credential-box code {
  overflow-wrap: anywhere;
  color: var(--warning-text);
}
.template-switcher {
  display: flex;
  gap: 7px;
  flex-wrap: wrap;
  margin-bottom: 11px;
}
.template-switcher button {
  min-height: 30px;
  padding: 0 13px;
  border: 1px solid var(--border);
  border-radius: 999px;
  color: var(--text-muted);
  background: var(--surface);
  cursor: pointer;
  font-size: 13px;
}
.template-switcher button:hover,
.template-switcher button.active {
  border-color: var(--primary);
  color: var(--text);
  background: var(--primary-soft);
}
.template-editor {
  padding: 0;
  background: var(--code-bg);
  border-color: var(--code-border);
  border-radius: 0.625rem;
  overflow: hidden;
}
.template-editor :deep(textarea) {
  min-height: 330px;
  padding: 13px;
  color: var(--code-text);
  background: var(--code-bg);
  border: 0;
  border-radius: 0;
  font:
    12px/1.65 'SFMono-Regular',
    Consolas,
    monospace;
}
.template-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 12px;
}
.template-actions span {
  color: var(--text-muted);
  font-size: 12px;
}
.quick-send-grid {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 10px;
}
.quick-send {
  min-height: 74px;
  padding: 13px;
  display: grid;
  gap: 5px;
  text-align: left;
  border: 1px solid var(--border-strong);
  border-radius: 0.625rem;
  background: var(--surface-inset);
  color: var(--text);
  cursor: pointer;
}
.quick-send:hover:not(:disabled) {
  border-color: var(--primary);
  box-shadow: 0 2px 8px color-mix(in srgb, var(--primary) 12%, transparent);
}
.quick-send:disabled {
  cursor: not-allowed;
  opacity: 0.58;
}
.quick-send strong {
  color: var(--text-strong);
  font-size: 13px;
}
.quick-send small {
  color: var(--text-muted);
  font-size: 12px;
}
.quick-send.normal {
  border-left: 3px solid var(--success);
}
.quick-send.danger {
  border-left: 3px solid var(--danger);
}
.quick-send.warning {
  border-left: 3px solid var(--warning);
}
.quick-send.event {
  border-left: 3px solid var(--primary);
}
.send-history-item {
  min-height: 58px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  border-bottom: 1px solid var(--border);
}
.send-history-item:last-child {
  border-bottom: 0;
}
.send-history-item strong,
.send-history-item small {
  display: block;
}
.send-history-item small {
  max-width: 190px;
  margin-top: 3px;
  overflow: hidden;
  color: var(--text-muted);
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
}
.result-msg-type {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
}
.result-msg-type code {
  white-space: nowrap;
  font-size: 12px;
  padding: 1px 6px;
  border-radius: var(--radius-xs);
  background: var(--surface-inset);
  border: 1px solid var(--border);
  color: var(--text-secondary);
}
.result-json {
  max-height: 300px;
  margin-top: 13px;
}
.loading-card {
  min-height: 300px;
  display: grid;
  place-items: center;
}
@media (max-width: 1050px) {
  .test-device-layout {
    grid-template-columns: 1fr;
  }
  .test-device-side {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .result-card {
    grid-column: 1 / -1;
  }
}
@media (max-width: 640px) {
  .test-device-summary,
  .quick-send-grid,
  .test-device-side {
    grid-template-columns: 1fr;
  }
  .test-device-summary strong {
    font-size: 13px;
  }
  .template-editor :deep(textarea) {
    min-height: 270px;
  }
  .send-history-item small {
    max-width: 150px;
  }
}
</style>
