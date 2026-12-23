// Run from the repository root. Creates demo and built-in test resources; services may inspect or back up the tenant.
import {readFile,writeFile,mkdir} from 'node:fs/promises'
import {demoConfig,redactDemo} from '../lib/demo-config.mjs'
import {randomUUID} from 'node:crypto'
import assert from 'node:assert/strict'
import {createRequire} from 'node:module'
const {env,origin,prefix,dir,tenant,tcpPort,udpPort}=await demoConfig()
await mkdir(dir,{recursive:true})
let token, credential
let state={prefix,origin,tenant,results:[],ids:{}}
try{const previous=JSON.parse(await readFile(`${dir}/results.json`,'utf8'));if(previous.origin!==origin || previous.tenant!==tenant || previous.prefix!==prefix)throw Error('结果目录属于其他地址、租户或旧格式，请换一个输出目录');state=previous}catch(e){if(e.code!=='ENOENT')throw e}
async function req(path,{method='GET',body,device=false,raw=false,binary=false,authToken=token}={}){
 const headers={};if(authToken)headers.Authorization=`Bearer ${authToken}`
 if(device){delete headers.Authorization;headers['X-Device-Key']=credential.accessKey;headers['X-Device-Secret']=credential.secret}
 if(body!==undefined && !(body instanceof FormData))headers['Content-Type']='application/json'
 const response=await fetch(origin+path,{method,headers,redirect:'error',body:body instanceof FormData?body:body===undefined?undefined:JSON.stringify(body),signal:AbortSignal.timeout(240000)})
 if(!response.ok){const text=await response.text().catch(()=>'');let reason='';try{const v=JSON.parse(text);reason=v.detail||v.error||v.title||''}catch{reason=text.slice(0,160)}const failure=new Error(`${method} ${path}: HTTP ${response.status}${reason?' · '+reason:''}`);failure.status=response.status;throw failure}
 return binary?Buffer.from(await response.arrayBuffer()):raw?response.text():response.json()
}
async function check(name,action){
 const skip=env.IOT_DEMO_SKIP_AI==='1' && /真实模型|智能巡检|巡检成功|模型管理/.test(name) || env.IOT_DEMO_SKIP_BACKUP==='1' && name.startsWith('备份') || env.IOT_DEMO_SKIP_SOCKETS==='1' && (stage==='children'||/TCP\/UDP 实际/.test(name))
 if(skip){state.results.push({stage,name,status:'跳过',detail:'按运行参数跳过',at:new Date().toISOString()});console.log(`跳过：${name}`)}
 else try{const detail=await action();state.results.push({stage,name,status:'通过',detail:detail || '',at:new Date().toISOString()});console.log(`通过：${name}${detail?' · '+detail:''}`)}
 catch(e){const detail=redactDemo(e.message,env);state.results.push({stage,name,status:'未通过',detail,at:new Date().toISOString()});console.log(`未通过：${name} · ${detail}`)}
 await writeFile(`${dir}/results.json`,JSON.stringify(state,null,2))
}
function verifyChatStream(text){
 let completed=false,answered=false
 for(const block of text.split(/\r?\n\r?\n/)){
  const name=block.match(/^event:\s*([^\r\n]+)/m)?.[1].trim()
  const data=block.split(/\r?\n/).filter(line=>line.startsWith('data:')).map(line=>line.slice(5)).join('\n').trim()
  if(name==='error'||name==='run.failed')throw Error('模型流返回错误事件，详见本地记录')
  if(!data||data==='[DONE]')continue
  let event
  try{event=JSON.parse(data)}catch{throw Error('模型流事件格式错误')}
  const type=event?.type || name
  if(type==='run.failed'||type==='error')throw Error('模型流返回错误事件，详见本地记录')
  if(type==='text.delta'&&event.delta?.trim())answered=true
  if(type==='run.completed'){
   completed=true
   if(event.answer?.trim())answered=true
  }
 }
 if(!completed||!answered)throw Error('模型流未返回完整回答，详见本地记录')
}
async function list(path){const items=[];for(let page=1;page<=10000;page++){const value=await req(`${path}${path.includes('?')?'&':'?'}page=${page}&pageSize=100`);items.push(...(value.items||[]));if(!(value.items?.length) || items.length>=Number(value.total??value.count??items.length))return {...value,items}}throw Error('分页超过限制')}
async function until(path,condition){for(let n=0;n<40;n++){try{const value=await req(path);if(condition(value))return value}catch(e){if(e.status!==404)throw e}await new Promise(r=>setTimeout(r,500))}throw new Error(`等待状态超时 ${path}`)}
async function verifyTemplate(productId,deviceId){
 await until(`/api/v1/device-registry/${deviceId}/verification`,v=>v.status==='VERIFIED')
 const verification=await req(`/api/v1/products/${productId}/verification`,{method:'POST',body:{deviceId}})
 assert.equal(verification.status,'VERIFIED')
}
async function bindDemoProduct(products,product,protocol){
 const path=`/api/v2/products/${product.id}/protocol-binding`
 const existing=products.find(p=>p.id===product.id)
 if(existing){
  const active=await req(path)
  if(existing.name!==product.name||active.protocolId!==protocol.id||existing.protocolPackageId!==`${active.protocolId}@${active.version}`)throw Error('模板与演示协议不符，请换用新前缀')
  // 发布了新版本也不直接切换已有模板，监听和模拟器必须使用同一生效版本。
  return {id:active.protocolId,version:active.version}
 }
 await req('/api/v1/products',{method:'POST',body:{...product,protocolPackageId:`${protocol.id}@${protocol.version}`,status:'ENABLED'}})
 await req(path,{method:'POST',body:{protocolId:protocol.id,version:protocol.version}})
 return protocol
}
const login=await req('/api/v1/auth/login',{method:'POST',body:{username:env.IOT_ADMIN_USER || 'admin',password:env.IOT_ADMIN_PASSWORD,tenantId:tenant}})
token=login.accessToken;assert.ok(token)
const stage=process.argv[2] || 'inspect'
const resultStart=state.results.length
if(stage==='inspect'){
 for(const [name,path] of Object.entries({产品:'/api/v1/products',设备:'/api/v1/device-registry',协议:'/api/v2/protocols',网关:'/api/v2/device-access-profiles',告警:'/api/v1/alarms',规则:'/api/v1/rules',原文:'/api/v1/raw-messages',知识:'/api/v1/knowledge/documents',模型:'/api/v1/ai/providers',智能体:'/api/v1/ai/workflows',巡检:'/api/v1/ai/health-inspection/progress'})){
  await check(`读取${name}`,async()=>{let v;try{v=await req(path)}catch(e){if(name==='巡检'&&e.status===404)return '当前无巡检任务；业务空状态';throw e}return JSON.stringify({count:v.total??v.items?.length,status:v.status,healthy:v.healthy,indexMode:v.indexMode})})
 }
}
if(stage==='business'){
 const productId=`${prefix}-http`,deviceId=`${prefix}-sensor`, stamp=Date.now()
 state.ids.productId=productId;state.ids.deviceId=deviceId
 await check('演示产品与设备登记',async()=>{
  try{await req(`/api/v1/device-registry/${deviceId}/connection`);const v=await req(`/api/v1/device-registry/${deviceId}/credentials`,{method:'POST'});credential=v.credential}
  catch(e){if(e.status!==404)throw e;const v=await req('/api/v1/onboarding',{method:'POST',body:{requestId:randomUUID(),newProduct:{id:productId,name:'演示 · 消防环境监测',category:'other',protocolPackageId:'iot-standard@1.0.0',transport:'HTTP'},device:{id:deviceId,name:'演示 · 一层温湿度传感器',deviceRole:'DIRECT'},connection:{mode:'standard',transport:'HTTP'}}});credential=v.credential} /* 统一添加设备接口同时创建模板与设备。 */
  assert.ok(credential?.secret);return deviceId
 })
 const base=`/api/v1/device-ingest/standard/${tenant}/${productId}/${deviceId}/`
 const ingest=async(kind,data,id)=>{const v=await req(base+kind,{method:'POST',body:{id:id || `demo-${kind}-${Date.now()}`,timestamp:Date.now(),data},device:true});await until(`/api/v1/raw-messages/${v.messageId}`,x=>x.parseStatus==='PARSED');return v}
 await check('属性上报、历史曲线与在线状态',async()=>{for(let n=0;n<8;n++)await ingest('property',{temperature:24+n*0.5,humidity:45+n,demoGroup:prefix});await ingest('state',{connectionStatus:'CONNECTED'});const v=await req(`/api/v1/device-registry/${deviceId}/connection`);assert.ok(v.device);return '温度 24–27.5℃、湿度 45–52%，8 条属性记录'})
 await check('HTTP 模板首台设备验收',()=>verifyTemplate(productId,deviceId))
 await check('演示规则、告警触发、确认与关闭',async()=>{
  const rule={id:`${prefix}-high-temp`,name:'演示 · 高温告警（仅演示设备）',alarmType:'DEVICE_FAULT',level:'LOW',match:'all',enabled:true,conditions:[{field:'demoGroup',operator:'eq',value:prefix},{field:'temperature',operator:'gt',value:40}]}
  const all=await list('/api/v1/rules');await req(all.items?.some(x=>x.id===rule.id)?`/api/v1/rules/${rule.id}`:'/api/v1/rules',{method:all.items?.some(x=>x.id===rule.id)?'PUT':'POST',body:rule})
  await ingest('property',{demoGroup:prefix,temperature:58,humidity:38})
  const alarms=await until(`/api/v1/alarms?deviceId=${deviceId}&pageSize=100`,x=>x.items?.some(a=>a.status==='ACTIVE'))
  const alarm=alarms.items.find(a=>a.status==='ACTIVE');state.ids.closedAlarm=alarm.alarmId
  assert.equal((await req(`/api/v1/alarms/${alarm.alarmId}/actions`,{method:'POST',body:{action:'ACKED'}})).status,'ACKED')
  assert.equal((await req(`/api/v1/alarms/${alarm.alarmId}/actions`,{method:'POST',body:{action:'CLOSED'}})).status,'CLOSED')
  await ingest('property',{demoGroup:prefix,temperature:62,humidity:35});return '保留已关闭告警与新触发告警，规则限定演示标记'
 })
 await check('原始报文详情、下载与试运行回放',async()=>{
  const raw=(await req(`/api/v1/raw-messages?deviceId=${deviceId}&pageSize=10`)).items[0];const id=raw.messageId;state.ids.raw=id
  assert.equal((await req(`/api/v1/raw-messages/${id}/download`)).messageId,id)
  const replay=await req('/api/v1/raw-messages/replay',{method:'POST',body:{deviceId,productId,start:stamp-1000,end:Date.now()+1000,mode:'DRY_RUN',ratePerSecond:20}})
  const done=await until(`/api/v1/replays/${replay.id}`,v=>['COMPLETED','FAILED'].includes(v.status));assert.equal(done.status,'COMPLETED');assert.equal(done.failed,0);state.ids.replay=replay.id;return `${done.processed} 条回放成功`
 })
}

if(stage==='protocols'){
 await check('受管协议列表与标准协议包绑定',async()=>{
  const {items}=await list('/api/v2/protocols')
  const std=items.find(p=>p.id==='iot-standard')
  assert.ok(std,'缺少内置标准协议包 iot-standard')
  const products=(await list('/api/v1/products')).items
  const gatewayProductId=`${prefix}-gateway-product`,childProductId=`${prefix}-child-product`
  await bindDemoProduct(products,{id:gatewayProductId,name:'演示 · 消防接入网关',category:'gateway',transport:'HTTP',payloadFormat:'json'},{id:'iot-standard',version:'1.0.0'})
  await bindDemoProduct(products,{id:childProductId,name:'演示 · 网关下温湿度传感器',category:'other',transport:'HTTP',payloadFormat:'json'},{id:'iot-standard',version:'1.0.0'})
  state.ids.tcpProduct=gatewayProductId;state.ids.childProduct=childProductId
  return `已校验 ${items.length} 个受管协议，完成主子产品标准协议绑定`
 })
}
if(stage==='services'){
 await check('知识库上传与文档详情读取',async()=>{
  const text=`演示园区消防处置手册。演示一层温湿度传感器正常温度为20至30摄氏度。温度超过40摄氏度触发演示高温告警，应先核对设备位置和现场情况，再确认告警。本资料仅用于功能演示。`
  await writeFile(`${dir}/演示消防处置手册.txt`,text)
  const form=new FormData();form.append('file',new Blob([text]),'演示消防处置手册.txt');form.append('workflowId','ops-assistant')
  const value=await req('/api/v1/knowledge/documents',{method:'POST',body:form});state.ids.document=value.id
  const detail=await req(`/api/v1/knowledge/documents/${value.id}`);return `文档 ${value.id}，状态 ${value.status || detail.status || '已返回详情'}`
 })
 await check('智能助手真实模型回答',async()=>{
  const text=await req('/api/v1/ai/chat/stream',{method:'POST',body:{question:'请查询名称含“演示”的设备及告警，并结合演示消防处置手册给出简短说明。',workflowId:'ops-assistant',conversationId:`${prefix}-chat`,maxTokens:600},raw:true})
  await writeFile(`${dir}/ai-chat.sse`,text);verifyChatStream(text);return '已保存真实流式回答'
 })
 await check('智能巡检任务与结果',async()=>{
  const job=await req('/api/v1/ai/health-inspection/run',{method:'POST',body:{}});state.ids.inspection=job.jobId || job.id
  for(let i=0;i<150;i++){const v=await req('/api/v1/ai/health-inspection/progress');if(v.status!=='running'){await writeFile(`${dir}/inspection.json`,JSON.stringify(v,null,2));assert.equal(v.status,'succeeded');return `巡检任务 ${job.id}`}await new Promise(r=>setTimeout(r,1000))}throw new Error('巡检等待超时')
 })
}

if(stage==='refine'){
 await check('巡检成功状态与报告读取',async()=>{const report=JSON.parse(await readFile(`${dir}/inspection.json`,'utf8'));assert.equal(report.status,'succeeded');return `真实巡检报告已保存，任务 ${report.jobId || state.ids.inspection || "已完成"}`})
 await check('模型管理连接测试',async()=>{const active=await req('/api/v1/ai/providers');const {provider,baseUrl,model}=active.config;const result=await req('/api/v1/ai/providers/test',{method:'POST',body:{provider,baseUrl,model}});assert.equal(result.success,true);return '沿用当前模型，未修改全局配置'})
 await check('接入测试：正常、告警、恢复与事件模板',async()=>{
  const v=await req('/api/v1/test-devices/provision',{method:'POST',body:{reset:false}})
  for(const kind of ['data','alarm','recovery','event']){const body={...v.templates[kind],messageId:`demo-template-${kind}-${Date.now()}`};const sent=await req(`/api/v1/device-registry/${v.device.id}/debug`,{method:'POST',body});const id=sent.archive?.messageId || sent.messageId || body.messageId;await until(`/api/v1/raw-messages/${id}`,x=>x.parseStatus==='PARSED')}
  state.ids.testDevice=v.device.id;return '四种内置模板均完成真实解析'
 })
}
if(stage==='children'){
 await check('演示主子设备登记与归属',async()=>{
  const productId=state.ids.tcpProduct,childProductId=state.ids.childProduct || `${prefix}-child-product`,id=`${prefix}-gateway-1`
  assert.ok(productId,'先运行 protocols 阶段准备主子设备模板')
  const parent=await req(`/api/v1/device-registry/${id}/connection`).catch(e=>{if(e.status!==404)throw e})
  if(!parent){
   await req('/api/v1/onboarding',{method:'POST',body:{requestId:randomUUID(),productId,trial:true,device:{id,name:'演示 · 消防接入网关 A',deviceRole:'GATEWAY'},connection:{mode:'standard',transport:'HTTP'}}})
  }
  const path=`/api/v1/device-registry/${id}/children`
  const {device}=await req(path,{method:'POST',body:{productId:childProductId,address:'1-7',name:'演示 · 网关下温湿度传感器'}})
  assert.equal(device.gatewayId,id)
  assert.equal(device.productId,childProductId)
  assert.ok((await list(path)).items.some(x=>x.device.id===device.id&&x.device.childAddress==='1-7'))
  state.ids.childId=device.id
  return '实体网关与子设备归属可查看'
 })
}
if(stage==='mqtt')await check('MQTT 上报、设备控制及命令回执',async()=>{
 const deviceId=`${prefix}-mqtt-sensor`,productId=`${prefix}-mqtt-product`,stamp=Date.now()
 const productName='演示 · MQTT 可控设备',deviceName='演示 · MQTT 温控器'
 const product=(await list('/api/v1/products')).items.find(x=>x.id===productId)
 if(!product){
  // 物模型属于模板配置，在首台试用设备登记前设置，重复执行不改写运行中的模板。
  const thingModel={properties:[{identifier:'temperature',name:'温度',dataType:'number',unit:'℃'}],events:[],commands:[{identifier:'set-temperature',name:'设置目标温度',fields:[{identifier:'value',name:'目标温度',dataType:'integer',required:true,unit:'℃'}]}]}
  await req('/api/v1/products',{method:'POST',body:{id:productId,name:productName,category:'other',protocolPackageId:'iot-standard@1.0.0',transport:'MQTT',status:'ENABLED',thingModel}})
 }else if(product.name!==productName||product.transport!=='MQTT'||product.protocolPackageId!=='iot-standard@1.0.0')throw Error('同名模板与演示配置不符，拒绝复用')
 const existing=await req(`/api/v1/device-registry/${deviceId}/connection`).catch(e=>{if(e.status!==404)throw e})
 if(existing){
  if(existing.device.productId!==productId||existing.device.name!==deviceName)throw Error('同名设备与演示配置不符，拒绝修改')
  credential=(await req(`/api/v1/device-registry/${deviceId}/credentials`,{method:'POST'})).credential
 }else{
  credential=(await req('/api/v1/onboarding',{method:'POST',body:{requestId:randomUUID(),productId,trial:true,device:{id:deviceId,name:deviceName,deviceRole:'DIRECT'},connection:{mode:'standard',transport:'MQTT'}}})).credential
 }
 const auth=await req('/api/v1/device-mqtt/token',{method:'POST',device:true})
 const mqtt=createRequire(new URL('../../iot_front/package.json',import.meta.url))('mqtt')
 const broker=(env.IOT_DEMO_MQTT_URL || `mqtt://${new URL(origin).hostname}:1883`).replace(/^tcp:/,'mqtt:')
 const client=mqtt.connect(broker,{clientId:`${prefix}-client`,username:auth.username,password:auth.token,reconnectPeriod:0,connectTimeout:12000})
 try{
  await new Promise((resolve,reject)=>{client.once('connect',resolve);client.once('error',()=>reject(new Error('MQTT连接失败')))})
  const topic=`/iot/up/${tenant}/${productId}/${deviceId}`
  await client.subscribeAsync(`/iot/down/${tenant}/${productId}/${deviceId}/command`,{qos:1})
  client.on('message',async(_,bytes)=>{const cmd=JSON.parse(bytes);await client.publishAsync(topic+'/command-reply',JSON.stringify({id:`demo-reply-${cmd.id}`,timestamp:Date.now(),data:{commandId:cmd.id,success:true,result:'演示设备已设置目标温度'}}),{qos:1})})
  await client.publishAsync(topic+'/property',JSON.stringify({id:`demo-mqtt-${stamp}`,timestamp:stamp,data:{temperature:26,humidity:51}}),{qos:1})
  await client.publishAsync(topic+'/state',JSON.stringify({id:`demo-mqtt-state-${stamp}`,timestamp:Date.now(),data:{connectionStatus:'CONNECTED'}}),{qos:1})
  await verifyTemplate(productId,deviceId)
  const command=await req(`/api/v1/device-registry/${deviceId}/commands`,{method:'POST',body:{id:`demo-command-${stamp}`,type:'set-temperature',data:{value:27},confirmed:true}})
  const history=await until(`/api/v1/device-registry/${deviceId}/commands`,v=>v.items.some(x=>x.id===command.id&&x.status==='SUCCEEDED'))
  state.ids.mqttDevice=deviceId;state.ids.mqttCommand=command.id;return '真实 Broker 上报与回执，命令状态 SUCCEEDED'
 }finally{await client.endAsync()}
})
if(stage==='access')await check('用户、角色、租户和设备告警范围验证',async()=>{
 assert.ok(state.ids.deviceId,'先运行 business 阶段')
 const other=(await list('/api/v1/device-registry')).items.find(x=>x.device.id!==state.ids.deviceId&&x.device.id.startsWith(prefix+'-'))
 const role={id:`${prefix}-reader`,name:'演示 · 设备与告警只读',permissions:['menu:devices','menu:alarms','menu:dashboard']}
 const roles=await req('/api/v1/access/roles')
 await req('/api/v1/access/roles'+(roles.items?.some(x=>x.id===role.id)?'/'+role.id:''),{method:roles.items?.some(x=>x.id===role.id)?'PUT':'POST',body:role})
 const users=await req('/api/v1/access/users')
 state.ids.users=[]
 for(const [suffix,scope] of [['reader','selected'],['empty','none']]){
  const password=env.IOT_DEMO_USER_PASSWORD || randomUUID()+'Aa9!'
  const user={username:`${prefix}-${suffix}`,displayName:`演示 · ${scope==='none'?'无设备用户':'指定设备只读用户'}`,password,enabled:true,roleIds:[role.id],permissions:[],deviceScope:scope,deviceIds:scope==='selected'?[state.ids.deviceId]:[]}
  const existing=users.items?.find(x=>x.username===user.username)
  if(existing && !existing.displayName?.startsWith('演示'))throw Error('同名账户不带演示标记，拒绝修改')
  await req('/api/v1/access/users'+(existing?'/'+user.username:''),{method:existing?'PUT':'POST',body:user})
  if(existing)await req(`/api/v1/access/users/${user.username}/password`,{method:'POST',body:{password}})
  const login=await req('/api/v1/auth/login',{method:'POST',body:{username:user.username,password,tenantId:tenant},authToken:null})
  assert.equal(login.tenantId,tenant)
  const options={authToken:login.accessToken}
  const devices=await req('/api/v1/device-registry',options),events=await req('/api/v1/events',options)
  assert.equal(devices.total,scope==='selected'?1:0)
  assert.ok(events.alarms.every(x=>scope==='selected' && x.deviceId===state.ids.deviceId))
  if(scope==='none'){assert.ok(!events.permissions.includes('menu:alarms'));assert.equal(events.devices.length,0);assert.equal(events.alarms.length,0)}
  else { const visible=await req('/api/v1/alarms',options);assert.ok(visible.items.length>0);assert.ok(events.alarms.length>0);assert.ok(visible.items.every(x=>x.deviceId===state.ids.deviceId)) }
  const forbidden=scope==='none'?state.ids.deviceId:other?.device.id
  if(forbidden)await assert.rejects(req(`/api/v1/device-registry/${forbidden}/connection`,options),e=>e.status===404)
  await assert.rejects(req('/api/v1/mqtt/token',{...options,method:'POST'}),e=>e.status===403)
  state.ids.users.push(user.username)
 }
 return `租户 ${tenant}；两个演示用户已创建。密码来自 IOT_DEMO_USER_PASSWORD 或随机生成，不写入报告；管理员可重置。`
})
console.log(`记录：${dir}/results.json`)
if(state.results.slice(resultStart).some(item=>item.status==='未通过'))process.exitCode=1
