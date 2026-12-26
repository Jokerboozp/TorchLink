<script setup>
import { computed, ref, watch } from 'vue'
import { Video } from '@lucide/vue'
import { api, isAbort } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { can } from '../permissions'
import CameraPlayer from './CameraPlayer.vue'

const props = defineProps({
  alarm: { type: Object, required: true },
  compact: { type: Boolean, default: false },
  autoPlay: { type: Boolean, default: true }
})

const emit = defineEmits(['snapshot-saved'])

const loading = ref(false)
const loader = useListLoader(loading)
const items = ref([])
const mediaConfigured = ref(true)
const activeId = ref('')
const loadError = ref('')

const matchSourceLabels = {
  device: '直连设备',
  floor: '同楼层联动',
  floor_point: '同楼层点位',
  building: '同建筑联动',
  unit: '同单位联动'
}

const activeCamera = computed(() => items.value.find(c => c.id === activeId.value) || items.value[0] || null)

const canSnapshot = computed(
  () =>
    props.alarm?.status !== 'CLOSED' &&
    can(['POST /api/v1/alarms/:id/cameras/:cameraId/snapshot', 'POST /api/v1/alarms/:id/attachments'])
)

async function load() {
  const alarmId = props.alarm?.alarmId || props.alarm?.id
  if (!alarmId) {
    loader.cancel()
    items.value = []
    activeId.value = ''
    return
  }
  loadError.value = ''
  try {
    const res = await loader.run(signal => api(`/api/v1/alarms/${encodeURIComponent(alarmId)}/cameras`, { signal }))
    if (!res) return
    items.value = res.items || []
    mediaConfigured.value = res.mediaConfigured !== false
    activeId.value = items.value[0]?.id || ''
  } catch (err) {
    if (isAbort(err)) return
    items.value = []
    loadError.value = err?.message || '读取联动摄像头失败'
  }
}

watch(
  () => props.alarm?.alarmId || props.alarm?.id,
  () => {
    void load()
  },
  { immediate: true }
)
</script>

<template>
  <section class="alarm-cameras">
    <header class="alarm-cameras__head">
      <div class="alarm-cameras__title">
        <Video class="alarm-cameras__icon" />
        <strong>联动视频监控</strong>
        <ui-tag v-if="items.length" size="small" round type="info">{{ items.length }} 路</ui-tag>
      </div>
      <div v-if="items.length > 1" class="alarm-cameras__tabs">
        <button
          v-for="cam in items"
          :key="cam.id"
          type="button"
          class="alarm-cameras__tab"
          :class="{ active: activeCamera?.id === cam.id }"
          @click="activeId = cam.id"
        >
          {{ cam.name }}
        </button>
      </div>
    </header>

    <div v-if="loading" class="alarm-cameras__state">正在匹配关联摄像头…</div>
    <div v-else-if="loadError" class="alarm-cameras__state is-error">{{ loadError }}</div>
    <div v-else-if="!items.length" class="alarm-cameras__state">当前告警设备或所在楼层暂未绑定联动摄像头，可在「视频监控」页面配置联动。</div>
    <template v-else-if="activeCamera">
      <div v-if="!mediaConfigured" class="alarm-cameras__notice">
        已匹配到 {{ items.length }} 路联动摄像头，但当前未配置流媒体服务（<code>IOT_ZLM_URL</code>），启动 <code>--profile video</code> 后即可观看实时画面。
      </div>
      <div class="alarm-cameras__meta">
        <span>{{ activeCamera.name }}</span>
        <ui-tag size="small" round type="primary">{{ matchSourceLabels[activeCamera.matchSource] || activeCamera.matchSource }}</ui-tag>
        <ui-tag size="small" round :type="activeCamera.accessType === 'gb28181' ? 'success' : 'info'">
          {{ activeCamera.accessType === 'gb28181' ? 'GB/T 28181' : activeCamera.accessType.toUpperCase() }}
        </ui-tag>
      </div>
      <CameraPlayer
        v-if="mediaConfigured"
        :camera-id="activeCamera.id"
        :camera-name="activeCamera.name"
        :access-type="activeCamera.accessType"
        :alarm-id="alarm.alarmId || alarm.id"
        :has-sub-stream="activeCamera.hasSubStreamUrl"
        :initial-profile="compact && activeCamera.hasSubStreamUrl ? 'sub' : 'main'"
        :auto-play="autoPlay"
        :show-snapshot="canSnapshot"
        :compact="compact"
        @snapshot-saved="updated => emit('snapshot-saved', updated)"
      />
    </template>
  </section>
</template>

<style scoped>
.alarm-cameras {
  display: grid;
  gap: 10px;
  padding: 12px;
  margin-bottom: 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-inset);
}
.alarm-cameras__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.alarm-cameras__title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--text-strong);
  font-size: var(--font-size-sm);
}
.alarm-cameras__icon {
  width: 15px;
  height: 15px;
  color: var(--primary-text);
}
.alarm-cameras__tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.alarm-cameras__tab {
  padding: 3px 9px;
  border: 1px solid var(--border);
  border-radius: 999px;
  background: var(--surface);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
}
.alarm-cameras__tab.active {
  border-color: var(--primary);
  background: var(--primary-soft);
  color: var(--primary-text);
  font-weight: 600;
}
.alarm-cameras__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
}
.alarm-cameras__state {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  padding: 8px 2px;
}
.alarm-cameras__state.is-error {
  color: var(--danger);
}
.alarm-cameras__notice {
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--warning-border, var(--border));
  background: var(--surface);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}
</style>
