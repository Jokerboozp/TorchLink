import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { parseEnv } from 'node:util'
import { startBrowser } from './browser.mjs'

const origin = `http://127.0.0.1:${Number(process.env.IOT_ACCESS_TEST_PORT || 5173)}`
const screenshotDir = '.e2e/demo-20260914/screenshots'

async function request(token, method, path, body) {
  const headers = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = 'Bearer ' + token
  const response = await fetch(origin + path, { method, headers, body: JSON.stringify(body) })
  return { status: response.status, value: await response.json() }
}

export async function withAccessBrowser(run) {
  const env = { ...parseEnv(await readFile('.env.local', 'utf8')), ...process.env }
  const tenant = (env.IOT_ADMIN_TENANTS || 'tenant_001').split(',')[0].trim()
  const user = env.IOT_ADMIN_USER || 'admin'
  async function login(username, password) {
    let result = await request(null, 'POST', '/api/v1/auth/login', { username, password, tenantId: tenant })
    if (result.value.passwordChangeRequired) {
      result = await request(result.value.changeToken, 'POST', '/api/v1/auth/password', {
        currentPassword: password,
        newPassword: crypto.randomUUID()
      })
    }
    if (result.status !== 200 || !result.value.accessToken) throw Error('测试账户未取得会话')
    return result.value
  }
  const auth = await login(user, env.IOT_ADMIN_PASSWORD)
  await mkdir(screenshotDir, { recursive: true })
  const browser = await startBrowser({ timeout: 30000, interval: 200 })
  try {
    const { call, evaluate, until } = browser
    await call('Page.enable')
    await call('Runtime.enable')
    await call('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1050, deviceScaleFactor: 1, mobile: false })
    const click = async text =>
      until(() =>
        evaluate(
          `(()=>{const b=[...document.querySelectorAll('button, [role=tab], .n-tabs-tab')].find(b=>b.textContent.trim()===${JSON.stringify(text)}&&b.getClientRects().length&&!b.disabled);b?.click();return !!b})()`
        )
      )
    const fill = async (label, value) =>
      evaluate(
        `(()=>{const root=[...document.querySelectorAll('.ui-dialog')].find(e=>e.getClientRects().length);const item=[...root.querySelectorAll('.ui-form-item')].find(e=>e.querySelector('label')?.textContent.trim().startsWith(${JSON.stringify(label)}));const e=item?.querySelector('input');if(!e)throw Error('缺少表单输入框');e.value=${JSON.stringify(value)};e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}))})()`
      )
    const grantView = name =>
      until(
        () =>
          evaluate(
            `(() => {const group = document.querySelector('[aria-label="'+${JSON.stringify(name)}+'权限级别"]'); const radio = group?.querySelector('input[value="view"]'); if (!radio) return false; group.closest('details').open = true; radio.click(); return true})()`
          ),
        name
      )
    const shot = async name => {
      const { data } = await call('Page.captureScreenshot', { format: 'png' })
      await writeFile(`${screenshotDir}/${name}.png`, Buffer.from(data, 'base64'))
    }
    await run({ ...browser, auth, tenant, user, origin, click, fill, request, login, shot, grantView })
  } finally {
    await browser.close()
  }
}
