<script setup>
import { can } from '../permissions'
import { aiProviderOptions as providerOptions } from '../presentation'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { UiMessage } from '../ui/feedback.js'
import { api, apiAll, isAbort } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { useUnsavedGuard } from '../composables/unsavedGuard.js'
import AiWorkflowRuns from '../components/AiWorkflowRuns.vue'
import AiRunHistory from '../components/AiRunHistory.vue'
import EmbeddingConfig from '../components/EmbeddingConfig.vue'

const emit = defineEmits(['navigate'])
// 对话模型、向量服务和运行监控分页显示，避免一页堆叠全部配置与记录。
const hasChat = computed(() => can('menu:ai') || can('menu:inspection'))
const tab = ref(hasChat.value ? 'chat' : 'embedding')

const runtime = ref({
  items: [],
  active: { id: 'disabled', name: '未启用', enabled: false },
  config: null,
  healthy: false,
  healthMessage: '正在读取模型服务状态'
})
const loading = ref(false)
const testing = ref(false)
const applying = ref(false)
const loadError = ref('')
const providerError = ref('')
const testResult = ref(null)
const providerForm = reactive({
  provider: 'deepseek',
  baseUrl: 'https://api.deepseek.com',
  model: 'deepseek-chat',
  apiKey: '',
  maxTokens: 2048
})
const loader = useListLoader(loading)

const capabilityLabels = {
  chat: '对话',
  'alarm-analysis': '告警研判',
  'rule-draft': '规则草稿',
  'json-output': 'JSON 输出',
  fallback: '降级响应'
}
const capabilities = [
  { title: '智能告警研判', description: '告警详情中的风险分析、原因判断和人工处置建议。', page: 'alarms', label: '告警中心' },
  { title: '智能助手对话', description: '通过受控工具查询设备、告警、趋势和运维知识。', page: 'ai', label: '智能助手' },
  { title: '智能巡检', description: '生成设备健康巡检结论，并标记数据局限和优先处理设备。', page: 'inspection', label: '智能巡检' },
  { title: '告警规则草稿', description: '根据自然语言生成待人工复核的自动化规则草稿。', page: 'rules', label: '告警规则' }
]

const isAdmin = computed(() => can(['PUT /api/v1/ai/providers/config', 'POST /api/v1/ai/providers/test']))
const selectedProviderOption = computed(() => providerOptions.find(item => item.id === providerForm.provider) || providerOptions[0])
const activeProvider = computed(() => runtime.value.config?.provider || runtime.value.active?.id || 'disabled')
const activeProviderName = computed(
  () => providerOptions.find(item => item.id === activeProvider.value)?.label || runtime.value.active?.name || '未配置'
)
const activeModel = computed(() => runtime.value.config?.model || runtime.value.active?.model || '未设置')
const activeStatusType = computed(() => (runtime.value.healthy ? 'success' : activeProvider.value === 'disabled' ? 'info' : 'warning'))
const activeStatusLabel = computed(() => (runtime.value.healthy ? '连接正常' : runtime.value.healthMessage || '连接异常'))
const busy = computed(() => testing.value || applying.value)
const candidateFingerprint = computed(() =>
  [
    providerForm.provider.trim(),
    providerForm.baseUrl.trim(),
    providerForm.model.trim(),
    providerForm.apiKey.trim(),
    providerForm.maxTokens
  ].join('\u0000')
)

function providerLabel(provider) {
  return providerOptions.find(item => item.id === provider)?.label || (provider === 'disabled' ? '未启用' : provider) || '未配置'
}

function providerDescription(item) {
  return providerOptions.find(option => option.id === item?.id)?.description || item?.description || '模型服务插件'
}

function capabilityLabel(value) {
  return capabilityLabels[value] || '扩展能力'
}

// 记录最近一次从服务端同步到表单的内容；用户改过表单后，“刷新状态”只更新上方生效配置，不覆盖正在编辑的内容。
const syncedFingerprint = ref('')
const providerDirty = computed(() => syncedFingerprint.value !== '' && candidateFingerprint.value !== syncedFingerprint.value)
useUnsavedGuard(() => isAdmin.value && providerDirty.value)

function syncProviderForm(value, force = false) {
  const config = value?.config
  if (!config) return
  if (!force && providerDirty.value) return
  if (providerOptions.some(item => item.id === config.provider)) providerForm.provider = config.provider
  providerForm.baseUrl = config.baseUrl || providerForm.baseUrl
  providerForm.model = config.model || providerForm.model
  providerForm.maxTokens = config.maxTokens || 2048
  providerForm.apiKey = ''
  syncedFingerprint.value = candidateFingerprint.value
}

function providerChanged(provider) {
  if (provider === 'deepseek') {
    if (!providerForm.baseUrl.includes('api.deepseek.com')) providerForm.baseUrl = 'https://api.deepseek.com'
    if (!providerForm.model.startsWith('deepseek')) providerForm.model = 'deepseek-chat'
    return
  }
  if (providerForm.baseUrl.includes('api.deepseek.com')) providerForm.baseUrl = ''
  if (providerForm.model.startsWith('deepseek')) providerForm.model = ''
}

async function loadRuntime() {
  loadError.value = ''
  try {
    const value = await loader.run(signal => apiAll('/api/v1/ai/providers', { signal }))
    runtime.value = value
    syncProviderForm(value)
  } catch (error) {
    if (!isAbort(error)) loadError.value = error.message || '模型服务状态读取失败'
  }
}

function candidateConfig() {
  providerError.value = ''
  const provider = providerForm.provider.trim()
  const baseUrl = providerForm.baseUrl.trim()
  const model = providerForm.model.trim()
  const apiKey = providerForm.apiKey.trim()
  const maxTokens = Number(providerForm.maxTokens)
  if (!provider || !baseUrl || !model) {
    providerError.value = '请填写模型来源、服务地址和模型名称'
    return null
  }
  if (provider === 'deepseek' && !apiKey && (activeProvider.value !== provider || !runtime.value.config?.apiKeyConfigured)) {
    providerError.value = '切换到 DeepSeek 时必须填写 API Key'
    return null
  }
  if (!Number.isSafeInteger(maxTokens) || maxTokens < 128 || maxTokens > 8192) {
    providerError.value = '最大输出词元必须在 128 到 8192 之间'
    return null
  }
  const body = { provider, baseUrl, model, maxTokens }
  if (apiKey) body.apiKey = apiKey
  return { body, fingerprint: [provider, baseUrl, model, apiKey, maxTokens].join('\u0000') }
}

async function testProviderConfig() {
  if (!isAdmin.value || busy.value) return
  const candidate = candidateConfig()
  if (!candidate) return
  testing.value = true
  testResult.value = null
  try {
    const result = await api('/api/v1/ai/providers/test', { method: 'POST', body: JSON.stringify(candidate.body) })
    testResult.value = { ...result, fingerprint: candidate.fingerprint }
    if (!result.success) {
      providerError.value = result.error || '模型服务测试失败，请检查地址、模型和接口密钥'
      return
    }
    UiMessage.success('配置测试通过。确认无误后可点击“保存配置”')
  } catch (error) {
    providerError.value = error.message || '模型服务测试失败'
  } finally {
    testing.value = false
  }
}

async function applyProviderConfig() {
  if (!isAdmin.value || busy.value) return
  const candidate = candidateConfig()
  if (!candidate) return
  applying.value = true
  providerError.value = ''
  try {
    const result = await api('/api/v1/ai/providers/config', { method: 'PUT', body: JSON.stringify(candidate.body) })
    syncProviderForm({ config: result }, true)
    await loadRuntime()
    testResult.value = null
    UiMessage.success(`已应用${providerLabel(candidate.body.provider)}，配置已保存`)
  } catch (error) {
    providerError.value = error.message || '模型服务保存失败'
  } finally {
    applying.value = false
  }
}

watch(candidateFingerprint, () => {
  if (testResult.value && testResult.value.fingerprint !== candidateFingerprint.value) {
    testResult.value = null
  }
})

onMounted(() => {
  if (hasChat.value) void loadRuntime()
})
</script>

<template>
  <div class="ai-management-page">
    <div v-if="hasChat" class="ai-active-provider" v-loading="loading">
      <div class="ai-active-provider-heading">
        <span>当前生效配置</span><ui-tag :type="activeStatusType" effect="light">{{ activeStatusLabel }}</ui-tag>
      </div>
      <div class="ai-active-provider-main">
        <strong>{{ activeProviderName }}</strong
        ><span>{{ activeModel }}</span>
      </div>
      <small v-if="runtime.config?.baseUrl">{{ runtime.config.baseUrl }}</small>
      <div class="ai-active-provider-footer">
        <span>{{ activeProvider === 'disabled' ? '尚未配置模型' : `最大输出长度 ${runtime.config?.maxTokens || 2048} tokens` }}</span
        ><ui-button size="small" plain :loading="loading" @click="loadRuntime">刷新状态</ui-button>
      </div>
    </div>

    <ui-alert v-if="loadError" :title="loadError" type="error" :closable="false" show-icon
      ><ui-button plain size="small" @click="loadRuntime">重新加载</ui-button></ui-alert
    >

    <ui-tabs v-model="tab">
      <ui-tab-pane v-if="hasChat" name="chat" label="对话模型">
        <div class="ai-management-grid">
          <ui-card shadow="never" class="surface-card ai-provider-config">
            <template #header
              ><div class="card-header">
                <div><strong>模型服务配置</strong><small>填写配置后直接保存，可选测试连接</small></div>
                <ui-tag v-if="isAdmin" effect="plain">管理员</ui-tag>
              </div></template
            >
            <template v-if="isAdmin">
              <ui-form label-position="top" :model="providerForm" :disabled="busy">
                <section class="config-section">
                  <div class="config-section-heading">
                    <span>01</span>
                    <div><strong>选择模型来源</strong><small>默认使用 DeepSeek，也可连接其他 OpenAI 兼容 API</small></div>
                  </div>
                  <ui-form-item label="模型来源"
                    ><ui-select v-model="providerForm.provider" class="provider-select" @change="providerChanged"
                      ><ui-option v-for="item in providerOptions" :key="item.id" :label="item.label" :value="item.id" /></ui-select
                  ></ui-form-item>
                  <p class="provider-description">{{ selectedProviderOption.description }}</p>
                </section>
                <section class="config-section">
                  <div class="config-section-heading">
                    <span>02</span>
                    <div><strong>填写连接信息</strong><small>地址必须能从平台服务器访问</small></div>
                  </div>
                  <ui-form-item label="服务地址"
                    ><ui-input
                      v-model="providerForm.baseUrl"
                      :placeholder="providerForm.provider === 'deepseek' ? 'https://api.deepseek.com' : 'https://API 服务地址/v1'"
                  /></ui-form-item>
                  <p v-if="providerForm.provider === 'openai-compatible'" class="provider-field-hint">
                    填写 API 服务提供方的兼容地址，通常以 /v1 结尾。
                  </p>
                  <ui-form-item class="cloud-key-field" label="接口密钥"
                    ><ui-input
                      v-model="providerForm.apiKey"
                      type="password"
                      show-password
                      autocomplete="off"
                      placeholder="填写 API Key；留空沿用已保存的密钥"
                  /></ui-form-item>
                  <p v-if="runtime.config?.apiKeyConfigured && providerForm.provider === activeProvider" class="provider-field-hint">
                    已保存密钥，留空测试或保存会继续使用。
                  </p>
                </section>
                <section class="config-section">
                  <div class="config-section-heading">
                    <span>03</span>
                    <div><strong>设置模型与输出</strong><small>选择实际可用的模型，设置助手回复长度</small></div>
                  </div>
                  <div class="config-field-grid">
                    <ui-form-item label="模型名称"
                      ><ui-input
                        v-model="providerForm.model"
                        :placeholder="providerForm.provider === 'deepseek' ? '例如 deepseek-chat' : '填写 API 服务支持的模型名称'"
                    /></ui-form-item>
                    <div>
                      <ui-form-item label="最大输出词元"
                        ><ui-input-number v-model="providerForm.maxTokens" :min="128" :max="8192" :step="128" controls-position="right"
                      /></ui-form-item>
                      <p class="provider-field-hint">智能助手单次回复上限，范围 128–8192。</p>
                    </div>
                  </div>
                </section>
                <div class="provider-actions">
                  <span :class="{ ready: testResult?.success }">{{
                    testResult?.success
                      ? '测试通过，点击保存后生效'
                      : providerDirty
                        ? '表单有未保存的修改，刷新状态不会覆盖'
                        : '可直接保存，连接测试为可选操作'
                  }}</span>
                  <div>
                    <ui-button v-if="providerDirty && runtime.config" :disabled="busy" @click="syncProviderForm(runtime, true)"
                      >放弃修改</ui-button
                    ><ui-button v-permission="'POST /api/v1/ai/providers/test'" plain :loading="testing" @click="testProviderConfig"
                      >测试配置</ui-button
                    ><ui-button
                      v-permission="'PUT /api/v1/ai/providers/config'"
                      type="primary"
                      :loading="applying"
                      :disabled="busy"
                      @click="applyProviderConfig"
                      >保存配置</ui-button
                    >
                  </div>
                </div>
              </ui-form>
              <ui-alert v-if="providerError" class="provider-error" :title="providerError" type="error" :closable="false" show-icon />
              <div v-if="testResult" class="provider-test-result" :class="{ success: testResult.success, failed: !testResult.success }">
                <div>
                  <strong>{{ testResult.success ? '配置测试通过' : '配置测试失败' }}</strong
                  ><span v-if="testResult.latencyMs">耗时 {{ testResult.latencyMs }} 毫秒</span>
                </div>
                <p v-if="testResult.answer">{{ testResult.answer }}</p>
                <small v-if="testResult.success">测试只验证连接，点击“保存配置”后才会生效。</small>
              </div>
            </template>
            <div v-else class="provider-viewer-summary">
              <ui-alert title="当前账号可查看模型状态，配置修改仅限管理员。" type="info" :closable="false" show-icon />
            </div>
          </ui-card>

          <ui-card shadow="never" class="surface-card ai-capability-card">
            <template #header
              ><div class="capability-card-title"><strong>智能业务能力</strong><small>保存配置后共同使用当前模型</small></div></template
            >
            <div class="ai-capability-list">
              <div v-for="item in capabilities" :key="item.title" class="ai-capability-item">
                <div>
                  <strong>{{ item.title }}</strong>
                  <p>{{ item.description }}</p>
                </div>
                <ui-button size="small" plain @click="emit('navigate', item.page)">{{ item.label }}</ui-button>
              </div>
            </div>
          </ui-card>
        </div>

        <ui-card shadow="never" class="surface-card ai-provider-list"
          ><ui-collapse
            ><ui-collapse-item title="可用模型服务 · 查看来源与支持能力" name="providers"
              ><ui-table v-loading="loading" :data="runtime.items || []" stripe>
                <ui-table-column label="模型服务" min-width="190"
                  ><template #default="{ row }"
                    ><div class="provider-name">
                      <strong>{{ providerLabel(row.id) }}</strong
                      ><ui-tag v-if="row.id === activeProvider" size="small" type="success" effect="plain">使用中</ui-tag>
                    </div></template
                  ></ui-table-column
                >
                <ui-table-column label="说明" min-width="270"
                  ><template #default="{ row }">{{ providerDescription(row) }}</template></ui-table-column
                >
                <ui-table-column label="默认模型" min-width="150"
                  ><template #default="{ row }">{{ row.defaultModel || '由配置决定' }}</template></ui-table-column
                >
                <ui-table-column label="支持能力" min-width="240"
                  ><template #default="{ row }"
                    ><div class="provider-capabilities">
                      <ui-tag v-for="capability in row.capabilities || []" :key="capability" size="small" effect="plain">{{
                        capabilityLabel(capability)
                      }}</ui-tag>
                    </div></template
                  ></ui-table-column
                >
              </ui-table></ui-collapse-item
            ></ui-collapse
          ></ui-card
        >
      </ui-tab-pane>
      <ui-tab-pane v-if="can('menu:knowledge') && can('GET /api/v1/ai/embedding-config')" name="embedding" label="向量服务">
        <EmbeddingConfig />
      </ui-tab-pane>
      <ui-tab-pane v-if="hasChat && (can('GET /api/v1/ai/runs') || can('GET /api/v1/ai/runs/history'))" name="runs" label="运行监控">
        <div class="ai-runs-pane">
          <AiWorkflowRuns v-if="can('GET /api/v1/ai/runs')" />
          <AiRunHistory v-if="can('GET /api/v1/ai/runs/history')" />
        </div>
      </ui-tab-pane>
    </ui-tabs>
  </div>
</template>

<style scoped>
.ai-runs-pane {
  display: grid;
  gap: 16px;
}
.ai-provider-list {
  margin-top: 16px;
}
.ai-management-page {
  display: grid;
  gap: 16px;
  min-width: 0;
}
.ai-active-provider {
  min-width: 0;
  display: grid;
  gap: 7px;
  padding: 15px 17px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.ai-active-provider-heading,
.ai-active-provider-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  color: var(--text-muted);
  font-size: 12px;
}
.ai-active-provider-main {
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: 10px;
}
.ai-active-provider-main strong {
  color: var(--primary-text);
  font-size: 17px;
}
.ai-active-provider-main span {
  overflow: hidden;
  color: var(--text-strong);
  font-size: 13px;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ai-active-provider small {
  overflow: hidden;
  color: var(--text-secondary);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ai-active-provider-footer {
  padding-top: 3px;
}
.ai-management-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(280px, 330px);
  gap: 16px;
  align-items: start;
}
.ai-provider-config,
.ai-capability-card {
  min-width: 0;
}
.ai-provider-config :deep(.ui-form-item) {
  margin-bottom: 0;
  min-width: 0;
}
.ai-provider-config :deep(.ui-select),
.ai-provider-config :deep(.ui-input),
.ai-provider-config :deep(.ui-input-number) {
  width: 100%;
  min-width: 0;
}
.config-section {
  min-width: 0;
  padding: 3px 0 17px;
  margin-bottom: 17px;
  border-bottom: 1px solid var(--border);
}
.config-section-heading {
  display: flex;
  align-items: start;
  gap: 11px;
  margin-bottom: 14px;
}
.config-section-heading > span {
  flex: none;
  display: grid;
  place-items: center;
  width: 27px;
  height: 27px;
  color: var(--primary-text);
  background: var(--primary-soft);
  border: 1px solid var(--primary-border);
  border-radius: 7px;
  font-size: 12px;
  font-weight: 700;
}
.config-section-heading > div {
  display: grid;
  gap: 2px;
}
.config-section-heading strong {
  color: var(--text-strong);
  font-size: 14px;
}
.config-section-heading small {
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.provider-description,
.provider-field-hint {
  margin: 7px 0 0;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.6;
}
.config-field-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}
.cloud-key-field {
  margin-top: 13px;
}
.provider-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
}
.provider-actions > span {
  color: var(--text-secondary);
  font-size: 12px;
  line-height: 1.5;
}
.provider-actions > span.ready {
  color: var(--success-text);
}
.provider-actions > div {
  flex: none;
  display: flex;
  gap: 8px;
}
.provider-actions :deep(.ui-button) {
  min-width: 94px;
}
.provider-error {
  margin-top: 14px;
}
.provider-test-result {
  margin-top: 14px;
  padding: 12px 14px;
  border: 1px solid;
  border-radius: 8px;
}
.provider-test-result.success {
  background: var(--surface-inset);
  border-color: var(--success-border);
}
.provider-test-result.failed {
  background: var(--surface-inset);
  border-color: var(--danger-border);
}
.provider-test-result > div {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}
.provider-test-result p {
  margin: 8px 0;
  color: var(--text);
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
}
.provider-test-result span,
.provider-test-result small {
  color: var(--text-muted);
  font-size: 12px;
}
.provider-test-result small {
  display: block;
  line-height: 1.5;
}
.ai-capability-list {
  display: grid;
}
.capability-card-title {
  display: grid;
  gap: 3px;
}
.capability-card-title small {
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.ai-capability-item {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 8px;
  align-items: center;
  padding: 13px 0;
  border-bottom: 1px solid var(--border);
}
.ai-capability-item:last-child {
  border-bottom: 0;
}
.ai-capability-item strong {
  color: var(--text-strong);
  font-size: 13px;
}
.ai-capability-item p {
  margin: 3px 0 0;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.ai-provider-list :deep(.ui-collapse-item__trigger) {
  font-weight: 600;
}
.provider-name {
  display: flex;
  align-items: center;
  gap: 6px;
}
.provider-capabilities {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
@media (max-width: 980px) {
  .ai-management-grid {
    grid-template-columns: 1fr;
  }
}
@media (max-width: 560px) {
  .config-field-grid {
    grid-template-columns: 1fr;
    gap: 13px;
  }
  .provider-actions {
    flex-direction: column;
    align-items: stretch;
  }
  .provider-actions > div {
    width: 100%;
  }
  .provider-actions :deep(.ui-button) {
    flex: 1;
    min-width: 0;
  }
  .ai-capability-item {
    grid-template-columns: minmax(0, 1fr);
  }
  .ai-capability-item :deep(.ui-button) {
    justify-self: start;
  }
}
</style>
