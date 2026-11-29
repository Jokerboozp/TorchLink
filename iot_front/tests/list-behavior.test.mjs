import { setupScript } from './helpers/vue.mjs'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import assert from 'node:assert/strict'
import test from 'node:test'
import { clientPagination, loadAllPages } from '../src/listPagination.js'
import { toRealtimeEvent } from '../src/composables/useRealtime.ts'
import { aiProviderOptions as providerOptions, errorMessage } from '../src/presentation.js'
import { createClientId } from '../src/clientId.js'
import { computed, nextTick, reactive, ref, toRef, watch } from 'vue'
import { alarmNavigation, alarmQuery } from '../src/alarmNavigation.js'
import {
  compactCount,
  dashboardDistributions,
  deviceSegments,
  productBars,
  ringSegments,
  statusSegments,
  trendGeometry
} from '../src/dashboard.js'

const root = new URL('../src/views/', import.meta.url)
// 页面状态恢复与未保存检查依赖地址栏和弹窗确认，由各自测试覆盖；列表行为测试中替换为无副作用实现。
const pageStubs = {
  usePageState: () => ({ restored: false }),
  useUnsavedGuard: () => () => {},
  trackDialogForm: () => ({ dirty: () => false, reset() {}, clear() {} }),
  confirmClose: async () => true,
  toRef,
  nextTick,
  clientPagination,
  errorMessage
}
// Execute the real setup code with Vue reactivity; replace external I/O and
// lifecycle hooks so response ordering is deterministic without a browser.
function component(
  file,
  api,
  exports,
  notifyError = e => {
    throw e
  },
  base = root
) {
  const source = setupScript(new URL(file, base))
  const context = vm.createContext({
    ...pageStubs,
    ref,
    reactive,
    computed,
    watch,
    providerOptions,
    can: () => true,
    defineProps: () => ({ section: 'profiles' }),
    api,
    apiAll: (path, options) => loadAllPages(api, path, options),
    onMounted() {},
    onBeforeUnmount() {},
    defineEmits: () => () => {},
    pretty: JSON.stringify,
    parseJSON: JSON.parse,
    crypto: { getRandomValues: bytes => crypto.getRandomValues(bytes) },
    createClientId: () => createClientId({ getRandomValues: bytes => crypto.getRandomValues(bytes) }),
    notifyError,
    UiMessage: { success() {}, warning() {}, info() {} },
    sessionStorage: {
      getItem() {
        return null
      }
    },
    URLSearchParams,
    setTimeout,
    clearTimeout
  }) /* 为 Naive UI 消息入口提供无副作用替身。 */
  return vm.runInContext(source + '\n;({' + exports + '})', context)
}
const items = Array.from({ length: 101 }, (_, i) => ({ id: `item-${i + 1}`, name: `Item ${i + 1}` }))

test('告警详情显示业务内容，兼容旧记录并转义外部文本', async () => {
  const Vue = await import('vue')
  const { compile } = await import('@vue/compiler-dom')
  const { renderToString } = await import('@vue/server-renderer')
  const source = readFileSync(new URL('AlarmsView.vue', root), 'utf8')
  const template = source.match(/<ui-descriptions-item label="告警内容">[\s\S]*?<\/ui-descriptions-item>/)?.[0]
  assert.ok(template, '告警内容应出现在详情表中')
  const render = new Function('Vue', compile(template, { mode: 'function', prefixIdentifiers: true }).code)(Vue)
  for (const content of ['东门摄像头发现烟雾', '<script>外部文字</script>', undefined, '']) {
    const app = Vue.createSSRApp({ render, setup: () => ({ detail: { content } }) })
    app.component('ui-descriptions-item', {
      setup:
        (_, { slots }) =>
        () =>
          Vue.h('div', slots.default?.())
    })
    const html = await renderToString(app)
    assert.ok(html.includes(content ? content.replaceAll('<', '&lt;').replaceAll('>', '&gt;') : '—'))
    assert.equal(html.includes('<script>'), false)
  }
})

test('设备列表只编辑已有设备，新设备统一走添加向导', async () => {
  const requests = []
  const c = component(
    'DevicesView.vue',
    async (url, options) => {
      if (options?.method) requests.push({ url, method: options.method, body: JSON.parse(options.body) })
      return { items: [], total: 0 }
    },
    'form,save'
  )
  Object.assign(c.form, { name: '新设备', productId: 'product-1' })
  await c.save()
  assert.equal(requests.length, 0)
  Object.assign(c.form, { id: 'real device/01', name: '一层烟感' })
  await c.save()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].method, 'PUT')
  assert.equal(requests[0].url, '/api/v1/device-registry/real%20device%2F01')
})
test('协议列表分页覆盖所有记录并在列表缩小时修正当前页', async () => {
  const c = component('ProtocolsView.vue', async () => ({ items: [] }), 'protocols,protocolPage,protocolPageSize,pagedProtocols')
  c.protocols.value = Array.from({ length: 45 }, (_, i) => ({ definition: { id: `protocol-${i + 1}` }, releases: [] }))
  assert.equal(c.pagedProtocols.value.length, 20)
  c.protocolPage.value = 2
  assert.equal(c.pagedProtocols.value[0].definition.id, 'protocol-21')
  c.protocolPage.value = 3
  assert.equal(c.pagedProtocols.value.length, 5)
  c.protocols.value = c.protocols.value.slice(0, 3)
  await Promise.resolve()
  assert.equal(c.protocolPage.value, 1)
  assert.equal(c.pagedProtocols.value.length, 3)
})
function paginated(path) {
  const url = new URL(path, 'http://audit.invalid')
  const size = Math.min(100, Number(url.searchParams.get('pageSize') || 20))
  const start = (Number(url.searchParams.get('page') || 1) - 1) * size
  return { items: items.slice(start, start + size), total: items.length }
}
test('camera association searches devices on the server instead of loading the whole registry', async () => {
  const requests = []
  const c = component(
    'CameraMappingsView.vue',
    async path => {
      requests.push(path)
      if (!path.includes('device-registry')) return { items: [], total: 0 }
      const q = new URL(path, 'http://x').searchParams.get('q')
      return { items: items.filter(x => !q || x.id.includes(q)).slice(0, 50), total: items.length }
    },
    'load,open,camera,devices,searchDevices'
  )
  await c.load()
  assert.ok(!requests.some(path => path.includes('device-registry')), 'the camera list must not wait for the device registry')
  await c.searchDevices('item-101')
  assert.ok(
    c.devices.value.some(x => x.id === 'item-101'),
    'a device beyond the first pages must be reachable by search'
  )
  assert.ok(
    requests.every(path => !path.includes('device-registry') || /pageSize=50/.test(path)),
    'searches stay bounded'
  )
  c.open({ cameraId: 'cam', deviceId: 'far-away-device' })
  await c.searchDevices('')
  assert.ok(
    c.devices.value.some(x => x.id === 'far-away-device'),
    'the linked device stays selectable when it is not in the results'
  )
})
test('rules load without reading every product; the editor searches products remotely', async () => {
  const requests = []
  const c = component(
    'RulesView.vue',
    async path => {
      requests.push(path)
      if (path.includes('/products')) throw Object.assign(new Error('forbidden'), { status: 403 })
      return { items: [{ id: 'rule-1' }], total: 1 }
    },
    'load,rules,loadError'
  )
  await c.load()
  assert.deepEqual(
    requests.filter(path => path.includes('/products')),
    []
  )
  assert.equal(c.rules.value[0].id, 'rule-1', '没有设备模板权限的用户也能读取规则')
  assert.equal(c.loadError.value, '')
})
test('device registration offers product 101', async () => {
  const c = component(
    'DevicesView.vue',
    async path => (path.includes('/products') ? paginated(path) : { items: [], total: 0 }),
    'load,products'
  )
  await c.load()
  assert.ok(c.products.value.some(x => x.id === 'item-101'))
})
test('product editor offers published protocol 101', async () => {
  const c = component(
    'ProductsView.vue',
    async path =>
      path.includes('/protocol-packages')
        ? { ...paginated(path), items: paginated(path).items.map(item => ({ ...item, status: 'PUBLISHED' })) }
        : { items: [], total: 0 },
    'load,protocols'
  )
  await c.load()
  assert.ok(c.protocols.value.some(x => x.id === 'item-101'))
})

test('product pagination reuses the loaded protocol catalog', async () => {
  const requests = []
  const c = component(
    'ProductsView.vue',
    async path => {
      requests.push(path)
      return { items: [], total: 60 }
    },
    'load,changePage,changePageSize'
  )
  await c.load()
  const catalogRequests = () => requests.filter(path => path.includes('/protocol-packages') || path === '/api/v2/protocols').length
  assert.equal(catalogRequests(), 2)
  c.changePage(2)
  await new Promise(resolve => setImmediate(resolve))
  c.changePageSize(50)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(catalogRequests(), 2)
  assert.ok(requests.some(path => path.includes('page=2')))
})
test('product pagination does not discard an in-flight protocol catalog', async () => {
  let finishCatalog
  const c = component(
    'ProductsView.vue',
    async path => {
      if (path.includes('/protocol-packages'))
        return new Promise(resolve => {
          finishCatalog = resolve
        })
      return { items: [], total: 60 }
    },
    'load,changePage,protocols'
  )
  const first = c.load()
  await new Promise(resolve => setImmediate(resolve))
  c.changePage(2)
  finishCatalog({ items: [{ id: 'late-protocol', name: '最新协议', status: 'PUBLISHED' }], total: 1 })
  await first
  assert.ok(c.protocols.value.some(item => item.id === 'late-protocol'))
})
test('child device searches gateways remotely beyond the 5,000-item catalog cap and preserves selected gateway name', async () => {
  const totalGateways = 5001
  const gatewayCatalog = Array.from({ length: totalGateways }, (_, i) => ({
    device: { id: `gw-${i + 1}`, name: `主设备 ${i + 1}`, deviceRole: 'GATEWAY' }
  }))
  // 复现 apiAll / loadAllPages 的 5,000 条上限，证明超过 5,000 台主设备时整表拉取会漏掉第 5,001 台。
  const capped = await loadAllPages(async path => {
    const query = new URL(path, 'http://audit.invalid').searchParams
    const size = Number(query.get('pageSize') || 100)
    const start = (Number(query.get('page') || 1) - 1) * size
    return { items: gatewayCatalog.slice(start, start + size), total: gatewayCatalog.length }
  }, '/api/v1/device-registry?role=GATEWAY')
  assert.equal(capped.items.length, 5000)
  assert.equal(capped.truncated, true)
  assert.equal(
    capped.items.some(item => item.device.id === 'gw-5001'),
    false
  )

  const requests = []
  let savedPayload = null
  const c = component(
    'DevicesView.vue',
    async (path, options) => {
      requests.push({ path, method: options?.method || 'GET' })
      if (options?.method === 'PUT') {
        savedPayload = JSON.parse(options.body)
        return {}
      }
      if (!path.startsWith('/api/v1/device-registry')) return { items: [], total: 0 }
      const query = new URL(path, 'http://audit.invalid').searchParams
      const role = query.get('role') || ''
      const q = (query.get('q') || '').toLowerCase()
      const size = Number(query.get('pageSize') || 20)
      const start = (Number(query.get('page') || 1) - 1) * size
      const pool =
        role === 'GATEWAY'
          ? [...gatewayCatalog, { device: { id: 'direct-leak', name: '不应混入的独立设备', deviceRole: 'DIRECT' } }]
          : gatewayCatalog
      const matched = pool.filter(
        row =>
          (!q || row.device.id.toLowerCase().includes(q) || row.device.name.toLowerCase().includes(q)) &&
          (!role || row.device.deviceRole === role)
      )
      return { items: matched.slice(start, start + size), total: matched.length }
    },
    'open,save,dialog,form,gateways,searchGateways'
  )

  // 打开子设备编辑弹窗：当前主设备在 50 条之外，仍保留且保留来自 row.parent 的可读名称。
  c.open({
    device: { id: 'child-1', name: '一层烟感', productId: 'p-1', deviceRole: 'CHILD', gatewayId: 'gw-4999' },
    parent: { id: 'gw-4999', name: '东楼总控网关' }
  })
  assert.deepEqual(
    Array.from(c.gateways.value, item => ({ id: item.id, name: item.name })),
    [{ id: 'gw-4999', name: '东楼总控网关' }]
  )
  await new Promise(resolve => setImmediate(resolve))
  const initialGatewayRequests = requests.filter(r => r.path.startsWith('/api/v1/device-registry'))
  assert.equal(initialGatewayRequests.length, 1, '打开子设备弹窗只发起一次受限远程检索，不再整表翻页')
  const initialQuery = new URL(initialGatewayRequests[0].path, 'http://audit.invalid').searchParams
  assert.equal(initialQuery.get('role'), 'GATEWAY')
  assert.equal(initialQuery.get('page'), '1')
  assert.equal(initialQuery.get('pageSize'), '50')
  assert.equal(c.gateways.value[0].id, 'gw-4999')
  assert.equal(c.gateways.value[0].name, '东楼总控网关')
  assert.equal(
    c.gateways.value.some(item => item.id === 'direct-leak'),
    false
  )

  // 检索第 5,001 台主设备，选中后即使再次检索不包含它，仍保留已选主设备及其可读名称，并能正确保存。
  await c.searchGateways('5001')
  const searchQuery = new URL(requests.at(-1).path, 'http://audit.invalid').searchParams
  assert.equal(searchQuery.get('role'), 'GATEWAY')
  assert.equal(searchQuery.get('q'), '5001')
  assert.equal(searchQuery.get('pageSize'), '50')
  const target = c.gateways.value.find(item => item.id === 'gw-5001')
  assert.equal(target?.name, '主设备 5001')

  c.form.gatewayId = 'gw-5001'
  await c.searchGateways('')
  assert.equal(c.gateways.value[0].id, 'gw-5001')
  assert.equal(c.gateways.value[0].name, '主设备 5001')

  await c.save()
  assert.equal(savedPayload.deviceRole, 'CHILD')
  assert.equal(savedPayload.gatewayId, 'gw-5001')
  assert.ok(requests.some(r => r.method === 'PUT' && r.path === '/api/v1/device-registry/child-1'))

  // 未知名称的主设备（例如无 parent 信息）回退到编号，不丢失已选值。
  c.open({ id: 'child-2', name: '二层烟感', productId: 'p-1', deviceRole: 'CHILD', gatewayId: 'gw-unknown' })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual({ id: c.gateways.value[0].id, name: c.gateways.value[0].name }, { id: 'gw-unknown', name: 'gw-unknown' })
})

test('device edit triggers gateway search when switching to CHILD and cancels in-flight requests on close or unmount', async () => {
  const signals = []
  let unmountHook = () => {}
  const source = setupScript(new URL('DevicesView.vue', root))
  const context = vm.createContext({
    ...pageStubs,
    ref,
    reactive,
    computed,
    watch,
    api: (path, options) => {
      if (path.startsWith('/api/v1/device-registry')) {
        signals.push({ path, signal: options?.signal })
        return new Promise((resolve, reject) => {
          options?.signal?.addEventListener?.('abort', () => reject(Object.assign(new Error('aborted'), { name: 'AbortError' })))
        })
      }
      return Promise.resolve({ items: [], total: 0 })
    },
    apiAll: async () => ({ items: [], total: 0 }),
    onMounted() {},
    onBeforeUnmount(fn) {
      unmountHook = fn
    },
    defineEmits: () => () => {},
    notifyError: e => {
      throw e
    },
    UiMessage: { success() {}, warning() {}, info() {} },
    URLSearchParams,
    setTimeout,
    clearTimeout
  })
  const c = vm.runInContext(source + '\n;({open,dialog,form,gateways,gatewaysLoading,onGatewaySearch})', context)

  // 打开独立设备时不触发主设备检索；切换到子设备后触发远程检索。
  c.open({ device: { id: 'd-1', name: '独立烟感', productId: 'p-1', deviceRole: 'DIRECT' } })
  assert.equal(signals.length, 0)
  c.form.deviceRole = 'CHILD'
  assert.equal(signals.length, 1)
  assert.equal(new URL(signals[0].path, 'http://audit.invalid').searchParams.get('role'), 'GATEWAY')
  assert.equal(c.gatewaysLoading.value, true)

  // 关闭弹窗立即中止在途检索并结束加载状态。
  c.dialog.value = false
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(signals[0].signal.aborted, true)
  assert.equal(c.gatewaysLoading.value, false)

  // 重新打开并触发防抖检索后卸载页面，既中止在途请求也取消未执行的防抖定时器。
  c.open({ device: { id: 'd-2', name: '子设备', productId: 'p-1', deviceRole: 'CHILD', gatewayId: 'gw-1' } })
  assert.equal(signals.length, 2)
  c.onGatewaySearch('delayed-keyword')
  unmountHook()
  await new Promise(resolve => setTimeout(resolve, 350))
  assert.equal(signals[1].signal.aborted, true)
  assert.equal(signals.length, 2, '卸载后不应继续触发防抖后的远程检索')
})

test('DeviceEditDialog wires remote gateway search props and formats readable or fallback labels', async () => {
  const Vue = await import('vue')
  const { compile } = await import('@vue/compiler-dom')
  const { renderToString } = await import('@vue/server-renderer')
  const source = readFileSync(new URL('../src/components/devices/DeviceEditDialog.vue', import.meta.url), 'utf8')
  const selectTemplate = source.match(/<ui-form-item v-if="form\.deviceRole === 'CHILD'"[\s\S]*?<\/ui-form-item>/)?.[0]
  assert.ok(selectTemplate, 'DeviceEditDialog 应包含子设备主设备选择器')
  assert.match(selectTemplate, /\bfilterable\b/)
  assert.match(selectTemplate, /\bremote\b/)
  assert.match(selectTemplate, /:loading="gatewaysLoading"/)
  assert.match(selectTemplate, /@search="\$emit\('gateway-search', \$event\)"/)

  const render = new Function('Vue', compile(selectTemplate, { mode: 'function', prefixIdentifiers: true }).code)(Vue)
  const captured = { selectProps: null, options: [] }
  const app = Vue.createSSRApp({
    render,
    setup: () => ({
      form: { deviceRole: 'CHILD', gatewayId: 'gw-5001' },
      gatewaysLoading: true,
      gateways: [
        { id: 'gw-5001', name: '东楼网关' },
        { id: 'gw-unknown', name: 'gw-unknown' }
      ]
    })
  })
  app.component('ui-form-item', {
    setup:
      (_, { slots }) =>
      () =>
        Vue.h('div', slots.default?.())
  })
  app.component('ui-select', {
    inheritAttrs: false,
    setup: (_, { attrs, slots }) => {
      captured.selectProps = attrs
      return () => Vue.h('div', slots.default?.())
    }
  })
  app.component('ui-option', {
    props: ['label', 'value'],
    setup: props => {
      captured.options.push({ label: props.label, value: props.value })
      return () => null
    }
  })
  await renderToString(app)
  assert.equal(captured.selectProps.filterable, '')
  assert.equal(captured.selectProps.remote, '')
  assert.equal(captured.selectProps.loading, true)
  assert.equal(typeof captured.selectProps.onSearch, 'function')
  assert.deepEqual(captured.options, [
    { label: '东楼网关 · gw-5001', value: 'gw-5001' },
    { label: 'gw-unknown', value: 'gw-unknown' }
  ])
})

test('device table pagination, filtering, search and tab switches reuse loaded product catalog', async () => {
  const requests = []
  const c = component(
    'DevicesView.vue',
    async path => {
      requests.push(path)
      if (path.startsWith('/api/v1/products')) return { items: [{ id: 'p-smoke', name: '烟感模板', category: 'smoke' }], total: 1 }
      return { items: [], total: 60 }
    },
    'load,deviceTab,filters,changeFilter,search,changeRegistryPage,changeRegistryPageSize,changeUnregisteredPage,changeUnregisteredPageSize,productName,categoryOf'
  )
  await c.load()
  const productRequests = () => requests.filter(path => path.startsWith('/api/v1/products')).length
  assert.equal(productRequests(), 1)
  assert.equal(c.productName('p-smoke'), '烟感模板')
  assert.equal(c.categoryOf('p-smoke'), 'smoke')

  c.changeRegistryPage(2)
  await new Promise(resolve => setImmediate(resolve))
  c.changeRegistryPageSize(50)
  await new Promise(resolve => setImmediate(resolve))
  c.filters.category = 'smoke'
  c.filters.runtime = 'ONLINE'
  c.filters.q = '一层'
  c.changeFilter()
  await new Promise(resolve => setImmediate(resolve))
  c.search()
  await new Promise(resolve => setTimeout(resolve, 350))
  c.deviceTab.value = 'pending'
  c.changeFilter()
  await new Promise(resolve => setImmediate(resolve))
  c.changeUnregisteredPage(2)
  await new Promise(resolve => setImmediate(resolve))
  c.changeUnregisteredPageSize(50)
  await new Promise(resolve => setImmediate(resolve))

  assert.equal(productRequests(), 1, '翻页、改每页条数、筛选、搜索与切换分组不应重复拉取设备模板目录')
  assert.equal(c.productName('p-smoke'), '烟感模板')
  assert.equal(c.categoryOf('p-smoke'), 'smoke')

  // 手动刷新仍会重新同步设备模板目录。
  await c.load()
  assert.equal(productRequests(), 2)
})

test('device pagination does not abort in-flight products and initial product failure recovers on refresh', async () => {
  let finishProducts
  let failProducts = true
  const c = component(
    'DevicesView.vue',
    async path => {
      if (path.startsWith('/api/v1/products')) {
        if (failProducts) throw new Error('products unavailable')
        return new Promise(resolve => {
          finishProducts = resolve
        })
      }
      return { items: [{ device: { id: 'd-1', name: '烟感', productId: 'p-1' } }], total: 40 }
    },
    'load,changeRegistryPage,registry,products,listError,productName,categoryOf'
  )

  // 首次模板目录失败不影响设备表显示，名称与类型平滑回退；手动刷新时重试并恢复。
  await c.load()
  assert.equal(c.listError.value, '')
  assert.equal(c.registry.value.length, 1)
  assert.equal(c.productName('p-1'), 'p-1')
  assert.equal(c.categoryOf('p-1'), 'other')

  failProducts = false
  const refreshing = c.load()
  await new Promise(resolve => setImmediate(resolve))
  c.changeRegistryPage(2)
  finishProducts({ items: [{ id: 'p-1', name: '消防烟感', category: 'smoke' }], total: 1 })
  await refreshing
  assert.equal(c.productName('p-1'), '消防烟感')
  assert.equal(c.categoryOf('p-1'), 'smoke')
})
test('camera pagination retains latest requested page when responses arrive out of order', async () => {
  const pending = []
  const c = component(
    'CameraMappingsView.vue',
    path => (path.includes('device-registry') ? Promise.resolve({ items: [] }) : new Promise(resolve => pending.push(resolve))),
    'load,page,cameras'
  )
  const first = c.load()
  c.page.value = 2
  const second = c.load()
  pending[1]({ items: [{ cameraId: 'page-2' }], total: 40 })
  await second
  pending[0]({ items: [{ cameraId: 'page-1' }], total: 40 })
  await first
  assert.equal(c.cameras.value[0].cameraId, 'page-2', `pager=${c.page.value}, displayed=${c.cameras.value[0].cameraId}`)
})
test('stale failure does not surface or stop the current camera loading state', async () => {
  const pending = []
  const c = component(
    'CameraMappingsView.vue',
    path =>
      path.includes('device-registry')
        ? Promise.resolve({ items: [] })
        : new Promise((resolve, reject) => pending.push({ resolve, reject })),
    'load,loading,cameras,loadError'
  )
  const first = c.load()
  const second = c.load()
  pending[0].reject(new Error('old request failed'))
  await first
  assert.equal(c.loadError.value, '')
  assert.equal(c.loading.value, true)
  pending[1].resolve({ items: [{ cameraId: 'current' }], total: 1 })
  await second
  assert.equal(c.loading.value, false)
  const current = c.load()
  pending[2].reject(new Error('摄像头服务暂不可用'))
  await current
  assert.equal(c.loadError.value, '摄像头服务暂不可用')
  assert.equal(c.loading.value, false)
})
for (const [file, endpoint, pageKey, rowsKey, totalKey] of [
  ['DevicesView.vue', '/device-registry', 'registryPage', 'registry', 'registryTotal'],
  ['ProductsView.vue', '/products', 'productPage', 'products', 'productTotal'],
  ['RulesView.vue', '/rules', 'page', 'rules', 'total']
]) {
  test(`${file} ignores old page data and totals`, async () => {
    const pending = []
    const c = component(
      file,
      path => {
        const url = new URL(path, 'http://audit.invalid')
        if (url.pathname.endsWith(endpoint) && (file === 'DevicesView.vue' || url.searchParams.get('pageSize') === '20')) {
          return new Promise(resolve => pending.push(resolve))
        }
        return Promise.resolve({ items: [], total: 0 })
      },
      `load,loading,${pageKey},${rowsKey},${totalKey}`
    )
    const first = c.load()
    c[pageKey].value = 2
    const second = c.load()
    const deviceList = file === 'DevicesView.vue'
    pending[1]({
      items: [deviceList ? { id: 'new', device: { id: 'new', deviceRole: 'DIRECT' } } : { id: 'new' }],
      total: deviceList ? 1 : 40
    })
    await second
    pending[0]({
      items: [deviceList ? { id: 'old', device: { id: 'old', deviceRole: 'CHILD' } } : { id: 'old' }],
      total: deviceList ? 1 : 20
    })
    await first
    assert.equal(c[rowsKey].value[0].id, 'new')
    assert.equal(c[totalKey].value, deviceList ? 1 : 40)
    assert.equal(c.loading.value, false)
  })
}

test('association pagination preserves filters and stops when the dataset shrinks', async () => {
  const calls = []
  const result = await loadAllPages(async path => {
    const query = new URL(path, 'http://audit.invalid').searchParams
    calls.push(query)
    return calls.length === 1 ? { items: items.slice(0, 100), total: 101, mode: 'test' } : { items: [], total: 100 }
  }, '/catalog?status=ENABLED&offset=50&limit=10')
  assert.equal(calls.length, 2)
  assert.equal(calls[1].get('status'), 'ENABLED')
  assert.equal(calls[1].get('page'), '2')
  assert.equal(calls[0].has('offset'), false)
  assert.equal(result.items.length, 100)
  assert.equal(result.mode, 'test')
})

test('association pagination supports totalled and untotalled responses', async () => {
  for (const counted of [true, false]) {
    const result = await loadAllPages(async path => {
      const data = paginated(path)
      return { items: data.items, ...(counted ? { total: data.total } : {}) }
    }, '/catalog')
    assert.equal(result.items.length, 101)
  }
})

test('association pagination propagates a later-page failure instead of returning partial options', async () => {
  await assert.rejects(
    loadAllPages(async path => {
      if (new URL(path, 'http://audit.invalid').searchParams.get('page') === '2') throw new Error('catalog unavailable')
      return paginated(path)
    }, '/catalog'),
    /catalog unavailable/
  )
})

test('device save suppresses duplicate submission and preserves fields after failure', async () => {
  let rejectSave,
    writes = 0
  const errors = []
  const c = component(
    'DevicesView.vue',
    async (path, options) => {
      if (options?.method === 'PUT') {
        writes++
        return new Promise((_, reject) => {
          rejectSave = reject
        })
      }
      return { items: [], total: 0 }
    },
    'save,form,saving,dialog',
    e => errors.push(e)
  )
  Object.assign(c.form, { id: 'device-fixed', name: '烟感', productId: 'product-1' })
  c.dialog.value = true
  const first = c.save()
  await c.save()
  assert.equal(writes, 1)
  assert.equal(c.saving.value, true)
  rejectSave(new Error('offline'))
  await first
  assert.equal(c.saving.value, false)
  assert.equal(c.dialog.value, true)
  assert.equal(c.form.name, '烟感')
  assert.equal(errors.length, 1)
})

test('device edit clears stale gateway links when the role changes', async () => {
  let saved
  const c = component(
    'DevicesView.vue',
    async (path, options) => {
      if (options?.method === 'PUT') {
        saved = JSON.parse(options.body)
        return {}
      }
      return { items: [], total: 0 }
    },
    'save,form'
  )
  Object.assign(c.form, { id: 'device-1', name: '烟感', productId: 'product-1', deviceRole: 'DIRECT', gatewayId: 'old-gateway' })
  await c.save()
  assert.equal(saved.gatewayId, '')
  assert.equal(saved.deviceRole, 'DIRECT')
})

test('product creation offers a published Go version before a legacy package exists', async () => {
  const c = component(
    'ProductsView.vue',
    async path =>
      path === '/api/v2/protocols'
        ? {
            items: [
              {
                definition: { id: 'fire', name: '消防协议' },
                releases: [
                  { version: '1', status: 'PUBLISHED', transport: 'TCP', payloadFormat: 'hex' },
                  { version: '2', status: 'VALIDATED' }
                ]
              }
            ]
          }
        : { items: [], total: 0 },
    'load,protocols'
  )
  await c.load()
  assert.ok(c.protocols.value.some(p => p.id === 'iot-standard@1.0.0'))
  assert.ok(c.protocols.value.some(p => p.id === 'fire@1'))
  assert.ok(!c.protocols.value.some(p => p.id === 'fire@2'))
})

test('instance editor clears previous instance data when creating a new connection', () => {
  const c = component(
    'AccessPointsPanel.vue',
    async () => ({}),
    'editProfile,createProfile,listener',
    undefined,
    new URL('../src/components/', import.meta.url)
  )
  c.editProfile({
    id: 'old',
    mode: 'poll',
    network: 'tcp',
    wireFormat: 'rtu_over_tcp',
    deviceId: 'old-device',
    collectorId: 'old-collector',
    connectionMode: ''
  })
  assert.equal(c.listener.mode, 'poll')
  c.createProfile()
  assert.equal(c.listener.mode, 'listener')
  assert.equal(c.listener.id, '')
  assert.equal(c.listener.deviceId, '')
  assert.equal(c.listener.wireFormat, '')
  assert.equal(c.listener.collectorId, undefined)
})

test('late product binding response cannot change a different instance being edited', async () => {
  let finish
  const c = component(
    'AccessPointsPanel.vue',
    () =>
      new Promise(resolve => {
        finish = resolve
      }),
    'selectProduct,editProfile,listener',
    undefined,
    new URL('../src/components/', import.meta.url)
  )
  const pending = c.selectProduct('old-product')
  c.editProfile({ id: 'current', mode: 'listener', productId: 'new-product', protocolId: 'new-protocol', protocolVersion: '2' })
  finish({ protocolId: 'stale-protocol', version: '1' })
  await pending
  assert.equal(c.listener.protocolId, 'new-protocol')
  assert.equal(c.listener.protocolVersion, '2')
})

async function devicesView(globals) {
  const script = setupScript(new URL('../src/views/DevicesView.vue', import.meta.url))
  const context = vm.createContext({
    ...pageStubs,
    ref: value => ({ value }),
    reactive: v => v,
    computed: fn => ({
      get value() {
        return fn()
      }
    }),
    watch: () => {},
    defineEmits: () => () => {},
    pretty: JSON.stringify,
    onMounted: () => {},
    onBeforeUnmount: () => {},
    window: { addEventListener() {} },
    sessionStorage: { getItem: () => null, removeItem() {} },
    notifyError: e => {
      throw e
    },
    setTimeout,
    clearTimeout,
    URLSearchParams,
    ...globals
  })
  vm.runInContext(
    script +
      '\nglobalThis.state={load,loading,deviceTab,filters,registryPage,registryTotal,registry,unregistered,pendingCount,changeFilter,changeRegistryPage,updatesAvailable,realtime};',
    context
  )
  return context
}

test('实时消息不重载设备列表，手动刷新仍读取最新数据', async () => {
  let requests = 0
  const mountHooks = []
  const mounted = () => mountHooks.forEach(fn => fn())
  const events = new Map()
  const context = await devicesView({
    onMounted: fn => mountHooks.push(fn),
    window: { addEventListener: (k, fn) => events.set(k, fn) },
    api: async () => {
      requests++
      return { items: [] }
    },
    apiAll: async () => {
      requests++
      return { items: [] }
    }
  })
  mounted()
  await new Promise(r => setTimeout(r, 0))
  const initial = requests
  for (let i = 0; i < 10; i++) events.get('iot:realtime')(toRealtimeEvent('device.state', { deviceId: 'demo' }))
  await new Promise(r => setTimeout(r, 0))
  assert.equal(requests, initial, '实时上报不应重新请求整张设备列表')
  assert.equal(context.state.loading.value, false)
  await context.state.load()
  assert.ok(requests > initial, '手动刷新必须仍然有效')
})

test('设备心跳只更新最后活跃时间，运行状态变化或新设备才提示有新数据', async () => {
  const context = await devicesView({ api: async () => ({ items: [] }), apiAll: async () => ({ items: [] }) })
  const s = context.state,
    state = (value, extra = {}) =>
      toRealtimeEvent(
        '/iot/device/state/tenant',
        JSON.stringify({
          deviceId: 'd1',
          businessStatus: 'ONLINE',
          connectionStatus: 'ONLINE',
          dataStatus: 'NORMAL',
          lastSeenAt: value
        }),
        extra.added
      )
  s.registry.value = [{ device: { id: 'd1' }, runtimeState: { deviceId: 'd1', businessStatus: 'ONLINE', lastSeenAt: 1 } }]
  s.realtime(state(2))
  s.realtime(toRealtimeEvent('/iot/parsed/tenant/p/d1/PROPERTY_REPORT', '{}'))
  assert.equal(s.updatesAvailable.value, false, '心跳和解析报文不应提示刷新')
  assert.equal(s.registry.value[0].runtimeState.lastSeenAt, 2)
  s.realtime(toRealtimeEvent('/iot/device/state/tenant', { deviceId: 'other', businessStatus: 'OFFLINE' }))
  assert.equal(s.updatesAvailable.value, false, '不在当前页且不影响筛选的设备不提示')
  s.realtime(toRealtimeEvent('/iot/device/state/tenant', { deviceId: 'd1', businessStatus: 'ALARM' }))
  assert.equal(s.updatesAvailable.value, true)
  s.updatesAvailable.value = false
  s.realtime(state(3, { added: true }))
  assert.equal(s.updatesAvailable.value, true, '新出现的设备需要提示')
  s.updatesAvailable.value = false
  s.filters.runtime = 'OFFLINE'
  s.realtime(toRealtimeEvent('/iot/device/state/tenant', { deviceId: 'other', businessStatus: 'OFFLINE' }))
  assert.equal(s.updatesAvailable.value, true, '可能进入运行状态筛选结果的设备需要提示')
})

test('设备分组、类型、关键字和运行状态交给服务端筛选，切换筛选回到第一页', async () => {
  const requests = []
  const context = await devicesView({
    api: async path => {
      requests.push(path)
      return path.startsWith('/api/v1/devices')
        ? { items: [{ deviceId: 'raw-1' }], total: 3 }
        : { items: [{ device: { id: 'd1' } }], total: 41 }
    },
    apiAll: async () => ({ items: [{ id: 'smoke', category: 'smoke' }] })
  })
  const s = context.state
  const registryQuery = () =>
    new URL(requests.filter(path => path.startsWith('/api/v1/device-registry')).at(-1), 'http://audit.invalid').searchParams
  await s.load()
  assert.equal(s.registryTotal.value, 41)
  assert.equal(s.pendingCount.value, 3)
  assert.equal(registryQuery().get('role'), null)
  assert.equal(registryQuery().get('page'), '1')
  s.changeRegistryPage(3)
  await new Promise(r => setTimeout(r, 0))
  assert.equal(registryQuery().get('page'), '3')
  s.deviceTab.value = 'CHILD'
  s.filters.category = 'smoke'
  s.filters.runtime = 'ALARM'
  s.filters.q = ' 一层 '
  s.changeFilter()
  await new Promise(r => setTimeout(r, 0))
  const query = registryQuery()
  assert.equal(s.registryPage.value, 1)
  assert.equal(query.get('page'), '1')
  assert.equal(query.get('role'), 'CHILD')
  assert.equal(query.get('category'), 'smoke')
  assert.equal(query.get('runtime'), 'ALARM')
  assert.equal(query.get('q'), '一层')
  s.deviceTab.value = 'pending'
  s.changeFilter()
  await new Promise(r => setTimeout(r, 0))
  assert.match(requests.at(-1), /^\/api\/v1\/devices\?unregistered=true&page=1&pageSize=20$/)
  assert.equal(s.unregistered.value[0].deviceId, 'raw-1')
})

function fixture(api, { allowed = () => false, notified = [] } = {}) {
  const script = setupScript(new URL('../src/views/RawView.vue', import.meta.url))
  const warnings = []
  const context = vm.createContext({
    ...pageStubs,
    ref,
    reactive,
    computed,
    watch,
    permissionState: reactive({ accessVersion: 'v1' }),
    defineEmits() {},
    onMounted() {},
    api,
    apiAll: (path, options) => loadAllPages(api, path, options),
    can: allowed,
    URLSearchParams,
    UiMessage: { warning: text => warnings.push(text), success() {} },
    notifyError: error => notified.push(error),
    download: async () => {},
    messageTypeLabel: x => x
  })
  return {
    ...vm.runInContext(
      script +
        '\n;({filters, appliedFilters, page, items, total, selection, load, search, resetFilters, recentHours, changePage, parseState, loadError, deviceName, productName, detailParseTag, show, opening, downloadOne, downloading})',
      context
    ),
    warnings,
    notified
  }
}

test('raw filters combine criteria, preserve applied filters on pagination and reset all fields', async () => {
  const requests = []
  const f = fixture(async url => {
    requests.push(new URL(url, 'http://test').searchParams)
    return { items: [], total: 0 }
  })
  Object.assign(f.filters.value, {
    deviceId: ' d ',
    messageId: 'raw-1',
    productId: 'p',
    protocol: 'json',
    payloadFormat: 'json',
    parseStatus: 'PARSED',
    messageType: 'ALARM_REPORT',
    parser: 'json_parser',
    range: [100, 200]
  })
  f.page.value = 3
  await f.search()
  const q = requests.at(-1)
  assert.equal(q.get('deviceId'), 'd')
  assert.equal(q.get('page'), '1')
  for (const key of ['messageId', 'productId', 'protocol', 'payloadFormat', 'parseStatus', 'messageType', 'parser'])
    assert.equal(q.get(key), f.filters.value[key])
  assert.equal(q.get('start'), '100')
  assert.equal(q.get('end'), '200')
  f.filters.value.deviceId = 'not-applied'
  f.filters.value.range[0] = 50
  f.changePage(2)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(requests.at(-1).get('deviceId'), 'd')
  assert.equal(requests.at(-1).get('start'), '100')
  assert.equal(requests.at(-1).get('page'), '2')
  await f.resetFilters()
  assert.deepEqual([...requests.at(-1).keys()].sort(), ['page', 'pageSize'])
  assert.equal(f.page.value, 1)
  f.filters.value.range = [300, 100]
  const count = requests.length
  await f.search()
  assert.equal(requests.length, count)
  assert.equal(f.warnings.length, 1)
  await f.recentHours(24)
  assert.equal(Number(requests.at(-1).get('end')) - Number(requests.at(-1).get('start')), 86400000)
})

test('raw paging continues after the previous page and falls back to page numbers for jumps', async () => {
  const requests = []
  const f = fixture(async url => {
    const q = new URL(url, 'http://test').searchParams
    requests.push(q)
    return { items: [{ messageId: `m${q.get('page')}` }], total: 100, nextCursor: `cursor-after-${q.get('page')}` }
  })
  await f.search()
  assert.equal(requests.at(-1).get('after'), null)
  await f.changePage(2)
  assert.equal(requests.at(-1).get('after'), 'cursor-after-1')
  await f.changePage(3)
  assert.equal(requests.at(-1).get('after'), 'cursor-after-2')
  await f.changePage(5)
  assert.equal(requests.at(-1).get('after'), null, '跳页时没有上一页的位置，按页码读取')
  await f.changePage(2)
  assert.equal(requests.at(-1).get('after'), 'cursor-after-1', '已读过的页沿用记录的位置')
  f.filters.value.deviceId = 'd'
  await f.search()
  await f.changePage(2)
  assert.equal(requests.at(-1).get('after'), 'cursor-after-1', '换筛选后从第一页重新记录')
  assert.equal(requests.at(-1).get('deviceId'), 'd')
})

test('late raw responses cannot overwrite a newer filter result; failed queries clear stale rows', async () => {
  const pending = []
  const f = fixture(() => new Promise((resolve, reject) => pending.push({ resolve, reject })))
  f.filters.value.deviceId = 'old'
  const old = f.search()
  f.filters.value.deviceId = 'new'
  const current = f.search()
  pending[1].resolve({ items: [{ messageId: 'new' }], total: 1 })
  await current
  pending[0].resolve({ items: [{ messageId: 'old' }], total: 99 })
  await old
  assert.equal(f.items.value[0].messageId, 'new')
  assert.equal(f.total.value, 1)
  f.selection.value = [{ messageId: 'new' }]
  const failed = f.load()
  assert.equal(f.selection.value.length, 0)
  pending[2].reject(new Error('原始报文服务暂不可用'))
  await failed
  assert.equal(f.items.value.length, 0)
  assert.equal(f.loadError.value, '原始报文服务暂不可用')
  assert.equal(f.notified.length, 0, '查询失败只在表格上方显示一处错误，不再同时弹出提示')
  assert.equal(f.parseState({ parseError: 'invalid' }).label, '解析失败')
  assert.equal(f.parseState({ parsed: true, parseError: 'old error', parsedMessageType: 'ALARM_REPORT' }).tone, 'success')
})

test('原始报文按当前账户可见的设备和产品资料显示名称，详情与下载不重复请求', async () => {
  const requests = []
  let finishDetail
  const f = fixture(
    async url => {
      requests.push(url)
      const path = new URL(url, 'http://test')
      if (path.pathname === '/api/v1/raw-messages')
        return {
          items: [
            { messageId: 'raw-1', deviceId: 'd1', productId: 'p1' },
            { messageId: 'raw-2', deviceId: 'd1', productId: 'p1' },
            { messageId: 'raw-3', deviceId: 'hidden', productId: 'p2' }
          ],
          total: 3
        }
      if (path.pathname === '/api/v1/device-registry') {
        const q = path.searchParams.get('q')
        return { items: q === 'd1' ? [{ device: { id: 'd1-backup', name: '备用' } }, { device: { id: 'd1', name: '一层烟感' } }] : [] }
      }
      if (path.pathname === '/api/v1/products') return { items: [{ id: 'p1', name: '烟感模板' }], total: 1 }
      if (path.pathname.startsWith('/api/v1/raw-messages/')) return new Promise(resolve => (finishDetail = resolve))
      return { items: [] }
    },
    { allowed: () => true }
  )
  await f.load()
  await new Promise(resolve => setTimeout(resolve, 0))
  assert.equal(f.deviceName('d1'), '一层烟感')
  assert.equal(f.deviceName('hidden'), '', '看不到的设备只显示编号')
  assert.equal(f.productName('p1'), '烟感模板')
  assert.equal(requests.filter(url => url.includes('device-registry') && url.includes('q=d1')).length, 1, '同一设备只查询一次')
  await f.load()
  await new Promise(resolve => setTimeout(resolve, 0))
  assert.equal(requests.filter(url => url.includes('device-registry')).length, 2, '已解析的名称直接复用')
  // Products are looked up by ID like devices: once per ID, reused on the next load.
  assert.equal(requests.filter(url => url.startsWith('/api/v1/products') && url.includes('q=p1')).length, 1)
  assert.equal(requests.filter(url => url.startsWith('/api/v1/products')).length, 2)

  const first = f.show('raw-1')
  f.show('raw-1')
  assert.equal(f.opening.value, 'raw-1')
  finishDetail({ parseStatus: 'FAILED', message: { messageId: 'raw-1', deviceId: 'd1' } })
  await first
  assert.equal(requests.filter(url => url === '/api/v1/raw-messages/raw-1').length, 1, '详情打开期间重复点击不重复请求')
  assert.equal(f.opening.value, '')
  assert.equal(f.detailParseTag('FAILED').type, 'danger', '详情中的解析失败与列表一样以红色显示')
})

test('没有设备与产品读取权限时原始报文只显示编号，不发起资料请求', async () => {
  const requests = []
  const f = fixture(async url => {
    requests.push(url)
    return { items: [{ messageId: 'raw-1', deviceId: 'd1', productId: 'p1' }], total: 1 }
  })
  await f.load()
  await new Promise(resolve => setTimeout(resolve, 0))
  assert.deepEqual(
    requests.map(url => url.split('?')[0]),
    ['/api/v1/raw-messages']
  )
  assert.equal(f.deviceName('d1'), '')
})

test('alarm list batches alarm events and ignores device state events', async () => {
  const script = setupScript(new URL('../src/views/AlarmsView.vue', import.meta.url))
  const timers = [],
    hooks = [],
    listeners = new Map()
  let requests = 0
  const context = vm.createContext({
    ...pageStubs,
    ref,
    reactive,
    computed,
    defineEmits: () => () => {},
    onMounted: fn => hooks.push(fn),
    onBeforeUnmount() {},
    api: async () => {
      requests++
      return { items: [], total: 0 }
    },
    alarmQuery: () => '',
    notifyError: error => {
      throw error
    },
    setTimeout: callback => {
      timers.push(callback)
      return timers.length
    },
    clearTimeout() {},
    window: { addEventListener: (name, fn) => listeners.set(name, fn), removeEventListener() {}, setTimeout() {}, clearTimeout() {} }
  })
  vm.runInContext(script, context)
  // The realtime subscription registers first; the page's own mount hook is not needed here.
  hooks[0]()
  const send = topic => listeners.get('iot:realtime')({ detail: toRealtimeEvent(topic, '{}') })
  send('/iot/device/state/tenant/product/device')
  assert.equal(timers.length, 0)
  send('/iot/alarm/raised/tenant/product/device')
  send('/iot/alarm/recovered/tenant/product/device')
  assert.equal(timers.length, 1)
  timers[0]()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(requests, 1)
})

test('告警详情及附件状态刷新拒绝较晚返回的旧选择和旧状态', async () => {
  const requests = []
  const c = component(
    'AlarmsView.vue',
    path => (path.includes('/ai/') ? Promise.resolve({}) : new Promise(resolve => requests.push({ path, resolve }))),
    'show,detail,detailVisible,refreshMediaDetail,handleDetailClosed'
  )
  const first = c.show('alarm-a'),
    second = c.show('alarm-b')
  requests[1].resolve({ alarmId: 'alarm-b' })
  await second
  requests[0].resolve({ alarmId: 'alarm-a' })
  await first
  assert.equal(c.detail.value.alarmId, 'alarm-b')
  const oldRefresh = c.refreshMediaDetail(),
    newRefresh = c.refreshMediaDetail()
  requests[3].resolve({ alarmId: 'alarm-b', state: 'stored' })
  await newRefresh
  requests[2].resolve({ alarmId: 'alarm-b', state: 'pending' })
  await oldRefresh
  assert.equal(c.detail.value.state, 'stored')
  const closedRefresh = c.refreshMediaDetail()
  c.detailVisible.value = false
  c.handleDetailClosed()
  requests[4].resolve({ alarmId: 'alarm-b', state: 'late' })
  await closedRefresh
  assert.equal(c.detail.value.state, 'stored')
})

test('设备详情跳转保留设备范围，分页和状态筛选不会扩大查询范围', () => {
  const navigation = alarmNavigation('{"deviceId":"device-a"}')
  const query = alarmQuery({ ...navigation, status: 'CLOSED', level: 'LOW' }, 2, 20)
  assert.equal(query.get('deviceId'), 'device-a')
  assert.equal(query.get('status'), 'CLOSED')
  assert.equal(query.get('page'), '2')
  assert.equal(alarmQuery({}, 1, 20).has('deviceId'), false)
})

test('告警详情跳转与无效导航数据兼容', () => {
  assert.deepEqual(alarmNavigation('{"alarmId":"alarm-a"}'), { deviceId: '', alarmId: 'alarm-a' })
  for (const raw of [null, '{broken', 'null', '{"deviceId":{}}']) {
    assert.deepEqual(alarmNavigation(raw), { deviceId: '', alarmId: '' })
  }
})

test('device ring preserves all states including future unknown codes', () => {
  const rows = ringSegments(deviceSegments({ ONLINE: 2, OFFLINE: 1, SUSPECTED_OFFLINE: 3, NEVER_SEEN: 4, FUTURE: 2 }))
  assert.equal(
    rows.reduce((sum, v) => sum + v.count, 0),
    12
  )
  assert.equal(Math.round(rows.reduce((sum, v) => sum + v.percent, 0)), 100)
  assert.equal(rows.find(v => v.key === 'SUSPECTED_OFFLINE').name, '疑似离线')
  assert.ok(ringSegments(deviceSegments()).every(v => v.percent === 0 && v.offset === 0))
})
test('product chart keeps top five and accounts for every remaining product', () => {
  const products = Array.from({ length: 9 }, (_, i) => ({ key: String(i), name: `Product ${i}`, count: i + 1 }))
  const bars = productBars(products)
  assert.equal(bars.length, 6)
  assert.equal(bars[0].count, 9)
  assert.equal(bars[5].count, 10)
  assert.equal(
    bars.reduce((sum, v) => sum + v.count, 0),
    45
  )
})
test('trend handles no alarms, small counts and spikes without fractional count ticks', () => {
  for (const values of [[], [0, 0], [1, 0, 1], [0, 12001, 0]]) {
    const chart = trendGeometry(values.map((count, i) => ({ date: String(i), count })))
    assert.ok(chart.ticks.every(t => Number.isInteger(t.value)))
    assert.ok(chart.points.every(p => Number.isFinite(p.x) && p.x >= chart.left && p.x <= 672 && p.y >= 32 && p.y <= 204))
  }
  const spike = trendGeometry([
    { date: 'a', count: 0 },
    { date: 'b', count: 99999999 }
  ])
  assert.deepEqual(
    spike.ticks.map(t => t.label),
    ['0', '2,500万', '5,000万', '7,500万', '1亿']
  )
  assert.ok(spike.left > 44)
  assert.deepEqual(
    trendGeometry([{ date: 'a', count: 9999 }]).ticks.map(t => t.label),
    ['0', '2,500', '5,000', '7,500', '1万']
  )
})
test('dashboard counts abbreviate large values so cards and ring centers stay inside their bounds', () => {
  assert.deepEqual(
    [0, 9999, 12345, 99996, 12345678, 99995000, 123456789, -3, 'bad'].map(v => compactCount(v)),
    ['0', '9,999', '1.2万', '10万', '1,235万', '1亿', '1.2亿', '0', '0']
  )
})
function dashboardSetup(api, can = () => false) {
  const script = setupScript(new URL('../src/views/DashboardView.vue', import.meta.url))
  let cleanup
  const context = vm.createContext({
    ref,
    computed,
    api,
    can,
    deviceSegments,
    ringSegments,
    productBars,
    dashboardDistributions,
    alarmLevels: {},
    AbortController,
    setTimeout,
    clearTimeout,
    notifyError() {},
    defineEmits: () => () => {},
    onMounted() {},
    onBeforeUnmount(fn) {
      cleanup = fn
    },
    window: { removeEventListener() {} }
  })
  return {
    ...vm.runInContext(script + '\n;({load,data,days,loading,loadError,fire,fireError,fireAllowed})', context),
    cleanup: () => cleanup()
  }
}
test('range switching rejects late responses and retains last good snapshot on failure', async () => {
  const requests = []
  const c = dashboardSetup(path =>
    path.includes('/alarms?') ? Promise.resolve({ items: [] }) : new Promise((resolve, reject) => requests.push({ resolve, reject }))
  )
  const first = c.load()
  c.days.value = 30
  const second = c.load()
  requests[1].resolve({ days: 30 })
  await second
  requests[0].resolve({ days: 7 })
  await first
  assert.equal(c.data.value.days, 30)
  const failed = c.load()
  requests[2].reject(new Error('offline'))
  await failed
  assert.equal(c.data.value.days, 30)
  assert.match(c.loadError.value, /刷新失败/)
  assert.equal(c.loading.value, false)
  const pending = c.load()
  c.cleanup()
  requests[3].resolve({ days: 7 })
  await pending
  assert.equal(c.data.value.days, 30)
})
test('消防站概况按菜单权限读取，读取失败不影响运行总览其他数据', async () => {
  const paths = []
  const hidden = dashboardSetup(path => {
    paths.push(path)
    return Promise.resolve(path.includes('/alarms?') ? { items: [] } : { days: 7 })
  })
  await hidden.load()
  assert.equal(hidden.fireAllowed.value, false)
  assert.ok(!paths.some(path => path.includes('fire-stations')))
  let fail = false
  const c = dashboardSetup(
    path =>
      path.includes('fire-stations')
        ? fail
          ? Promise.reject(new Error('offline'))
          : Promise.resolve({ stations: 2, activeDispatches: 1 })
        : Promise.resolve(path.includes('/alarms?') ? { items: [] } : { days: 7 }),
    permission => permission === 'menu:fireStations'
  )
  await c.load()
  await new Promise(resolve => setTimeout(resolve))
  assert.equal(c.fire.value.stations, 2)
  assert.equal(c.fireError.value, '')
  fail = true
  await c.load()
  await new Promise(resolve => setTimeout(resolve))
  assert.equal(c.data.value.days, 7)
  assert.equal(c.loadError.value, '')
  assert.equal(c.fire.value.stations, 2)
  assert.match(c.fireError.value, /刷新失败/)
})

test('new distributions preserve totals, unknown codes and type ranking overflow', () => {
  const source = {
    alarmStatuses: { ACTIVE: 7, ACKED: 2, FUTURE: 1 },
    connections: { CONNECTED: 3, UNKNOWN: 1 },
    dataStatuses: { ACTIVE: 2, SILENT: 2 },
    alarmTypes: {
      FIRE: 9,
      SMOKE_DETECTED: 8,
      DEVICE_FAULT: 7,
      DEVICE_OFFLINE: 6,
      HIGH_TEMPERATURE: 5,
      GAS_LEAK: 4,
      WATER_PRESSURE_LOW: 3,
      FUTURE: 2,
      UNKNOWN: 1
    }
  }
  const charts = dashboardDistributions(source)
  assert.ok(charts.every(chart => chart.available))
  assert.deepEqual(
    charts.map(chart => chart.items.reduce((sum, item) => sum + item.count, 0)),
    [10, 45, 4, 4]
  )
  assert.equal(charts[0].items.at(-1).name, '其他')
  assert.equal(charts[1].items.length, 6)
  assert.equal(charts[1].items.at(-1).count, 10)
  assert.equal(charts[1].items[0].name, '火灾告警')
  assert.ok(dashboardDistributions().every(chart => !chart.available))
  assert.ok(
    dashboardDistributions({ alarmStatuses: {}, alarmTypes: {}, connections: {}, dataStatuses: {} }).every(
      chart => chart.available && chart.items.every(item => item.count === 0)
    )
  )
  assert.equal(statusSegments({ ACTIVE: -1, FUTURE: 'bad' }, { ACTIVE: '活跃' })[0].count, 0)
})

test('通知窗口溢出不伪报新设备，不重载设备表格', () => {
  let calls = 0
  const c = component(
    'DevicesView.vue',
    async () => {
      calls++
      return { items: [], total: 0 }
    },
    'realtime,updatesAvailable'
  )
  c.realtime(toRealtimeEvent('/iot/snapshot/refresh/tenant', '{}'))
  assert.equal(c.updatesAvailable.value, false)
  assert.equal(calls, 0)
  c.realtime(toRealtimeEvent('/iot/device/added/tenant', '{"total":601}'))
  assert.equal(c.updatesAvailable.value, true, '授权范围内出现新设备时应提示手动刷新')
  assert.equal(calls, 0)
})

for (const scenario of ['untested', 'failed-test', 'changed-after-test']) {
  test(`model configuration saves when ${scenario}`, async () => {
    const requests = []
    const c = component(
      'AiProvidersView.vue',
      async (url, options) => {
        requests.push({ url, options })
        if (url.endsWith('/test')) return { success: scenario === 'changed-after-test', error: 'unavailable' }
        if (options?.method === 'PUT') return JSON.parse(options.body)
        return { items: [], active: { id: 'deepseek' }, config: { provider: 'deepseek', model: 'saved-model', apiKeyConfigured: true } }
      },
      'providerForm,testProviderConfig,applyProviderConfig,providerError'
    )
    c.providerForm.apiKey = 'test-key'
    if (scenario !== 'untested') await c.testProviderConfig()
    if (scenario === 'changed-after-test') c.providerForm.model = 'updated-model'
    const model = c.providerForm.model
    await c.applyProviderConfig()
    const saves = requests.filter(request => request.options?.method === 'PUT')
    assert.equal(saves.length, 1)
    assert.equal(JSON.parse(saves[0].options.body).model, model)
    assert.equal(c.providerError.value, '')
  })
}

test('一次返回全部记录的列表在前端分页，列表变短时页码回到最后一页', async () => {
  const rows = ref(Array.from({ length: 45 }, (_, i) => i + 1))
  const page = ref(3),
    pageSize = ref(20)
  const { paged, total } = clientPagination(rows, page, pageSize)
  assert.equal(total.value, 45)
  assert.deepEqual(paged.value, [41, 42, 43, 44, 45])
  // 重新加载期间列表暂时为空，不把页码改回第一页。
  rows.value = []
  await nextTick()
  assert.equal(page.value, 3)
  rows.value = Array.from({ length: 25 }, (_, i) => i + 1)
  await nextTick()
  assert.equal(page.value, 2)
  assert.deepEqual(paged.value, [21, 22, 23, 24, 25])
  pageSize.value = 50
  await nextTick()
  assert.equal(page.value, 1)
  assert.equal(paged.value.length, 25)
})

test('catalog loading reads pages a few at a time, keeps their order and stops at 50 pages', async () => {
  let inFlight = 0,
    peak = 0
  const requested = []
  const result = await loadAllPages(async path => {
    const page = Number(new URL(path, 'http://audit.invalid').searchParams.get('page'))
    requested.push(page)
    inFlight++
    peak = Math.max(peak, inFlight)
    await new Promise(resolve => setTimeout(resolve, page % 3))
    inFlight--
    return { items: Array.from({ length: 100 }, (_, i) => `${page}-${i}`), total: 10000 }
  }, '/catalog')
  assert.equal(requested.length, 50)
  assert.ok(peak <= 4, `at most four pages in flight, saw ${peak}`)
  assert.equal(result.items.length, 5000)
  assert.equal(result.items[100], '2-0')
  assert.equal(result.items.at(-1), '50-99')
  assert.equal(result.truncated, true)
})

test('realtime events carry their kind, parsed body and device', () => {
  const state = toRealtimeEvent('/iot/device/state/t', '{"deviceId":"d10","businessStatus":"ONLINE"}', true)
  assert.deepEqual([state.kind, state.deviceId, state.added, state.data.businessStatus], ['state', 'd10', true, 'ONLINE'])
  assert.equal(toRealtimeEvent('/iot/alarm/raised/t', '{"alarmId":"a1","deviceId":"d1"}').kind, 'alarm')
  assert.equal(toRealtimeEvent('/iot/device/added/t', '{"total":3}').kind, 'deviceAdded')
  assert.equal(toRealtimeEvent('/iot/snapshot/refresh/t', '{}').kind, 'refresh')
  assert.equal(toRealtimeEvent('/iot/ui-action/t', '{}').kind, 'uiAction')
  const garbled = toRealtimeEvent('/iot/parsed/t/p/d1/PROPERTY_REPORT', 'not json')
  assert.deepEqual([garbled.kind, garbled.data, garbled.deviceId], ['parsed', null, ''])
})
