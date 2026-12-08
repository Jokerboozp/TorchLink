import { delay } from '../helpers/browser.mjs'
import { withAccessBrowser } from '../helpers/access-browser.mjs'

await withAccessBrowser(
  async ({ auth, tenant, user, origin, call, evaluate, until, click, fill, request, login, shot, errors, grantView }) => {
    const suffix = Date.now(),
      username = 'demo-scope-' + suffix,
      secret = crypto.randomUUID() + 'Aa1'
    try {
      const registry = (await request(auth.accessToken, 'GET', '/api/v1/device-registry?pageSize=100')).value.items
      const alarms = (await request(auth.accessToken, 'GET', '/api/v1/alarms?pageSize=100')).value.items
      const allowedAlarm = alarms.find(a => registry.some(d => d.device.id === a.deviceId && d.device.deviceRole === 'DIRECT'))
      if (!allowedAlarm) throw Error('缺少带告警的演示独立设备')
      const allowed = registry.find(d => d.device.id === allowedAlarm.deviceId).device
      const forbidden = registry.find(d => d.device.id !== allowed.id).device
      await call('Page.addScriptToEvaluateOnNewDocument', {
        source:
          'for(const [k,v] of Object.entries(' +
          JSON.stringify({ iot_token: auth.accessToken, iot_tenant: tenant, iot_role: 'admin', iot_user: user, iot_permissions: '["*"]' }) +
          '))localStorage.setItem(k,v)'
      })
      await call('Page.navigate', { url: origin })
      await until(() => evaluate(`!!document.querySelector('.nav-item[aria-label="用户与权限"]')`))
      await evaluate(`document.querySelector('.nav-item[aria-label="用户与权限"]').click()`)
      await delay(600)
      await click('用户管理')
      await click('添加用户')
      await fill('用户名', username)
      await fill('显示名称', '演示 · 指定设备用户')
      await fill('初始密码', secret)
      if (!(await evaluate(`document.querySelector('.ui-dialog input[disabled]')?.value===${JSON.stringify(tenant)}`)))
        throw Error('新增用户未显示租户')
      await evaluate(`document.querySelector('input[value="selected"]').click()`)
      await until(
        () =>
          evaluate(
            `(() => {const row = [...document.querySelectorAll('.device-scope-list li')].find(e=>e.querySelector('.device-scope-detail')?.firstChild?.textContent.trim()===${JSON.stringify(allowed.id)}); const box = row?.querySelector('[role="checkbox"]'); box?.click(); return !!box})()`
          ),
        'device checkbox'
      )
      for (const name of ['设备管理', '告警中心', '运行总览']) await grantView(name)
      await shot('device-scope-form')
      await click('创建用户')
      await until(() => evaluate(`![...document.querySelectorAll('.ui-dialog')].some(e=>e.getClientRects().length)`))
      const { accessToken: token, permissions } = await login(username, secret)
      for (const path of ['/api/v1/device-registry', '/api/v1/alarms']) {
        const r = await request(token, 'GET', path)
        if (r.status !== 200) throw Error('授权列表无法打开')
        if (r.value.items.some(v => (v.device?.id || v.deviceId) !== allowed.id))
          throw Error(`列表包含未授权设备 ${path}: ${r.value.items.map(v => v.device?.id || v.deviceId)} / ${allowed.id}`)
      }
      if ((await request(token, 'GET', '/api/v1/device-registry/' + forbidden.id + '/connection')).status !== 404)
        throw Error('直接访问未授权设备未拒绝')
      const events = await request(token, 'GET', '/api/v1/events')
      if (
        events.status !== 200 ||
        events.value.alarms.some(a => a.deviceId !== allowed.id) ||
        events.value.devices.some(d => d.deviceId !== allowed.id)
      )
        throw Error('消息范围错误')
      if ((await request(token, 'POST', '/api/v1/mqtt/token', {})).status !== 403) throw Error('受限用户仍能获取MQTT订阅令牌')
      // Replace the admin bootstrap for this isolated browser with the real user session.
      await call('Page.addScriptToEvaluateOnNewDocument', {
        source:
          'for(const [k,v] of Object.entries(' +
          JSON.stringify({
            iot_token: token,
            iot_tenant: tenant,
            iot_role: 'operator',
            iot_user: username,
            iot_permissions: JSON.stringify(permissions)
          }) +
          '))localStorage.setItem(k,v)'
      })
      await call('Page.reload')
      await until(() => evaluate(`!!document.querySelector('.nav-item[aria-label="设备管理"]')`))
      await evaluate(`document.querySelector('.nav-item[aria-label="设备管理"]').click()`)
      await delay(700)
      const text = await evaluate(`document.querySelector('.data-table-card').innerText`)
      if (!text.includes(allowed.id) || text.includes(forbidden.id)) throw Error('实际设备页面范围错误')
      await shot('device-scope-devices')
      await evaluate(`document.querySelector('.nav-item[aria-label="告警中心"]').click()`)
      await delay(700)
      await shot('device-scope-alarms')
      // API scope has been checked above. A browser-only event verifies popup rendering.
      await evaluate(
        `window.dispatchEvent(new CustomEvent('iot:realtime',{detail:{topic:'/iot/alarm/raised/'+${JSON.stringify(tenant)},payload:JSON.stringify(${JSON.stringify({ ...allowedAlarm, alarmId: 'scope-popup-fixture', triggerId: 'scope-popup-trigger', status: 'ACTIVE', lastTriggeredAt: Date.now() })})}}))`
      )
      await until(() => evaluate(`!!document.querySelector('.global-alert-popup')`))
      await shot('device-scope-popup')
      if (errors.length) throw Error(errors.join('\n'))
      console.log(
        '通过：真实UI设置所属租户与单台设备授权；真实设备、告警、消息API及页面只返回授权设备；越权详情和MQTT令牌拒绝；授权告警弹窗渲染通过（弹窗使用浏览器内样本）。'
      )
    } finally {
      await fetch(origin + '/api/v1/access/users/' + username, {
        method: 'DELETE',
        headers: { Authorization: 'Bearer ' + auth.accessToken }
      })
    }
  }
)
