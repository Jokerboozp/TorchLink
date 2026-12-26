import test from 'node:test'
import assert from 'node:assert/strict'
import { channelForm, channelPayload, policyForm, policyPayload, stageSummary } from '../src/notifications.js'

test('editing a channel never echoes credentials and keeps them unless re-entered', () => {
  const stored = {
    id: 'ding',
    name: '值班群',
    type: 'dingtalk',
    enabled: true,
    version: 3,
    secretSet: true,
    config: { urlHint: 'https://oapi.dingtalk.com' }
  }
  const form = channelForm(stored)
  assert.deepEqual(form.secret, { url: '', signSecret: '', password: '', authToken: '' })
  const payload = channelPayload(form)
  assert.equal(payload.secret, undefined)
  assert.deepEqual(payload.config, {})
  form.secret.signSecret = ' NEW '
  assert.deepEqual(channelPayload(form).secret, { signSecret: 'NEW' })
})

test('new channels always send credentials and SMTP settings are normalized', () => {
  const form = channelForm()
  form.type = 'smtp'
  form.name = ' 邮件 '
  Object.assign(form.config, { host: ' smtp.example.com ', port: '587', security: 'starttls', from: 'alarm@example.com' })
  const payload = channelPayload(form)
  assert.equal(payload.name, '邮件')
  assert.deepEqual(payload.config, { host: 'smtp.example.com', port: 587, security: 'starttls', username: '', from: 'alarm@example.com' })
  assert.deepEqual(payload.secret, {})
})

test('policy payload forces an immediate first stage, preserves quiet hours and splits recipient lists', () => {
  const form = policyForm()
  form.name = '火警'
  form.quietStart = '23:00'
  form.quietEnd = '07:00'
  form.stages[0].delaySeconds = 30
  form.stages[0].channelIds = ['ding']
  form.stages[1].emails = 'a@x.cn， b@x.cn'
  const payload = policyPayload(form)
  assert.equal(payload.stages[0].delaySeconds, 0)
  assert.deepEqual(payload.stages[1].emails, ['a@x.cn', 'b@x.cn'])
  assert.equal(payload.quietStart, '23:00')
  assert.equal(payload.quietEnd, '07:00')
  assert.equal(payload.stages[0].onDuty, undefined)
  assert.equal(payload.stages[0].stationIds, undefined)
  const restored = policyForm(payload)
  assert.equal(restored.quietStart, '23:00')
  assert.equal(restored.quietEnd, '07:00')
  assert.equal(
    stageSummary({ delaySeconds: 180, channelIds: ['ding'], roles: ['r1'] }, 1, id => (id === 'ding' ? '值班群' : id)),
    '3 分钟未确认 → 值班群（1 个角色）'
  )
})
