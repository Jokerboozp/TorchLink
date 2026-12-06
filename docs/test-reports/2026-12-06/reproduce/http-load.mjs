import {readFile,writeFile} from "node:fs/promises";
import {parseEnv} from "node:util";
import assert from "node:assert/strict";
const env=parseEnv(await readFile("/opt/torchlink-audit/runtime.env","utf8"));
const origin="http://127.0.0.1:8081", tenant=env.IOT_ADMIN_TENANTS.split(",")[0];
let token,cred,device; const devices=[];
async function req(path,body,deviceAuth=false,credential=cred){
 const headers={"Content-Type":"application/json"};
 if(deviceAuth){headers["X-Device-Key"]=credential.accessKey;headers["X-Device-Secret"]=credential.secret;}
 else if(token)headers.Authorization=`Bearer ${token}`;
 const r=await fetch(origin+path,{method:body===undefined?"GET":"POST",headers,body:body===undefined?undefined:JSON.stringify(body),signal:AbortSignal.timeout(30000)});
 assert.ok(r.ok,`HTTP ${r.status} ${path}`);return r.json();
}
const stamp=Date.now();token=(await req("/api/v1/auth/login",{username:env.IOT_ADMIN_USER||"admin",password:env.IOT_ADMIN_PASSWORD,tenantId:tenant})).accessToken;
const made=await req("/api/v1/onboarding",{requestId:`audit-load-${stamp}`,newProduct:{id:`audit-product-${stamp}`,name:"审计负载验证",protocolPackageId:"iot-standard@1.0.0",transport:"HTTP"},device:{id:`audit-load-${stamp}`,name:"审计虚拟传感器"},connection:{mode:"standard",transport:"HTTP"}});
cred=made.credential;device=made.device;devices.push(made);
const out={startedAt:new Date().toISOString(),deviceId:device.id,origin:"VM loopback API",storage:"PostgreSQL durable queue and raw archive",scenarios:[]};
const all=[];let serial=0;
try{
 for(const concurrency of [1,10,25]){
  const group=[];for(let j=0;j<10;j++){const d=await req("/api/v1/onboarding",{requestId:`audit-${stamp}-${concurrency}-${j}`,newProduct:{id:`audit-p-${stamp}-${concurrency}-${j}`,name:"审计负载模板",protocolPackageId:"iot-standard@1.0.0",transport:"HTTP"},device:{id:`audit-${stamp}-${concurrency}-${j}`,name:"审计传感器"},connection:{mode:"standard",transport:"HTTP"}});group.push(d);devices.push(d);}
  const count=100,latencies=[],ids=[];let next=0,accepted=0,failures=0;const errors={};
  const started=performance.now();
  await Promise.all(Array.from({length:concurrency},async()=>{while(next++<count){const n=serial++,t=performance.now(),d=group[n%10];try{const r=await req(`/api/v1/device-ingest/standard/${tenant}/${d.device.productId}/${d.device.id}/property`,{id:`audit-${stamp}-${n}`,timestamp:Date.now(),data:{auditSequence:n,temperature:20+n/1000}},true,d.credential);latencies.push(performance.now()-t);ids.push({id:r.messageId,n});accepted++;}catch(e){failures++;errors[e.message]=(errors[e.message]||0)+1;}}}));
  const acceptedMs=performance.now()-started;let parsed=0,invalid=0;
  await Promise.all(Array.from({length:5},async(_,worker)=>{for(let i=worker;i<ids.length;i+=5){let done=false;for(let attempt=0;attempt<100;attempt++){const raw=await req(`/api/v1/raw-messages/${ids[i].id}`);if(raw.parseStatus==="PARSED"){parsed++;if(raw.standardMessage.properties.auditSequence!==ids[i].n)invalid++;done=true;break;}await new Promise(r=>setTimeout(r,100));}if(!done)invalid++;}}));
  latencies.sort((a,b)=>a-b);const pct=p=>Number((latencies[Math.ceil(p*latencies.length)-1]||0).toFixed(3));
  const result={concurrency,devices:10,sent:count,accepted,failures,errors,parsed,invalid,acceptSeconds:Number((acceptedMs/1000).toFixed(3)),acceptedPerSecond:Number((accepted/(acceptedMs/1000)).toFixed(2)),httpLatencyMs:{p50:pct(.5),p95:pct(.95),p99:pct(.99)},verifiedSeconds:Number(((performance.now()-started)/1000).toFixed(3))};
  out.scenarios.push(result);all.push(...ids);console.log(JSON.stringify(result));assert.equal(failures+invalid,0);assert.equal(parsed,count);
 }
 out.rawIds=all;await writeFile("/opt/torchlink-audit/results/http-load-data.json",JSON.stringify(out,null,2));
}finally{
 for(const d of devices) await fetch(origin+`/api/v1/device-registry/${d.device.id}/credentials`,{method:"DELETE",headers:{Authorization:`Bearer ${token}`}});
}
