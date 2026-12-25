<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api, isAbort } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { can } from '../permissions'
import { UiMessage, UiMessageBox } from '../ui/feedback.js'

const config = ref(null)
const form = reactive({
  baseUrl: '',
  model: '',
  apiKey: '',
  clearAPIKey: false,
  dimensions: 1024,
  batchSize: 16,
  queryInstruction: '',
  timeoutSeconds: 60
})
const loading = ref(false)
const saving = ref(false)
const testing = ref(false)
const loadError = ref('')
const error = ref('')
const result = ref(null)
const canRead = computed(() => can('GET /api/v1/ai/embedding-config'))
const canSave = computed(() => can('PUT /api/v1/ai/embedding-config'))
const canTest = computed(() => can('POST /api/v1/ai/embedding-test'))
const busy = computed(() => loading.value || saving.value || testing.value)
const fingerprint = computed(() => JSON.stringify(candidateFields()))
const loader = useListLoader(loading)

function candidateFields() {
  return {
    baseUrl: form.baseUrl.trim(),
    model: form.model.trim(),
    apiKey: form.apiKey.trim(),
    clearAPIKey: form.clearAPIKey,
    dimensions: Number(form.dimensions),
    batchSize: Number(form.batchSize),
    queryInstruction: form.queryInstruction.trim(),
    timeoutSeconds: Number(form.timeoutSeconds)
  }
}

function candidate() {
  error.value = ''
  const body = candidateFields()
  if (!body.baseUrl || !body.model) {
    error.value = '请填写 Embedding 服务地址和模型名称'
    return null
  }
  try {
    const url = new URL(body.baseUrl)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw new Error()
  } catch {
    error.value = '请填写不含凭据和查询参数的 HTTP 或 HTTPS API 地址'
    return null
  }
  if (
    !Number.isSafeInteger(body.dimensions) ||
    body.dimensions <= 0 ||
    !Number.isSafeInteger(body.batchSize) ||
    body.batchSize <= 0 ||
    !Number.isSafeInteger(body.timeoutSeconds) ||
    body.timeoutSeconds <= 0
  ) {
    error.value = '向量维度、每批分片数和超时秒数必须为正整数'
    return null
  }
  if (body.clearAPIKey && body.apiKey) {
    error.value = '清除密钥时请先留空接口密钥'
    return null
  }
  return { body, fingerprint: fingerprint.value }
}

// The vector service deployed with the platform needs no API key.
const bundled = computed(() => config.value?.bundled || null)
const usingBundled = computed(() => Boolean(bundled.value) && form.baseUrl.trim().replace(/\/$/, '') === bundled.value.baseUrl)
// Reranking is deployment configuration (IOT_RERANK_URL), shown read-only.
const rerank = computed(() => config.value?.rerank || null)
function useBundled() {
  if (!bundled.value) return
  Object.assign(form, {
    baseUrl: bundled.value.baseUrl,
    model: bundled.value.model,
    dimensions: bundled.value.dimensions,
    queryInstruction: '',
    apiKey: '',
    clearAPIKey: Boolean(config.value?.apiKeyConfigured)
  })
}

function sync(value) {
  config.value = value
  Object.assign(form, {
    baseUrl: value.baseUrl || '',
    model: value.model || '',
    dimensions: value.dimensions || 1024,
    batchSize: value.batchSize || 16,
    queryInstruction: value.queryInstruction || '',
    timeoutSeconds: value.timeoutSeconds || 60,
    apiKey: '',
    clearAPIKey: false
  })
}

async function load() {
  if (!canRead.value) return
  loadError.value = ''
  try {
    sync(await loader.run(signal => api('/api/v1/ai/embedding-config', { signal })))
  } catch (cause) {
    if (!isAbort(cause)) loadError.value = cause.message || 'Embedding 配置读取失败'
  }
}

async function testConnection() {
  if (!canTest.value || busy.value) return
  const value = candidate()
  if (!value) return
  testing.value = true
  result.value = null
  try {
    const response = await api('/api/v1/ai/embedding-test', { method: 'POST', body: JSON.stringify(value.body) })
    if (value.fingerprint !== fingerprint.value) return
    result.value = { ...response, fingerprint: value.fingerprint }
    if (!response.success) error.value = response.error || response.message || 'Embedding API 连接测试失败'
  } catch (cause) {
    if (value.fingerprint === fingerprint.value) error.value = cause.message || 'Embedding API 连接测试失败'
  } finally {
    testing.value = false
  }
}

// 与后端索引签名一致：服务地址、模型、维度或查询指令变化都会生成新的向量空间并重建知识索引。
function indexAffectingChanges(body) {
  const current = config.value
  if (!current?.model) return []
  const changes = []
  if (body.baseUrl.replace(/\/+$/, '') !== String(current.baseUrl || '').replace(/\/+$/, '')) changes.push('服务地址')
  if (body.model !== (current.model || '')) changes.push('模型')
  if (body.dimensions !== Number(current.dimensions || 0)) changes.push('向量维度')
  if (body.queryInstruction !== (current.queryInstruction || '').trim()) changes.push('查询向量指令')
  return changes
}

async function confirmRebuild(changes) {
  if (!changes.length) return true
  try {
    await UiMessageBox.confirm(
      `本次修改了${changes.join('、')}，保存后将按新配置重建全部已入库知识的索引，耗时与文档数量有关，进度可在知识库查看。重建期间继续使用旧索引检索，全部成功后才切换；失败时保留旧索引。`,
      '确认重建知识索引',
      { confirmButtonText: '保存并重建', cancelButtonText: '取消' }
    )
    return true
  } catch {
    return false
  }
}

async function save() {
  if (!canSave.value || busy.value) return
  const value = candidate()
  if (!value) return
  if (!(await confirmRebuild(indexAffectingChanges(value.body)))) return
  if (busy.value) return
  saving.value = true
  try {
    const response = await api('/api/v1/ai/embedding-config', { method: 'PUT', body: JSON.stringify(value.body) })
    sync(response)
    result.value = null
    UiMessage.success('Embedding 配置已保存；知识库将按当前配置建立索引')
  } catch (cause) {
    error.value = cause.message || 'Embedding 配置保存失败'
  } finally {
    saving.value = false
  }
}

watch(fingerprint, () => {
  if (result.value && result.value.fingerprint !== fingerprint.value) result.value = null
})
onMounted(load)
onBeforeUnmount(loader.cancel)
</script>

<template>
  <div class="embedding-layout" v-loading="loading">
    <ui-card class="surface-card embedding-config" shadow="never">
      <template #header
        ><div class="card-header">
          <div>
            <strong>知识库 Embedding 配置</strong>
            <small>将知识分片转换为向量并存入 PostgreSQL / pgvector</small>
          </div>
          <ui-button v-if="canRead" size="small" plain :loading="loading" :disabled="saving || testing" @click="load">刷新配置</ui-button>
        </div></template
      >
      <ui-alert v-if="loadError" class="embedding-alert" :title="loadError" type="error" :closable="false" show-icon />
      <ui-form label-position="top" :model="form" :disabled="busy || (!canSave && !canTest) || Boolean(loadError)">
        <div class="embedding-grid">
          <ui-form-item label="服务地址"
            ><ui-input v-model="form.baseUrl" placeholder="本地服务地址，或 https://API 服务地址/v1"
          /></ui-form-item>
          <ui-form-item label="模型名称"><ui-input v-model="form.model" placeholder="填写服务支持的向量模型名称" /></ui-form-item>
        </div>
        <div class="embedding-key-row">
          <ui-form-item label="接口密钥"
            ><ui-input
              v-model="form.apiKey"
              type="password"
              show-password
              autocomplete="off"
              :disabled="form.clearAPIKey"
              placeholder="外部 API 填写 API Key；留空沿用已保存的密钥"
          /></ui-form-item>
          <div class="embedding-key-meta">
            <span>{{
              usingBundled
                ? '本地向量服务无需接口密钥'
                : config?.apiKeyConfigured
                  ? '已保存密钥（留空沿用）'
                  : '尚未保存接口密钥'
            }}</span>
            <ui-checkbox v-if="config?.apiKeyConfigured" v-model="form.clearAPIKey">保存时清除密钥</ui-checkbox>
          </div>
        </div>
        <div class="embedding-numbers">
          <ui-form-item label="向量维度"><ui-input-number v-model="form.dimensions" :min="1" :step="1" /></ui-form-item
          ><ui-form-item label="每批分片数"><ui-input-number v-model="form.batchSize" :min="1" :step="1" /></ui-form-item
          ><ui-form-item label="调用超时（秒）"><ui-input-number v-model="form.timeoutSeconds" :min="1" :step="1" /></ui-form-item>
        </div>
        <details class="embedding-advanced" :open="Boolean(form.queryInstruction)">
          <summary>高级：查询向量指令（可选）</summary>
          <ui-form-item label="查询前缀指令"
            ><ui-input
              v-model="form.queryInstruction"
              type="textarea"
              :rows="2"
              placeholder="模型要求查询前缀时填写；文档分片不附加此指令"
          /></ui-form-item>
        </details>
        <div class="embedding-actions">
          <small>{{ canSave ? '可直接保存，连接测试为可选操作' : '当前账号仅可查看配置' }}</small>
          <div>
            <ui-button v-if="canTest" plain :loading="testing" :disabled="busy || Boolean(loadError)" @click="testConnection"
              >测试连接</ui-button
            ><ui-button v-if="canSave" type="primary" :loading="saving" :disabled="busy || Boolean(loadError)" @click="save"
              >保存配置</ui-button
            >
          </div>
        </div>
      </ui-form>
      <ui-alert v-if="error" class="embedding-result" :title="error" type="error" :closable="false" show-icon />
      <div v-if="result" class="embedding-result">
        <ui-tag :type="result.success ? 'success' : 'danger'" size="small">{{ result.success ? '连接测试通过' : '连接测试失败' }}</ui-tag
        ><span v-if="result.success">返回 {{ result.dimensions }} 维向量</span
        ><span v-if="result.latencyMs != null">耗时 {{ result.latencyMs }} ms</span><small>{{ result.message }}</small>
      </div>
    </ui-card>

    <ui-card class="surface-card embedding-side" shadow="never">
      <template #header
        ><div class="embedding-side-title"><strong>服务状态</strong><small>向量计算与检索重排运行概览</small></div></template
      >
      <div v-if="config && !loadError" class="embedding-status-list">
        <div class="embedding-status-item">
          <div class="embedding-status-head">
            <strong>向量计算</strong>
            <ui-tag :type="config.local ? 'success' : 'info'" size="small" effect="light">{{
              config.local ? '本地服务' : '外部 API'
            }}</ui-tag>
          </div>
          <p v-if="bundled" class="embedding-status-metric">{{ bundled.model }} · {{ bundled.dimensions }} 维</p>
          <small>{{ bundled ? '随平台部署，无需接口密钥' : '当前使用外部向量 API（IOT_EMBEDDING_URL）' }}</small>
          <ui-button
            v-if="bundled && canSave && !usingBundled"
            size="small"
            plain
            class="embedding-switch-btn"
            :disabled="busy"
            @click="useBundled"
            >切换为本地向量服务</ui-button
          >
        </div>
        <div v-if="rerank" class="embedding-status-item">
          <div class="embedding-status-head">
            <strong>检索重排</strong>
            <ui-tag :type="rerank.enabled ? 'success' : 'warning'" size="small" effect="light">{{
              !rerank.enabled ? '未启用' : rerank.local ? '本地服务' : '外部 API'
            }}</ui-tag>
          </div>
          <p v-if="rerank.enabled && (rerank.model || rerank.baseUrl)" class="embedding-status-metric">
            {{ rerank.model || rerank.baseUrl }}
          </p>
          <small>{{
            rerank.enabled
              ? '按相关性对候选分片重排（IOT_RERANK_URL，修改后重启生效）'
              : '按向量与关键词得分排序，可在部署中配置 IOT_RERANK_URL 启用'
          }}</small>
        </div>
      </div>
      <div class="embedding-rebuild-note">
        <strong>索引重建说明</strong>
        <small>修改服务地址、模型、维度或查询指令会重建知识索引，保存前将二次确认，重建期间不影响旧索引检索。</small>
      </div>
    </ui-card>
  </div>
</template>

<style scoped>
.embedding-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(280px, 330px);
  gap: 16px;
  align-items: start;
  min-width: 0;
}
.embedding-config,
.embedding-side {
  min-width: 0;
}
.embedding-alert {
  margin-bottom: var(--space-3);
}
.embedding-config :deep(.ui-form-item) {
  margin-bottom: 0;
  min-width: 0;
}
.embedding-config :deep(.ui-input),
.embedding-config :deep(.ui-input-number) {
  min-width: 0;
  width: 100%;
}
.embedding-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 14px;
}
.embedding-key-row {
  display: grid;
  gap: 6px;
  margin-bottom: 14px;
}
.embedding-key-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  color: var(--text-muted);
  font-size: 12px;
}
.embedding-numbers {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  margin-bottom: 14px;
}
.embedding-advanced {
  margin-bottom: 14px;
  padding: 8px 12px;
  background: var(--surface-sunken);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.embedding-advanced summary {
  cursor: pointer;
  color: var(--text-secondary);
  font-size: 12px;
  font-weight: var(--font-weight-medium);
}
.embedding-advanced[open] summary {
  margin-bottom: 10px;
}
.embedding-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}
.embedding-actions small {
  color: var(--text-muted);
  font-size: 12px;
}
.embedding-actions > div {
  display: flex;
  gap: 8px;
}
.embedding-result {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 12px;
  font-size: 12px;
}
.embedding-side-title {
  display: grid;
  gap: 3px;
}
.embedding-side-title small {
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 400;
}
.embedding-status-list {
  display: grid;
  gap: 12px;
}
.embedding-status-item {
  display: grid;
  gap: 4px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
}
.embedding-status-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.embedding-status-head strong {
  font-size: 13px;
  color: var(--text-strong);
}
.embedding-status-metric {
  margin: 2px 0 0;
  color: var(--primary-text);
  font-size: 13px;
  font-weight: var(--font-weight-semibold);
  word-break: break-all;
}
.embedding-status-item small,
.embedding-rebuild-note small {
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.embedding-switch-btn {
  justify-self: start;
  margin-top: 6px;
}
.embedding-rebuild-note {
  display: grid;
  gap: 4px;
  margin-top: 12px;
}
.embedding-rebuild-note strong {
  font-size: 12px;
  color: var(--text-secondary);
}
@media (max-width: 980px) {
  .embedding-layout {
    grid-template-columns: 1fr;
  }
}
@media (max-width: 600px) {
  .embedding-grid,
  .embedding-numbers {
    grid-template-columns: 1fr;
  }
  .embedding-actions {
    align-items: stretch;
    flex-direction: column;
  }
  .embedding-actions > div :deep(.ui-button) {
    flex: 1;
  }
}
</style>
