import { delay } from '../helpers/browser.mjs'
import { withAccessBrowser } from '../helpers/access-browser.mjs'

await withAccessBrowser(async ({ auth, tenant, user, origin, call, evaluate, until, click, fill, request, login, shot, grantView }) => {
  const suffix = Date.now(),
    username = 'demo-user-' + suffix,
    secret = crypto.randomUUID() + 'Aa1'
  await call('Page.navigate', { url: origin })
  await until(() => evaluate(`!!document.querySelector('.login-form input[type=password]')`))
  await delay(350)
  await shot('login-new')
  await call('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true })
  await delay(150)
  if (!(await evaluate('document.documentElement.scrollWidth<=window.innerWidth+2'))) throw Error('登录页窄屏溢出')
  await shot('login-mobile')
  await call('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1050, deviceScaleFactor: 1, mobile: false })
  const setSession = async (token, role, username, permissions) =>
    evaluate(
      `(()=>{const s=${JSON.stringify({ iot_token: token, iot_tenant: tenant, iot_role: role, iot_user: username, iot_permissions: JSON.stringify(permissions) })};for(const [k,v] of Object.entries(s))localStorage.setItem(k,v)})()`
    )
  await setSession(auth.accessToken, 'admin', user, ['*'])
  await call('Page.reload')
  await until(() => evaluate(`!!document.querySelector('.nav-item[aria-label="用户与权限"]')`))
  await delay(400)
  await evaluate(`document.querySelector('.app-topbar__toggle').click()`)
  await delay(250)
  if (!(await evaluate(`document.querySelector('.app-sidebar').getBoundingClientRect().width<80`))) throw Error('侧栏未折叠')
  await call('Page.reload')
  await until(() => evaluate(`!!document.querySelector('.app-topbar__toggle')`))
  await delay(250)
  if (!(await evaluate(`document.querySelector('.app-sidebar').getBoundingClientRect().width<80`))) throw Error('侧栏折叠状态未保留')
  await evaluate(`document.querySelector('.app-topbar__toggle').click()`)
  await evaluate(`document.querySelector('.account').click()`)
  await delay(100)
  if (
    await evaluate(
      `[...document.querySelectorAll('.n-dropdown-menu')].filter(e=>e.getClientRects().length).some(e=>e.innerText.includes('租户'))`
    )
  )
    throw Error('用户下拉仍显示租户')
  await evaluate(`document.querySelector('.account').click()`)
  await evaluate(`document.querySelector('.nav-item[aria-label="用户与权限"]').click()`)
  await delay(800)
  await click('角色管理')
  await click('添加角色')
  await fill('角色名称', '演示 · 设备查看角色 ' + suffix)
  await shot('access-role-form')
  await grantView('设备管理')
  await click('创建角色')
  await until(() => evaluate(`![...document.querySelectorAll('.ui-dialog')].some(e=>e.getClientRects().length)`))
  const { value } = await request(auth.accessToken, 'GET', '/api/v1/access/roles')
  const roleId = value.items.find(role => role.name === '演示 · 设备查看角色 ' + suffix).id
  await click('用户管理')
  await click('添加用户')
  await fill('用户名', username)
  await fill('显示名称', '演示 · 只读用户')
  await fill('初始密码', secret)
  await evaluate(`document.querySelector('input[value="all"]').click()`)
  await evaluate(
    `(()=>{const root=[...document.querySelectorAll('.ui-dialog')].find(e=>e.getClientRects().length);const item=[...root.querySelectorAll('.ui-form-item')].find(e=>e.querySelector('label')?.textContent.trim()==='角色');item.querySelector('.n-base-selection').click()})()`
  )
  await delay(500)
  await shot('access-user-form')
  await until(() =>
    evaluate(
      `(()=>{const item=[...document.querySelectorAll('.n-base-select-option')].find(e=>e.textContent.trim()===${JSON.stringify('演示 · 设备查看角色 ' + suffix)}&&e.getClientRects().length);item?.click();return !!item})()`
    )
  )
  await click('创建用户')
  await until(() => evaluate(`![...document.querySelectorAll('.ui-dialog')].some(e=>e.getClientRects().length)`))
  await shot('access-users')
  const { accessToken: userToken, permissions } = await login(username, secret)
  if ((await request(userToken, 'POST', '/api/v1/device-registry', {})).status !== 403) throw Error('未授权新增设备未拒绝')
  if ((await request(userToken, 'GET', '/api/v1/access/users')).status !== 403) throw Error('用户管理越权未拒绝')
  await setSession(userToken, 'operator', username, permissions)
  await call('Page.reload')
  await until(() => evaluate(`Boolean(document.querySelector('.nav-item[aria-label="设备管理"]'))`))
  await evaluate(`document.querySelector('.nav-item[aria-label="设备管理"]').click()`)
  await until(() => evaluate(`Boolean(document.querySelector('.devices-search'))`))
  await delay(500)
  const menus = await evaluate(`[...document.querySelectorAll('.nav-item')].map(e=>e.getAttribute('aria-label'))`)
  if (JSON.stringify(menus) !== JSON.stringify(['设备管理'])) throw Error('用户可见菜单不符合角色配置')
  if (await evaluate(`[...document.querySelectorAll('button')].some(b=>b.textContent.trim()==='添加设备'&&b.getClientRects().length)`))
    throw Error('只读用户仍可见新增按钮')
  await shot('access-readonly')
  const updated = await request(auth.accessToken, 'PUT', '/api/v1/access/roles/' + roleId, {
    id: roleId,
    name: '演示 · 设备查看角色',
    permissions: ['menu:devices', 'POST /api/v1/device-registry']
  })
  if (updated.status !== 200) throw Error('角色授权更新失败')
  await call('Page.reload')
  await until(() =>
    evaluate(`[...document.querySelectorAll('button')].some(b=>b.textContent.trim()==='添加设备'&&b.getClientRects().length)`)
  )
  if ((await request(userToken, 'POST', '/api/v1/device-registry', {})).status !== 422) throw Error('新增权限未实时生效')
  const reset = await request(auth.accessToken, 'POST', '/api/v1/access/users/' + username + '/password', {
    password: crypto.randomUUID() + 'Bb2'
  })
  if (reset.status !== 200) throw Error('重置密码失败')
  if ((await request(userToken, 'GET', '/api/v1/auth/me')).status !== 401) throw Error('旧会话未失效')
  await request(auth.accessToken, 'DELETE', '/api/v1/access/users/' + username)
  await request(auth.accessToken, 'DELETE', '/api/v1/access/roles/' + roleId)
  console.log(
    '通过：登录页桌面与窄屏、侧栏折叠及持久化、无租户下拉、真实UI创建角色和用户、受限菜单和按钮、后端拒绝越权、授权变更生效、密码重置撤销旧会话。临时用户和角色已清理。'
  )
})
