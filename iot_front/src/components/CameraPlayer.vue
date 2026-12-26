<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  Camera,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Compass,
  Film,
  History,
  Maximize2,
  Play,
  RefreshCw,
  Volume2,
  VolumeX,
  ZoomIn,
  ZoomOut
} from '@lucide/vue'
import { api, notifyError } from '../api'
import { can } from '../permissions'
import { UiMessage } from '../ui/feedback.js'

const props = defineProps({
  cameraId: { type: String, required: true },
  cameraName: { type: String, default: '' },
  accessType: { type: String, default: '' },
  alarmId: { type: String, default: '' },
  hasSubStream: { type: Boolean, default: false },
  initialProfile: { type: String, default: 'main' },
  autoPlay: { type: Boolean, default: true },
  showSnapshot: { type: Boolean, default: false },
  compact: { type: Boolean, default: false }
})

const emit = defineEmits(['snapshot-saved'])

const videoEl = ref(null)
const containerEl = ref(null)
const profile = ref(props.initialProfile === 'sub' && props.hasSubStream ? 'sub' : 'main')
const muted = ref(true)
const status = ref('idle') // idle | loading | playing | error
const protocolLabel = ref('')
const errorMessage = ref('')
const snapshotting = ref(false)
const recordingClip = ref(false)
const clipRemaining = ref(0)
const clipSaving = ref(false)
let clipCountdownTimer = null
let clipPollCancelled = false
const sessionInfo = ref(null)
const ptzOpen = ref(false)
const playbackMode = ref(false)
const recordingsOpen = ref(false)
const recordingsLoading = ref(false)
const recordings = ref([])
function formatLocalISO(date) {
  const pad = n => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function defaultPlaybackRange() {
  const now = new Date()
  return {
    start: formatLocalISO(new Date(now.getTime() - 2 * 3600_000)),
    end: formatLocalISO(now)
  }
}

const playbackRange = ref(defaultPlaybackRange())
const ptzDirections = [
  { command: 'up', title: '向上', icon: ChevronUp, col: 2, row: 1 },
  { command: 'left', title: '向左', icon: ChevronLeft, col: 1, row: 2 },
  { command: 'right', title: '向右', icon: ChevronRight, col: 3, row: 2 },
  { command: 'down', title: '向下', icon: ChevronDown, col: 2, row: 3 }
]
const ptzZooms = [
  { command: 'zoom_in', title: '放大', icon: ZoomIn },
  { command: 'zoom_out', title: '缩小', icon: ZoomOut }
]

const isGB = computed(() => String(props.accessType || '').toLowerCase() === 'gb28181')
const canPTZ = computed(() => isGB.value && can('POST /api/v1/cameras/:id/ptz'))
let ptzMoving = false

let pc = null
let flvPlayer = null
let playSeq = 0
let fallbackTimer = null
let cleanupVideoListeners = null

const canSwitchProfile = computed(() => Boolean(props.hasSubStream || sessionInfo.value?.hasSubStream))

function clearFallbackTimer() {
  if (fallbackTimer) {
    clearTimeout(fallbackTimer)
    fallbackTimer = null
  }
}

function stopMedia() {
  clearFallbackTimer()
  if (cleanupVideoListeners) {
    cleanupVideoListeners()
    cleanupVideoListeners = null
  }
  if (pc) {
    try {
      pc.ontrack = null
      pc.onconnectionstatechange = null
      pc.close()
    } catch {
      /* ignore close errors */
    }
    pc = null
  }
  if (flvPlayer) {
    try {
      flvPlayer.pause()
      flvPlayer.unload()
      flvPlayer.detachMediaElement()
      flvPlayer.destroy()
    } catch {
      /* ignore destroy errors */
    }
    flvPlayer = null
  }
  if (videoEl.value) {
    videoEl.value.srcObject = null
    videoEl.value.removeAttribute('src')
    videoEl.value.load()
  }
}

function toAbsoluteWSURL(relativePath) {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${relativePath}`
}

async function startWSFLV(session, seq) {
  if (seq !== playSeq) return
  stopMedia()
  protocolLabel.value = 'WS-FLV'
  try {
    const { default: mpegts } = await import('mpegts.js')
    if (seq !== playSeq) return
    if (!mpegts.isSupported()) {
      status.value = 'error'
      errorMessage.value = '当前浏览器不支持 MSE/FLV 播放'
      return
    }
    const player = mpegts.createPlayer(
      {
        type: 'flv',
        isLive: true,
        url: toAbsoluteWSURL(session.flvUrl)
      },
      {
        enableWorker: false,
        enableStashBuffer: false,
        liveBufferLatencyChasing: true,
        liveBufferLatencyMaxLatency: 2.0,
        liveBufferLatencyMinRemain: 0.3
      }
    )
    flvPlayer = player
    player.on(mpegts.Events.ERROR, (_type, detail) => {
      if (seq !== playSeq) return
      status.value = 'error'
      errorMessage.value = `实时流中断（${detail || '网络或编码异常'}）`
    })
    if (videoEl.value) {
      player.attachMediaElement(videoEl.value)
      player.load()
      await videoEl.value.play().catch(() => {})
      if (seq === playSeq) status.value = 'playing'
    }
  } catch (err) {
    if (seq !== playSeq) return
    status.value = 'error'
    errorMessage.value = err?.message || 'WS-FLV 播放启动失败'
  }
}

function waitIceGatheringComplete(peer, timeoutMs = 1500) {
  if (peer.iceGatheringState === 'complete') return Promise.resolve()
  return new Promise(resolve => {
    const timer = setTimeout(() => {
      peer.removeEventListener('icegatheringstatechange', onChange)
      resolve()
    }, timeoutMs)
    const onChange = () => {
      if (peer.iceGatheringState === 'complete') {
        clearTimeout(timer)
        peer.removeEventListener('icegatheringstatechange', onChange)
        resolve()
      }
    }
    peer.addEventListener('icegatheringstatechange', onChange)
  })
}

async function startWebRTC(session, seq) {
  if (typeof RTCPeerConnection === 'undefined') {
    await startWSFLV(session, seq)
    return
  }
  protocolLabel.value = 'WebRTC'
  const peer = new RTCPeerConnection({ iceServers: [] })
  pc = peer
  peer.addTransceiver('video', { direction: 'recvonly' })
  peer.addTransceiver('audio', { direction: 'recvonly' })

  let gotFrame = false
  const markFrameReady = () => {
    const v = videoEl.value
    if (seq !== playSeq || gotFrame || !v || (v.readyState < 2 && !v.videoWidth)) return
    gotFrame = true
    clearFallbackTimer()
    status.value = 'playing'
  }
  const el = videoEl.value
  if (el) {
    el.addEventListener('loadeddata', markFrameReady)
    el.addEventListener('playing', markFrameReady)
    cleanupVideoListeners = () => {
      el.removeEventListener('loadeddata', markFrameReady)
      el.removeEventListener('playing', markFrameReady)
    }
  }

  peer.ontrack = event => {
    if (seq !== playSeq || !videoEl.value) return
    const stream = event.streams?.[0] || new MediaStream([event.track])
    videoEl.value.srcObject = stream
    void videoEl.value.play().catch(() => {})
    markFrameReady()
  }

  peer.onconnectionstatechange = () => {
    if (seq !== playSeq || gotFrame) return
    if (peer.connectionState === 'failed' || peer.connectionState === 'disconnected') {
      void startWSFLV(session, seq)
    }
  }

  try {
    const offer = await peer.createOffer()
    await peer.setLocalDescription(offer)
    // ZLM /index/api/webrtc expects a complete non-trickle SDP with gathered host candidates.
    await waitIceGatheringComplete(peer, 1500)
    if (seq !== playSeq) return
    const localSdp = peer.localDescription?.sdp || offer.sdp
    const resp = await fetch(session.webrtcUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'text/plain; charset=utf-8' },
      body: localSdp
    })
    if (!resp.ok) {
      throw new Error(`WebRTC 信令返回 ${resp.status}`)
    }
    const answer = await resp.json()
    if (answer.code !== 0 || !answer.sdp) {
      throw new Error(answer.msg || 'WebRTC 协商失败')
    }
    if (seq !== playSeq) return
    await peer.setRemoteDescription({ type: 'answer', sdp: answer.sdp })
    fallbackTimer = setTimeout(() => {
      if (seq === playSeq && !gotFrame) {
        void startWSFLV(session, seq)
      }
    }, 5000)
  } catch {
    if (seq === playSeq) {
      await startWSFLV(session, seq)
    }
  }
}

async function startSession(url, body, fallbackMsg, isPlayback) {
  const seq = ++playSeq
  stopMedia()
  playbackMode.value = isPlayback
  status.value = 'loading'
  errorMessage.value = ''
  protocolLabel.value = ''
  try {
    const session = await api(url, { method: 'POST', body: JSON.stringify(body) })
    if (seq !== playSeq) return
    sessionInfo.value = session
    await startWebRTC(session, seq)
  } catch (err) {
    if (seq !== playSeq) return
    status.value = 'error'
    errorMessage.value = err?.message || fallbackMsg
  }
}

async function startPlay() {
  if (!props.cameraId) return
  const body = { profile: profile.value }
  if (props.alarmId) body.alarmId = props.alarmId
  await startSession(
    `/api/v1/cameras/${encodeURIComponent(props.cameraId)}/play-session`,
    body,
    '无法启动摄像头实时画面',
    false
  )
}

function toggleMute() {
  muted.value = !muted.value
  if (videoEl.value) videoEl.value.muted = muted.value
}

function switchProfile(next) {
  if (profile.value === next) return
  profile.value = next
  void startPlay()
}

function toggleFullscreen() {
  const el = containerEl.value || videoEl.value
  if (!el) return
  if (document.fullscreenElement) {
    void document.exitFullscreen().catch(() => {})
  } else {
    void el.requestFullscreen?.().catch(() => {})
  }
}

async function captureSnapshot() {
  if (!props.alarmId || !props.cameraId || snapshotting.value) return
  snapshotting.value = true
  try {
    const updatedAlarm = await api(
      `/api/v1/alarms/${encodeURIComponent(props.alarmId)}/cameras/${encodeURIComponent(props.cameraId)}/snapshot`,
      { method: 'POST' }
    )
    UiMessage.success('抓拍图片已写入告警附件')
    emit('snapshot-saved', updatedAlarm)
  } catch (err) {
    notifyError(err)
  } finally {
    snapshotting.value = false
  }
}

function clearClipTimers() {
  if (clipCountdownTimer) {
    clearInterval(clipCountdownTimer)
    clipCountdownTimer = null
  }
  clipPollCancelled = true
}

async function pollAlarmClipAttachment(alarmId, prevCount) {
  clipSaving.value = true
  clipPollCancelled = false
  try {
    for (let attempt = 0; attempt < 10; attempt++) {
      if (clipPollCancelled) return
      if (attempt > 0) {
        await new Promise(resolve => setTimeout(resolve, 1000))
      }
      if (clipPollCancelled) return
      try {
        const latest = await api(`/api/v1/alarms/${encodeURIComponent(alarmId)}`)
        const nextCount = Array.isArray(latest?.attachments) ? latest.attachments.length : 0
        if (nextCount > prevCount) {
          emit('snapshot-saved', latest)
          UiMessage.success('30 秒报警录像已写入告警附件')
          return
        }
      } catch {
        /* ignore transient poll error */
      }
    }
    UiMessage.info('录像已结束，请稍后刷新查看告警附件')
  } finally {
    clipSaving.value = false
  }
}

async function recordAlarmClip() {
  if (!props.alarmId || !props.cameraId || recordingClip.value || clipRemaining.value > 0 || clipSaving.value) return
  const alarmId = props.alarmId
  const duration = 30
  recordingClip.value = true
  let prevAttachmentCount = 0
  try {
    try {
      const current = await api(`/api/v1/alarms/${encodeURIComponent(alarmId)}`)
      prevAttachmentCount = Array.isArray(current?.attachments) ? current.attachments.length : 0
    } catch {
      /* ignore pre-check error */
    }
    const res = await api(`/api/v1/alarms/${encodeURIComponent(alarmId)}/cameras/${encodeURIComponent(props.cameraId)}/record-clip`, {
      method: 'POST',
      body: JSON.stringify({ seconds: duration })
    })
    const secs = Number(res?.seconds) > 0 ? Number(res.seconds) : duration
    clearClipTimers()
    clipRemaining.value = secs
    UiMessage.info(`已开始录制 ${secs} 秒报警视频，完成后将自动写入告警附件`)
    clipCountdownTimer = window.setInterval(() => {
      if (clipRemaining.value <= 1) {
        clearInterval(clipCountdownTimer)
        clipCountdownTimer = null
        clipRemaining.value = 0
        void pollAlarmClipAttachment(alarmId, prevAttachmentCount)
      } else {
        clipRemaining.value -= 1
      }
    }, 1000)
  } catch (err) {
    notifyError(err)
  } finally {
    recordingClip.value = false
  }
}

async function sendPTZ(command) {
  if (!props.cameraId || !canPTZ.value) return
  try {
    await api(`/api/v1/cameras/${encodeURIComponent(props.cameraId)}/ptz`, {
      method: 'POST',
      body: JSON.stringify({ command, speed: 128 })
    })
  } catch (err) {
    if (command !== 'stop') notifyError(err)
  }
}

function startPTZ(command) {
  ptzMoving = true
  void sendPTZ(command)
}

function stopPTZ(force = false) {
  if (!force && !ptzMoving) return
  ptzMoving = false
  void sendPTZ('stop')
}

async function openRecordings() {
  playbackRange.value = defaultPlaybackRange()
  recordingsOpen.value = true
  await queryRecordings()
}

async function queryRecordings() {
  if (!props.cameraId) return
  recordingsLoading.value = true
  try {
    const q = new URLSearchParams({
      start: playbackRange.value.start,
      end: playbackRange.value.end
    })
    const res = await api(`/api/v1/cameras/${encodeURIComponent(props.cameraId)}/recordings?${q}`)
    recordings.value = res.items || []
  } catch (err) {
    recordings.value = []
    notifyError(err)
  } finally {
    recordingsLoading.value = false
  }
}

async function startPlayback(rec) {
  if (!props.cameraId || !rec?.startTime || !rec?.endTime) return
  recordingsOpen.value = false
  await startSession(
    `/api/v1/cameras/${encodeURIComponent(props.cameraId)}/playback-session`,
    { start: rec.startTime, end: rec.endTime },
    '历史录像回放启动失败',
    true
  )
}

watch(
  () => props.cameraId,
  id => {
    sessionInfo.value = null
    profile.value = props.initialProfile === 'sub' && props.hasSubStream ? 'sub' : 'main'
    if (id && props.autoPlay) {
      void startPlay()
    } else {
      playSeq += 1
      stopMedia()
      status.value = 'idle'
    }
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  playSeq += 1
  clearClipTimers()
  stopMedia()
})
</script>

<template>
  <div ref="containerEl" class="camera-player" :class="{ 'is-compact': compact }">
    <div class="camera-player__stage">
      <video ref="videoEl" class="camera-player__video" autoplay playsinline :muted="muted" />

      <div v-if="status === 'idle'" class="camera-player__overlay">
        <ui-button type="primary" size="small" @click="startPlay"><Play />播放实时画面</ui-button>
      </div>
      <div v-else-if="status === 'loading'" class="camera-player__overlay">
        <span class="camera-player__spinner" />
        <span>正在连接实时流…</span>
      </div>
      <div v-else-if="status === 'error'" class="camera-player__overlay is-error">
        <p>{{ errorMessage || '视频加载失败' }}</p>
        <ui-button size="small" plain type="primary" @click="startPlay"><RefreshCw />重新连接</ui-button>
      </div>

      <div class="camera-player__badge-bar">
        <span v-if="cameraName" class="camera-player__name" :title="cameraName">{{ cameraName }}</span>
        <div class="camera-player__badges-right">
          <span v-if="clipRemaining > 0 || clipSaving" class="camera-player__rec">
            <i class="camera-player__rec-dot" />{{ clipRemaining > 0 ? `REC · ${clipRemaining}s` : '正在保存录像…' }}
          </span>
          <span v-if="protocolLabel" class="camera-player__proto" :class="{ 'is-live': status === 'playing' }">
            <i class="camera-player__dot" />{{ playbackMode ? `回放 · ${protocolLabel}` : protocolLabel }}
          </span>
        </div>
      </div>

      <div v-if="canPTZ && ptzOpen" class="camera-player__ptz" aria-label="云台控制">
        <div class="ptz-pad">
          <button
            v-for="dir in ptzDirections"
            :key="dir.command"
            type="button"
            :title="dir.title"
            :style="{ gridColumn: dir.col, gridRow: dir.row }"
            @pointerdown="startPTZ(dir.command)"
            @pointerup="stopPTZ()"
            @pointercancel="stopPTZ()"
            @pointerleave="stopPTZ()"
          >
            <component :is="dir.icon" />
          </button>
          <button type="button" title="停止" style="grid-column: 2; grid-row: 2" @click="stopPTZ(true)">停</button>
        </div>
        <div class="ptz-zoom">
          <button
            v-for="zoom in ptzZooms"
            :key="zoom.command"
            type="button"
            :title="zoom.title"
            @pointerdown="startPTZ(zoom.command)"
            @pointerup="stopPTZ()"
            @pointercancel="stopPTZ()"
            @pointerleave="stopPTZ()"
          >
            <component :is="zoom.icon" />
          </button>
        </div>
      </div>
    </div>

    <div class="camera-player__controls">
      <div class="camera-player__controls-left">
        <button type="button" class="camera-player__icon-btn" :title="muted ? '取消静音' : '静音'" @click="toggleMute">
          <VolumeX v-if="muted" /><Volume2 v-else />
        </button>
        <button type="button" class="camera-player__icon-btn" :title="playbackMode ? '切回实时画面' : '重连'" @click="startPlay">
          <RefreshCw />
        </button>
        <div v-if="canSwitchProfile && !playbackMode" class="camera-player__profile-switch">
          <button type="button" :class="{ active: profile === 'main' }" @click="switchProfile('main')">主码流</button>
          <button type="button" :class="{ active: profile === 'sub' }" @click="switchProfile('sub')">子码流</button>
        </div>
      </div>
      <div class="camera-player__controls-right">
        <button
          v-if="canPTZ"
          type="button"
          class="camera-player__icon-btn"
          :class="{ active: ptzOpen }"
          title="云台控制"
          @click="ptzOpen = !ptzOpen"
        >
          <Compass />
        </button>
        <button v-if="isGB" type="button" class="camera-player__icon-btn" title="国标录像回放" @click="openRecordings">
          <History />
        </button>
        <ui-button v-if="showSnapshot && alarmId" size="small" plain type="primary" :loading="snapshotting" @click="captureSnapshot">
          <Camera />抓拍存证
        </ui-button>
        <ui-button
          v-if="showSnapshot && alarmId"
          size="small"
          plain
          :type="clipRemaining > 0 ? 'danger' : 'default'"
          :loading="recordingClip || clipSaving"
          :disabled="clipRemaining > 0 || clipSaving"
          title="录制 30 秒 MP4 短片段并自动写入告警附件"
          @click="recordAlarmClip"
        >
          <Film />{{ clipRemaining > 0 ? `录像中 ${clipRemaining}s` : clipSaving ? '保存中…' : '30s录像' }}
        </ui-button>
        <button type="button" class="camera-player__icon-btn" title="全屏" @click="toggleFullscreen"><Maximize2 /></button>
      </div>
    </div>

    <ui-dialog v-model="recordingsOpen" title="历史录像查询与回放" width="min(620px, 94vw)">
      <div class="recordings-filter">
        <ui-input v-model="playbackRange.start" placeholder="开始时间 YYYY-MM-DDTHH:MM:SS" />
        <ui-input v-model="playbackRange.end" placeholder="结束时间 YYYY-MM-DDTHH:MM:SS" />
        <ui-button type="primary" :loading="recordingsLoading" @click="queryRecordings">查询</ui-button>
      </div>
      <div v-loading="recordingsLoading" class="recordings-list">
        <ui-empty v-if="!recordings.length && !recordingsLoading" description="所选时段暂无历史录像记录" :image-size="48" />
        <ul v-else class="recordings-ul">
          <li v-for="rec in recordings" :key="rec.id">
            <div>
              <strong>{{ rec.name }}</strong>
              <small>{{ rec.startTime }} ~ {{ rec.endTime || '—' }}</small>
            </div>
            <ui-button v-if="rec.source === 'gb28181'" size="small" type="primary" plain @click="startPlayback(rec)">回放</ui-button>
          </li>
        </ul>
      </div>
    </ui-dialog>
  </div>
</template>

<style scoped>
.camera-player {
  display: flex;
  flex-direction: column;
  min-height: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  overflow: hidden;
  background: #0b1220;
}
.camera-player__stage {
  position: relative;
  width: 100%;
  aspect-ratio: 16 / 9;
  background: #070c16;
  overflow: hidden;
}
.camera-player.is-compact .camera-player__stage {
  aspect-ratio: 16 / 10;
}
.camera-player__video {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  display: block;
  background: #070c16;
}
.camera-player__overlay {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding: 16px;
  text-align: center;
  color: #e2e8f0;
  background: rgba(7, 12, 22, 0.72);
  font-size: var(--font-size-xs);
}
.camera-player__overlay.is-error p {
  margin: 0;
  max-width: 90%;
  color: #fca5a5;
  line-height: 1.5;
}
.camera-player__spinner {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  border: 2px solid rgba(226, 232, 240, 0.25);
  border-top-color: #60a5fa;
  animation: camera-spin 0.8s linear infinite;
}
@keyframes camera-spin {
  to {
    transform: rotate(360deg);
  }
}
.camera-player__badge-bar {
  position: absolute;
  top: 8px;
  left: 8px;
  right: 8px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  pointer-events: none;
}
.camera-player__name {
  max-width: 72%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(7, 12, 22, 0.68);
  color: #f8fafc;
  font-size: 12px;
  font-weight: 500;
}
.camera-player__proto {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(7, 12, 22, 0.72);
  color: #cbd5e1;
  font-size: 11px;
  font-weight: 600;
}
.camera-player__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #94a3b8;
}
.camera-player__proto.is-live .camera-player__dot {
  background: #22c55e;
  box-shadow: 0 0 6px #22c55e;
}
.camera-player__badges-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.camera-player__rec {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(185, 28, 28, 0.88);
  color: #fff;
  font-size: 11px;
  font-weight: 600;
}
.camera-player__rec-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #fecaca;
  animation: camera-rec-blink 1s ease-in-out infinite;
}
@keyframes camera-rec-blink {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.25; }
}
.camera-player__controls {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  background: var(--surface);
  border-top: 1px solid var(--border);
}
.camera-player__controls-left,
.camera-player__controls-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.camera-player__icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.camera-player__icon-btn:hover {
  border-color: var(--primary);
  color: var(--primary-text);
}
.camera-player__icon-btn svg {
  width: 14px;
  height: 14px;
}
.camera-player__profile-switch {
  display: inline-flex;
  align-items: stretch;
  height: 28px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.camera-player__profile-switch button {
  padding: 0 8px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font-size: 12px;
  cursor: pointer;
}
.camera-player__profile-switch button.active {
  background: var(--primary-soft);
  color: var(--primary-text);
  font-weight: 600;
}
.camera-player__icon-btn.active {
  border-color: var(--primary);
  background: var(--primary-soft);
  color: var(--primary-text);
}
.camera-player__ptz {
  position: absolute;
  right: 10px;
  bottom: 10px;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px;
  border-radius: 10px;
  background: rgba(7, 12, 22, 0.8);
  backdrop-filter: blur(4px);
}
.ptz-pad {
  display: grid;
  grid-template-columns: repeat(3, 28px);
  grid-template-rows: repeat(3, 28px);
  gap: 4px;
}
.ptz-zoom {
  display: grid;
  gap: 6px;
}
.ptz-pad button,
.ptz-zoom button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 6px;
  border: 1px solid rgba(148, 163, 184, 0.35);
  background: rgba(30, 41, 59, 0.9);
  color: #f8fafc;
  font-size: 11px;
  cursor: pointer;
}
.ptz-pad button:hover,
.ptz-zoom button:hover {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.25);
}
.ptz-pad button svg,
.ptz-zoom button svg {
  width: 14px;
  height: 14px;
}
.recordings-filter {
  display: grid;
  grid-template-columns: 1fr 1fr auto;
  gap: 8px;
  margin-bottom: 12px;
}
.recordings-ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}
.recordings-ul li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.recordings-ul li small {
  display: block;
  color: var(--text-muted);
  font-size: 12px;
}
@media (max-width: 767px) {
  .camera-player__controls {
    flex-wrap: wrap;
  }
  .recordings-filter {
    grid-template-columns: 1fr;
  }
}
</style>
