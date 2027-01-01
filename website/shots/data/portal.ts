// @ts-nocheck 只给拍图用的假数据，形状照门户接口。
import { BASE_TIME } from "./base.ts";
const HOUR=3600e3, DAY=24*HOUR;
const iso=(ms)=>new Date(ms).toISOString();
const rnd=(seed)=>{let s=seed;return()=>{s=(s*1103515245+12345)%2147483648;return s/2147483648;}};
const dkey=(d)=>`${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,"0")}-${String(d.getDate()).padStart(2,"0")}`;
export function build(opts={}){
  const now=BASE_TIME; const r=rnd(7);
  const models=["gpt-6-astra","claude-opus-5-6","claude-sonnet-5-6","gemini-3.1-pro-preview","gpt-5.6-terra","grok-4.7"];
  const items=[];
  for(let i=0;i<50;i++){
    const m=models[Math.floor(r()*r()*models.length)];
    const input=Math.floor(4000+r()*180000), cached=Math.floor(input*(r()>0.25?0.6+r()*0.38:0)), out=Math.floor(120+r()*4200);
    const failed=i===3||i===17; const first=Math.floor(700+r()*2600); const lat=first+Math.floor(out/(55+r()*70)*1000); const cl=m.startsWith("claude")?["claude-code","2.1.332"]:m.startsWith("gpt")?(i%4===1?["codex-desktop","0.62.0"]:["codex-cli","0.62.0"]):["cherry-studio","1.9.2"];
    items.push({id:9100422-i*13,timestamp:iso(now-i*23*60e3-i*i*42e3),api_key_id:i%3===2?"k2":"k1",api_key_masked:"sk-…a81f",api_key_name:i%3!==2?"MacBook":"Server scripts",
      model:m,upstream_model:m,upstream_response_model:m,upstream_model_mismatch:false,failed,guard_kind:i===17?"repeat":"",streaming:i%5!==0,
      latency_ms:lat,first_token_ms:failed?0:first,input_tokens:input-cached,output_tokens:failed?0:out,cached_tokens:cached,cache_read_tokens:cached,cache_write_tokens:m.startsWith("claude")?Math.floor(input*0.04):0,
      prompt_tokens:input,total_tokens:input+out,cost:failed?0:(input-cached)*2.2e-6+cached*2.2e-7+out*1.1e-5,has_content:true,client_name:cl[0],client_version:cl[1],user_agent:cl.join("/")+" (Mac OS 15.6; arm64)"});
  }
  const heat=[];
  for(let i=364;i>=0;i--){const d=new Date(now-i*DAY);const wk=[0,6].includes(d.getDay());const on=r()>(wk?0.55:0.08)&&i<250;
    const req=on?Math.floor(20+r()*260*(i<60?1.3:0.8)):0;heat.push({date:dkey(d),requests:req,sessions:Math.ceil(req/30),tokens:req*Math.floor(38000+r()*30000),cost:req*(0.02+r()*0.045)});}
  heat[364]={date:dkey(new Date(now)),requests:143,sessions:9,tokens:9_420_000,cost:6.42};
  const chart=(days)=>{const part=heat.slice(-days);const sum=(k)=>part.reduce((a,b)=>a+b[k],0);const w=[0.52,0.24,0.12,0.06,0.04,0.02];
    return {daily_series:part.map(p=>({date:p.date,requests:p.requests,input_tokens:p.tokens*0.97,output_tokens:p.tokens*0.03})),heatmap_series:heat,
      model_distribution:models.map((m,i)=>({model:m,requests:Math.round(sum("requests")*w[i]),tokens:Math.round(sum("tokens")*w[(i+1)%6]),cost:sum("cost")*w[i]})),
      api_key_distribution:[["k1","MacBook",.7],["k2","Server scripts",.26],["k3","Teammate trial",.04]].map(([id,name,x])=>({api_key_id:id,name,requests:Math.round(sum("requests")*x),tokens:Math.round(sum("tokens")*x),cost:sum("cost")*x})),
      api_key_name:"MacBook",stats:{total:sum("requests"),success_rate:98.6,total_tokens:sum("tokens"),total_sessions:sum("sessions"),total_cost:sum("cost")}};};
  const q=opts.quota??"ok";
  const used={full:[0.6,5,20],mid:[4.6,20,60],third:[14.2,30,60],ok:[6.2,18.4,61],low:[18.6,31,142],out:[20,44,151]}[q]??[6.2,18.4,61];
  const period=[{period:"5h",limit:20,used:used[0],resets_at:iso(now+2.3*HOUR),window_start:iso(now-2.7*HOUR)},{period:"day",limit:50,used:used[1]},{period:"week",limit:200,used:used[2]}];
  const summary=q==="none"?{found:true,range:"30d",stats:{total_calls:900,quota_cost:61},limits:{},"quota-scopes":[]}:{found:true,features:{models:true,"setup-guide":true},range:"30d",stats:{total_calls:212,total_tokens:18.6e6,quota_cost:used[1]},display:{"today-usage":true,"requests-left":true,balance:true,"request-costs":true},"quota-left":[{metric:"cost",window:"5h",left:20-used[0],"resets-at":iso(now+2.3*HOUR)},{metric:"cost",window:"day",left:50-used[1]},{metric:"cost",window:"week",left:200-used[2]},{metric:"requests",window:"day",left:1788}],limits:{},"quota-scopes":[{scope:"account","period-spending":period,"daily-spending-used":used[1],"lifetime-spending-used":420}]};
  const hours=(bad)=>Array.from({length:24},(_,i)=>{const t=now-(23-i)*HOUR;const act=0.25+0.75*Math.max(0,Math.sin((i-2)/7));const st=bad&&i>21?"degraded":(i===9?"degraded":(i===4&&bad?"down":"operational"));return{start:iso(t),state:st,success_rate:st==="operational"?99.4:st==="down"?41:91.2,activity:Math.min(1,act)}});
  const s=opts.service??"ok";
  const pools=(a,b,ex)=>[{window_key:"code_5h",window_seconds:18000,remaining_percent:a,earliest_reset_at:iso(now+1.4*HOUR),...(ex?{projected_exhaustion_at:iso(now+3.2*HOUR)}:{}),observed_at:iso(now-4e4)},{window_key:"code_week",window_seconds:604800,remaining_percent:b,earliest_reset_at:iso(now+31*HOUR),observed_at:iso(now-4e4)}];
  const status=s==="off"?{enabled:false,pools:false}:{enabled:true,pools:true,...(s==="bad"?{notice:"",notice_at:iso(now-52*60e3)}:{}),generated_at:iso(now-12e3),state:s==="bad"?"degraded":"operational",load_percent:s==="bad"?86:42,
    vendors:[{id:"openai",state:s==="bad"?"degraded":"operational",window_minutes:15,success_rate:s==="bad"?91.3:99.2,first_token_ms:s==="bad"?14200:5900,...(s==="bad"?{since:iso(now-1.7*HOUR)}:{}),hours:hours(s==="bad"),available_percent:s==="bad"?64:92,pools:pools(s==="bad"?18.4:71.2,58,s==="bad")},
     {id:"claude",state:"operational",window_minutes:15,success_rate:99.7,first_token_ms:2100,hours:hours(false),available_percent:100,pools:pools(83,66)},
     {id:"gemini",state:"operational",window_minutes:60,success_rate:98.9,first_token_ms:3300,hours:hours(false),available_percent:88},
     {id:"grok",state:"idle",window_minutes:60,hours:hours(false).map((h,i)=>({...h,state:"idle",success_rate:undefined,activity:0})),available_percent:100}]};
  return {now,items,chart,summary,status,models,heat};
}
export async function install(page,opts={}){
  const d=build(opts);
  const local=opts.localize??((x)=>x);const json=(route,body,status=200)=>route.fulfill({status,contentType:"application/json",body:JSON.stringify(local(body))});
  await page.route((u)=>/^\/(v0|v1)\//.test(u.pathname),async(route)=>{
    const url=new URL(route.request().url());const p=url.pathname;const m=route.request().method();
    let body={};try{body=route.request().postDataJSON()??{}}catch{}
    if(opts.delay)await new Promise(r=>setTimeout(r,opts.delay));
    if(opts.trace)console.log(m,p);
    if(opts.extra){const x=opts.extra(p,m,body,d);if(x!==undefined)return json(route,x.body??x,x.status??200);}
    if(opts.badKey&&p.endsWith("/usage/logs"))return json(route,{error:"api key not found"},404);
    if(p.endsWith("/usage/logs")){const size=body.size??50;return json(route,{items:opts.empty?[]:d.items.slice(0,size),total:opts.empty?0:1284,page:body.page??1,size,api_key_name:"MacBook",stats:{...d.chart(body.days??7).stats,total:opts.empty?0:1284,...(opts.empty?{total_cost:0,total_tokens:0}:{})},filters:{api_key_ids:["k1","k2"],api_key_id_names:{k1:"MacBook",k2:"Server scripts"},models:d.models,channels:[],statuses:["success","failed"],client_names:["codex-cli","claude-code","cherry-studio","__unknown__"]}});}
    if(p.endsWith("/usage/chart-data"))return json(route,d.chart(body.days??7));
    if(p.endsWith("/usage/summary"))return json(route,opts.found===false?{found:false,range:"today",stats:{total_calls:0,quota_cost:0}}:d.summary);
    if(p.endsWith("/service-status"))return opts.service==="missing"?json(route,{error:"not found"},404):json(route,d.status);
    if(p.includes("part=route"))return json(route,{});
    return json(route,{error:"not found"},404);
  });
  return d;
}

const M=["cost","requests","tokens"],W=["5h","day","week","month","total"];
const matrix=(v={})=>Object.fromEntries(M.map(m=>[m,Object.fromEntries(W.map(w=>[w,v[m]?.[w]??0]))]));
export function portalExtra(o={}){
  const now=BASE_TIME;
  const quota={cost:{"5h":20,day:50,week:200}}, used={cost:{"5h":6.2,day:18.4,week:61}};
  const user={id:"u-alice",tenant_id:"t1",username:"alice",display_name:"Alice Chen",status:"active",must_change_password:false,created_at:iso(now-90*DAY),updated_at:iso(now),version:1,
    expires_at:o.expiry?iso(now+o.expiry*DAY):null,"quota-limits":matrix(quota),"quota-usage":{total:matrix(used),rules:[]},"model-rules":[],"model-routes":[]};
  const key=(id,name,mask,today,total,x={})=>({id,tenant_id:"t1",end_user_id:"u-alice",name,key_masked:mask,disabled:false,is_default:false,created_at:iso(now-40*DAY),"daily-spending-used":today,"lifetime-spending-used":total,"daily-spending-reset-count":0,"quota-limits":matrix(x.q),"quota-usage":{total:matrix(x.u),rules:[]},"model-rules":x.rules??[],...x.extra});
  let keys=[key("k1","MacBook","sk-9fK2••••••a81f",4.31,262.8,{q:{cost:{day:20,week:80}},u:{cost:{day:4.31,week:33.2}}}),
    key("k2","Server scripts","sk-Qe71••••••77c0",2.11,98.4,{extra:{expires_at:iso(now+2*DAY)},rules:[{id:"r1",models:["claude-opus-*"],limits:matrix({cost:{day:5}})}]}),
    key("k3","Teammate trial","sk-L0pd••••••e42b",0.38,12.05,{q:{cost:{day:5,week:20}},u:{cost:{day:0.38,week:2.2}},extra:{template_id:"kt1",template_name:"Interns",pricing:{rate:1},"account-spending":{day:0.23,lifetime:7.23}}})];
  if(o.keys!==undefined)keys=keys.slice(0,o.keys);
  const att=[["success","Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Safari/537.36","198.51.100.*",1],["failure","Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0 Safari/537.36 Edg/142.0","203.0.113.*",26],["success","Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1","198.51.100.*",50]].map(([outcome,user_agent,ip,h])=>({outcome,user_agent,ip,occurred_at:iso(now-h*HOUR)}));
  const rate=(id)=>id.startsWith("claude-opus")?0.8:id.startsWith("grok")?1.2:0.6; // 价格是乘过倍率的，和真后端一样
  const mk=(id,owned_by,a,b,c,description="",inp=["text","image"],out=["text"])=>({id,owned_by,description,pricing:a===undefined?undefined:{mode:"token",billing_rate:rate(id),...(id.startsWith("gpt")?{billing_rate_next:{rate:0.8,at:iso(now+5.6*HOUR)}}:{}),input_price_per_million:a*rate(id),output_price_per_million:b*rate(id),cached_price_per_million:c*rate(id),cache_read_price_per_million:c*rate(id)},input_modalities:inp,output_modalities:out});
  const models=[mk("gpt-6-astra","openai",5,25,0.5,"For writing and changing code. Long context, runs commands on its own."),mk("gpt-5.6-sol","openai",2.5,15,0.25,"General-purpose flagship."),mk("gpt-5.6-terra","openai",0.6,4.8,0.06,"Cheap and fast, good for batches."),{...mk("gpt-image-2","openai",0,0,0,"Image model, billed per picture.",["text"],["image"]),pricing:{mode:"call",billing_rate:0.6,price_per_call:0.024}},
    mk("claude-opus-5-6","anthropic",5,25,0.5,"Strongest reasoning and writing."),mk("claude-sonnet-5-6","anthropic",3,15,0.3,"The everyday choice: balanced speed and ability for documents and code."),mk("claude-haiku-5-5","anthropic",1,5,0.1,""),
    mk("gemini-3.1-pro-preview","google",2,12,0.2,"1M context, reads video and images.",["text","image","video","audio"]),mk("gemini-3-flash","google",0.5,3,0.05),mk("grok-4.7","xai",3,15,0.75),mk("deepseek-v4-pro","deepseek",0.55,1.68,0.07,"",["text"]),mk("kimi-k2.6","moonshotai",0.6,2.5,0.15,"",["text"])];
  return (p,m,body,d)=>{const T=Date.parse(d.items[1].timestamp),LT=d.items[1].latency_ms;
    if(p==="/v0/portal/auth/me")return{user,capabilities:{"access-policy":!o.legacy,"owned-key-rates":true,"rate-schedules":true,"rate-utc-offset-minutes":480,"service-status":true,"access-freezes":true,...(o.all?{"privacy-masking":true}:{})},portal_features:o.features??{"quota-resets":true,"reset-periods":true,"manage-keys":true,"key-limits":true,"key-templates":true,"privacy-masking":true,"billing":true,"service-status":true,"setup-guide":true},word_policy_allowed:!!o.all,billing_enabled:!!o.all,invites_enabled:!!o.invites,portal_appearance:o.look};
    if(p.endsWith("/quota-resets"))return{enabled:true,pool:{resets:[{started_at:iso(now-1.1*DAY),ended_at:iso(now-1.1*DAY+40*60e3),share:1},{started_at:iso(now-7.2*DAY),ended_at:iso(now-7.2*DAY+25*60e3),share:1}],next_due_at:iso(now+5.6*DAY)},news:{updated_at:iso(now-3*HOUR),checked_at:iso(now-HOUR/6),stale:false,source_url:"https://example.com/",events:[{id:"e0",kind:"direct",confirmed:"official",date:iso(now-1*DAY).slice(0,10),title:{en:"Weekly quota refilled early for everyone",zh:"Weekly quota refilled early for everyone"},detail:{en:"All plans got their weekly window back ahead of schedule.",zh:"All plans got their weekly window back ahead of schedule."},url:"https://example.com/"},{id:"e1",kind:"direct",confirmed:"official",date:iso(now-7*DAY).slice(0,10),title:{en:"Refill after a slow morning",zh:"Refill after a slow morning"},detail:{en:"Weekly windows were refilled once the service recovered.",zh:"Weekly windows were refilled once the service recovered."},url:"https://example.com/"},{id:"e2",kind:"direct",confirmed:"official",date:iso(now-16*DAY).slice(0,10),title:{en:"Extra refill for the new release",zh:"Extra refill for the new release"},detail:{en:"Paid plans were refilled on launch day.",zh:"Paid plans were refilled on launch day."},url:"https://example.com/"}]}};
    if(p==="/v0/portal/auth/login"&&o.loginFail)return{status:401,body:{error:"invalid credentials",remaining_attempts:3}};
    if(p==="/v0/portal/key-templates")return{limit:20,items:[["kt1","Interns",{cost:{day:5,week:20}},["k3"],{rate:1}],["kt2","Test environment",{cost:{day:2},requests:{day:200}},[]]].map(([id,name,q,key_ids,pricing])=>({id,name,...(pricing?{pricing}:{}),"quota-limits":matrix(q),"model-rules":[],key_ids,version:1}))};
    if(p.endsWith("/public/tutorials"))return{enabled:true,items:o.tutorials??[{id:"builtin:magpie"},{id:"builtin:codex"}]};
    if(p.endsWith("/public/announcements"))return{items:o.notice?[{id:"n1",title:"Maintenance tonight",body:"10 minutes from 23:00. Requests will fail meanwhile.",level:"important",published_at:iso(now-2*HOUR),ends_at:iso(now+12.7*HOUR),revision:"1"}]:[]};
    if(p==="/v0/portal/api-keys")return{items:keys,capabilities:{"access-policy":!o.legacy,"owned-key-rates":true,"rate-schedules":true,"rate-utc-offset-minutes":480}};
    if(/^\/v0\/portal\/api-keys\/[^/]+\/secret$/.test(p)||/keys\/[^/]+\/(secret|reveal)$/.test(p))return{key:p.includes("k2")?`sk-Qe71${"X".repeat(16)}77c0`:`sk-9fK2${"X".repeat(16)}a81f`};
    if(p.endsWith("/attempts"))return{items:att};
    if(p==="/v1/models")return{data:models};
    if(p.includes("/logs/")&&p.endsWith("/content"))return{attempts:[{n:1,provider:"codex",account:1,change:"first",at:iso(T),duration_ms:3100,outcome:"failed",status:429,reason:"rate_limited"},{n:2,provider:"codex",account:2,change:"switched_account",at:iso(T+3100),duration_ms:LT-3100,outcome:"success",status:200,reason:""}],stopped:"succeeded"};
    if(p==="/v0/portal/word-policy")return{exists:true,scope_type:"end_user",scope_id:"u-alice",enabled:true,action:"",replacement:"",scan_scope:"",reply_filter:null,fold_traditional_chinese:null,inherit_tenant:true,block_message:"",version:1,rules:[{id:"a1",kind:"keyword",pattern:"Project Falcon",enabled:true},{id:"a2",kind:"keyword",pattern:"unreleased product",enabled:true}],effective:{action:"block",replacement:"***",scan_scope:"all_user",block_message:"Blocked",reply_filter:false,fold_traditional_chinese:false},limits:{max_rules:1000,max_regex:10,max_keyword_chars:128,max_regex_bytes:512,max_regex_program:500,max_regex_program_total:2000,max_note_chars:200,max_replacement_chars:64,max_block_message_chars:500},defaults:{action:"block",replacement:"***",scan_scope:"all_user",block_message:"Blocked",reply_filter:false,fold_traditional_chinese:false},guard_enabled:true};
    if(p.startsWith("/v0/portal/privacy-masking")){const s=p.slice(26);
      if(s==="/summary")return{days:[6,5,4,3,2,1,0].map((a,i)=>({day:iso(now-a*DAY).slice(0,10),places:[0,84,0,212,306,118,564][i],requests:[0,9,0,22,31,12,58][i]})),places:1284,distinct:6,requests:132,blocked:1,warned:2,kinds:[{kind:"API_KEY",places:902,distinct:2},{kind:"PASSWORD",places:288,distinct:2}],clients:[{name:"codex",places:1102,requests:108}],channels:[],values:[]};
      if(s==="/records")return{items:[1,2,3].map(i=>({key:"a"+i,at:iso(now-i*HOUR),client:"codex",provider:"codex",model:"gpt-6-astra",api_key_name:"MacBook",places:24,distinct:2,values:[{kind:"API_KEY",by:"rule",head:"sk-",len:52,n:16}]}))};
      if(s==="/settings")return{policy:{secrets:true,personal:true,kinds:{},words:[],words_any_case:false,words_whole:false,rules:[],allow:[],actions:{}},updated_at:iso(now-DAY)};}
    if(p==="/v0/portal/billing/overview"){const pl=(id,name,c,d,q,badge)=>({id,name,description:"",kind:"subscription",price_cents:c,duration_days:d,quota_amount_usd:q,quota_requests:0,quota_tokens:0,rate_usd_per_cny:0,min_amount_cents:0,max_amount_cents:0,badge});return{enabled:true,currency:"CNY",channels:["wechat","alipay"],targets:[{binding_id:"b1",target_kind:"end_user",target_id:"u-alice",label:"Alice Chen",expires_at:user.expires_at,lifetime_limit_usd:500,lifetime_used_usd:373,plans:[pl("p1","Monthly",9900,30,100),pl("p2","Quarterly",26900,90,330,"Save 10%")]}]};}
    if(p==="/v0/portal/billing/orders")return{items:[],total:0};
    if(p.endsWith("/access-freezes"))return{items:o.freeze?[{provider:"openai",frozen_at:iso(now-2*HOUR),model:"gpt-5.6-sol",notice:""}]:[]};
    return undefined;
  };
}
