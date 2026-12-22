<script setup>
import { ref } from 'vue'
import { api, notifyError } from '../api'
import { UiMessage } from '../ui/feedback'

const props = defineProps({
  productId: { type: String, default: '' }
})
const emit = defineEmits(['saved', 'busy'])

const file = ref(null)
const publish = ref(true)
const uploading = ref(false)
const error = ref('')

function onPick(event) {
  error.value = ''
  file.value = event.target?.files?.[0] || null
}

async function submit() {
  if (!file.value) {
    error.value = '请选择使用 proto-pack 打包的 .zip 协议包文件'
    return
  }
  uploading.value = true
  error.value = ''
  emit('busy', true)
  try {
    const body = new FormData()
    body.append('package', file.value)
    body.append('publish', publish.value ? 'true' : 'false')
    if (props.productId && publish.value) {
      body.append('productId', props.productId)
    }
    const result = await api('/api/v2/protocols/packages', { method: 'POST', body })
    UiMessage.success(`协议包 ${result.definition?.name || result.release?.protocolId} @ ${result.release?.version} 已上传并校验通过`)
    emit('saved', result)
  } catch (cause) {
    error.value = cause?.message || '协议包上传失败'
    notifyError(cause)
  } finally {
    uploading.value = false
    emit('busy', false)
  }
}
</script>

<template>
  <div class="pkg-upload">
    <p class="pkg-hint">
      使用 <code>pkg/protocolsdk</code> 编写协议，并在本地执行
      <code>go run ./cmd/proto-pack -src ./your-protocol -out ./protocol.zip</code>
      生成预编译协议包后上传。平台会自动校验 manifest.json、二进制 SHA256 与内置样例，并探测常驻 Worker 模式。
    </p>
    <ui-alert v-if="error" :title="error" type="error" :closable="false" />
    <ui-form label-position="top">
      <ui-form-item label="预编译协议包（.zip）" required>
        <input type="file" accept=".zip" :disabled="uploading" @change="onPick" />
        <small v-if="file" class="pkg-file">{{ file.name }}（{{ (file.size / 1024).toFixed(1) }} KB）</small>
      </ui-form-item>
      <ui-form-item>
        <ui-checkbox v-model="publish" :disabled="uploading">校验通过后立即发布（产品可直接选用）</ui-checkbox>
      </ui-form-item>
    </ui-form>
    <div class="pkg-actions">
      <ui-button type="primary" :loading="uploading" :disabled="!file || uploading" @click="submit">
        {{ uploading ? '正在校验并安装…' : '上传并校验协议包' }}
      </ui-button>
    </div>
  </div>
</template>

<style scoped>
.pkg-upload {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.pkg-hint {
  margin: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: 1.6;
}
.pkg-file {
  display: block;
  margin-top: var(--space-1);
  color: var(--text-muted);
}
.pkg-actions {
  display: flex;
  justify-content: flex-end;
}
</style>
