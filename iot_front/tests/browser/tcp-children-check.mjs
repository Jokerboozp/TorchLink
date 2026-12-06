// Real Chromium + built Vue assets + isolated Go API. No browser packages needed.
import { startBrowser } from '../helpers/browser.mjs'
import assert from 'node:assert/strict'
let browser, snapshot
try {
  browser = await startBrowser({ timeout: 25000 })
  const { call, evaluate, until } = browser
  snapshot = () => evaluate('document.body.innerText.slice(0,7000)')
  await call('Page.enable')
  await call('Page.addScriptToEvaluateOnNewDocument', {
    source: `localStorage.setItem('iot_token',${JSON.stringify(process.env.IOT_TEST_TOKEN)});localStorage.setItem('iot_tenant','tenant');localStorage.setItem('iot_role','admin');localStorage.setItem('iot_user','browser-test');`
  })
  await call('Page.navigate', { url: process.env.IOT_TEST_ORIGIN })
  const click = async text =>
    until(
      () =>
        evaluate(
          `(()=>{const e=[...document.querySelectorAll('button')].find(e=>e.textContent.trim()===${JSON.stringify(text)}&&e.getClientRects().length&&!e.disabled);if(!e)return false;e.click();return true})()`
        ),
      text
    )
  const drawer = "[...document.querySelectorAll('.n-drawer')].find(e=>e.getClientRects().length)"
  await click('设备管理')
  // 主设备行：按设备编号定位，打开连接详情。
  await until(() =>
    evaluate(
      `(()=>{const row=[...document.querySelectorAll('.n-data-table-tbody .n-data-table-tr')].find(e=>e.querySelector('small.subline')?.textContent.trim()==='main-1');const button=[...(row?.querySelectorAll('.row-actions button')||[])].find(e=>e.textContent.trim()==='详情');if(!button)return false;button.click();return true})()`
    )
  )
  await until(() => evaluate(`${drawer}?.textContent.includes('子设备（1）')`))
  assert.ok(await evaluate(`${drawer}.textContent.includes('sensor')`))
  await click('查看子设备')
  await until(() => evaluate(`${drawer}?.textContent.includes('所属主设备')`))
  assert.ok(await evaluate(`${drawer}.textContent.includes('主设备通信会话')`))
  await click('main-1')
  await until(() => evaluate(`${drawer}?.textContent.includes('子设备（1）')`))
  await call('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true })
  await until(() => evaluate(`${drawer}.getBoundingClientRect().width<=390`))
  await evaluate(`${drawer}.querySelector('.n-base-close').click()`)
  await until(() => evaluate(`!${drawer}`))
  await call('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false })
  // 当前模板入口保存候选配置；已有主设备的正式连接须经隔离验证后才能切换。
  await click('设备模板')
  await until(
    () =>
      evaluate(
        `(()=>{const row=[...document.querySelectorAll('.n-data-table-tbody .n-data-table-tr')].find(e=>e.querySelector('td')?.textContent.trim().startsWith('parent'));const button=[...(row?.querySelectorAll('button')||[])].find(e=>e.textContent.trim()==='连接与验收');if(!button)return false;button.click();return true})()`
      ),
    '模板公共连接'
  )
  await until(
    () => evaluate(`document.querySelector('.preparation-profile input[aria-label="子设备类型"]')?.value==='smoke'`),
    '保留现有子设备映射'
  )
  await until(
    () => evaluate(`document.querySelector('.preparation-profile .access-binding')?.textContent.includes('已绑定协议：sensor ·')`),
    '子设备协议绑定'
  )
  await evaluate(
    `(()=>{const e=document.querySelector('.preparation-profile input[aria-label="子设备类型"]');e.value='heat';e.dispatchEvent(new Event('input',{bubbles:true}))})()`
  )
  await click('保存草稿')
  const api = path =>
    fetch(process.env.IOT_TEST_ORIGIN + path, { headers: { Authorization: 'Bearer ' + process.env.IOT_TEST_TOKEN } }).then(
      async response => {
        assert.equal(response.status, 200)
        return response.json()
      }
    )
  await until(
    async () =>
      (await api('/api/v1/products/parent/preparation')).candidate.profiles.some(p =>
        p.childProducts?.some(c => c.type === 'heat' && c.productId === 'sensor')
      ),
    '候选映射持久化'
  )
  const profiles = await api('/api/v2/device-access-profiles')
  assert.equal(
    profiles.items.find(p => p.id === 'listen').childProducts[0].type,
    'smoke',
    'saving a candidate must not switch the running listener'
  )
  await call('Page.navigate', { url: process.env.IOT_TEST_ORIGIN })
  await click('设备模板')
  await until(() =>
    evaluate(
      `(()=>{const row=[...document.querySelectorAll('.n-data-table-tr')].find(e=>e.querySelector('td')?.textContent.trim().startsWith('parent'));const b=[...(row?.querySelectorAll('button')||[])].find(e=>e.textContent.trim()==='连接与验收');if(!b)return false;b.click();return true})()`
    )
  )
  await until(
    () => evaluate(`document.querySelector('.preparation-profile input[aria-label="子设备类型"]')?.value==='heat'`),
    '刷新后恢复候选映射'
  )
  console.log(
    'PASS parent/child navigation, narrow drawer, bound child protocol, saved candidate mapping, unchanged live listener and reload persistence'
  )
} catch (e) {
  if (snapshot) console.error(await snapshot())
  throw e
} finally {
  await browser?.close()
}
