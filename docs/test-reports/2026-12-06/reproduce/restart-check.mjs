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

token=(await req('/api/v1/auth/login',{username:env.IOT_ADMIN_USER||'admin',password:env.IOT_ADMIN_PASSWORD,tenantId:tenant})).accessToken;
const data=JSON.parse(await readFile('/opt/torchlink-audit/results/http-load-data.json','utf8'));
let verified=0;
for(const row of data.rawIds){const raw=await req('/api/v1/raw-messages/'+row.id);assert.equal(raw.parseStatus,'PARSED');assert.equal(raw.standardMessage.properties.auditSequence,row.n);verified++;}
console.log(JSON.stringify({restartVerified:true,rawRecordsVerified:verified,wrongValues:0}));
