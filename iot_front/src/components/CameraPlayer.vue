<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import mpegts from 'mpegts.js'
import { Camera, Maximize2, Play, RefreshCw, Volume2, VolumeX } from '@lucide/vue'
import { api, notifyError } from '../api'
import { UiMessage } from '../ui/feedback.js'

const props = defineProps({
  cameraId: { type: String, required: true },
  cameraName: { type: String, default: '' },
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
const sessionInfo = ref(null)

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
  if (!mpegts.isSupported()) {
    status.value = 'error'
    errorMessage.value = '当前浏览器不支持 MSE/FLV 播放'
    return
  }
  protocolLabel.value = 'WS-FLV'
  try {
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

async function startPlay() {
  if (!props.cameraId) return
  const seq = ++playSeq
  stopMedia()
  status.value = 'loading'
  errorMessage.value = ''
  protocolLabel.value = ''
  try {
    const body = { profile: profile.value }
    if (props.alarmId) body.alarmId = props.alarmId
    const session = await api(`/api/v1/cameras/${encodeURIComponent(props.cameraId)}/play-session`, {
      method: 'POST',
      body: JSON.stringify(body)
    })
    if (seq !== playSeq) return
    sessionInfo.value = session
    await startWebRTC(session, seq)
  } catch (err) {
    if (seq !== playSeq) return
    status.value = 'error'
    errorMessage.value = err?.message || '无法启动摄像头实时画面'
  }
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
        <span v-if="protocolLabel" class="camera-player__proto" :class="{ 'is-live': status === 'playing' }">
          <i class="camera-player__dot" />{{ protocolLabel }}
        </span>
      </div>
    </div>

    <div class="camera-player__controls">
      <div class="camera-player__controls-left">
        <button type="button" class="camera-player__icon-btn" :title="muted ? '取消静音' : '静音'" @click="toggleMute">
          <VolumeX v-if="muted" /><Volume2 v-else />
        </button>
        <button type="button" class="camera-player__icon-btn" title="重连" @click="startPlay"><RefreshCw /></button>
        <div v-if="canSwitchProfile" class="camera-player__profile-switch">
          <button type="button" :class="{ active: profile === 'main' }" @click="switchProfile('main')">主码流</button>
          <button type="button" :class="{ active: profile === 'sub' }" @click="switchProfile('sub')">子码流</button>
        </div>
      </div>
      <div class="camera-player__controls-right">
        <ui-button v-if="showSnapshot && alarmId" size="small" plain type="primary" :loading="snapshotting" @click="captureSnapshot">
          <Camera />抓拍存证
        </ui-button>
        <button type="button" class="camera-player__icon-btn" title="全屏" @click="toggleFullscreen"><Maximize2 /></button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.camera-player {
  display: flex;
  flex-direction: column;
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
.camera-player__controls {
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
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.camera-player__profile-switch button {
  padding: 2px 7px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font-size: 11px;
  cursor: pointer;
}
.camera-player__profile-switch button.active {
  background: var(--primary-soft);
  color: var(--primary-text);
  font-weight: 600;
}
</style>
