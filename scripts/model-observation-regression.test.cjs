const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),{test}=require('node:test'),{stripTypeScriptTypes}=require('node:module'),{createHash}=require('node:crypto');
const read=file=>fs.readFileSync(path.join(__dirname,'..',file),'utf8');
const local=read('resources/extensions/control.ts');
const extract=source=>source.match(/^function attachModelObservation\([^]*?^\}/m)?.[0];
const observer=extract(local);
const hash=value=>createHash('sha256').update(JSON.stringify(value)).digest('hex');
const plain=value=>JSON.parse(JSON.stringify(value));
const ctx=api=>({model:{api,provider:'fixture',id:'model'}});
function fixture(send, clock=performance) {
  const hooks=new Map(),posts=[];
  const attach=new Function('performance',stripTypeScriptTypes(observer)+'; return attachModelObservation;')(clock);
  attach({on:(name,fn)=>hooks.set(name,fn)},async(body,signal)=>{posts.push(plain(body));return send?.(body,signal);});
  return {posts,emit:async(name,event={},context=ctx('anthropic-messages'))=>hooks.get(name)?.(event,context)};
}
const message=(usage={input:7,output:3,cacheRead:20,cacheWrite:4},stopReason='stop')=>({message:{role:'assistant',usage,stopReason}});
const freeze=value=>{if(value&&typeof value==='object'){Object.freeze(value);Object.values(value).forEach(freeze);}return value;};

test('the observer runs after cache and fast-mode hooks',()=>{
  assert.ok(observer);
  const cacheHook=local.indexOf('return { ...payload, prompt_cache_key: cacheKey }');
  assert.ok(cacheHook>0&&local.indexOf('  attachModelObservation(pi,')>cacheHook);
  const fastCall=local.indexOf('  attachFastMode(pi);'),obsCall=local.indexOf('  attachModelObservation(pi,');
  assert.ok(fastCall>0&&obsCall>fastCall);
  assert.match(local,/if \(tier !== "priority"\) throw new Error/);
  assert.match(local,/ctx\?\.model\?\.api !== "openai-responses" && ctx\?\.model\?\.api !== "openai-codex-responses"/);
  assert.match(local,/attachModelObservation\(pi,[^\n]*Authorization: `Bearer \$\{token\}`/);
  assert.doesNotMatch(observer,/cacheTTL|cacheWarming|service_tier:|prompt_cache_key:|\.payload\s*=|\.tools\s*=|console\./);
});

test('Anthropic native policy/hash/usage are metadata only and a frozen request is unchanged',async()=>{
  const f=fixture(),payload=freeze({system:[{type:'text',text:'SYSTEM SECRET',cache_control:{type:'ephemeral',ttl:'1h'}}],tools:[{name:'TOOL SECRET',input_schema:{type:'object'}}],messages:[{role:'user',content:[{type:'text',text:'MESSAGE SECRET',cache_control:{type:'ephemeral'}}]}],headers:{Authorization:'Bearer KEY SECRET'},url:'https://SECRET.invalid'}),before=JSON.stringify(payload);
  assert.equal(await f.emit('before_provider_request',{payload}),undefined);
  await f.emit('provider_stream_event',{provider:'other',model:'model',data:{secret:'NO'}});
  for(let i=0;i<100;i++)await f.emit('provider_stream_event',{provider:'fixture',model:'model',data:{delta:'STREAM SECRET'}});
  assert.equal(f.posts.length,0,'not one POST per stream delta');
  await f.emit('message_end',{message:{role:'user',content:'do not finish'}});assert.equal(f.posts.length,0);
  await f.emit('message_end',message());await f.emit('agent_end');
  assert.equal(f.posts.length,1);const o=f.posts[0];
  assert.equal(o.call,1);assert.equal(o.gap_ms,null);assert.equal(o.system_sha256,hash(payload.system));assert.equal(o.tools_sha256,hash(payload.tools));assert.equal(o.system_bytes,Buffer.byteLength(JSON.stringify(payload.system)));assert.equal(o.requested_cache_policy,'mixed');assert.equal(o.breakpoint_count,2);assert.equal(o.settled,true);assert.deepEqual(o.tokens,{input:7,output:3,cacheRead:20,cacheWrite:4});assert.ok(o.first_stream_event_ms>=0);
  assert.equal(JSON.stringify(payload),before);assert.doesNotMatch(JSON.stringify(o),/SECRET|Authorization|https:|"messages":|"headers":|"text":/);assert.ok(Buffer.byteLength(JSON.stringify(o))<8192);
});

test('Responses and Chat hash only stable system/tools, expose cache-key presence not its value',async()=>{
  for(const api of ['openai-responses','openai-completions']){
    const f=fixture(),payload={instructions:'INSTRUCTIONS SECRET',tools:[],prompt_cache_key:'CACHE SECRET',messages:[{role:'system',content:'SYSTEM SECRET'},{role:'developer',content:'DEVELOPER SECRET'},{role:'user',content:'USER SECRET'}]};
    await f.emit('before_provider_request',{payload},ctx(api));await f.emit('message_end',message({input:0,cacheRead:0}));
    const o=f.posts[0];assert.equal(o.system_sha256,hash(api==='openai-responses'?payload.instructions:payload.messages.slice(0,2)));assert.equal(o.cache_key_present,true);assert.equal(o.requested_cache_policy,'provider_default');assert.equal(o.breakpoint_count,0);assert.deepEqual(o.tokens,{input:0,cacheRead:0});assert.doesNotMatch(JSON.stringify(o),/SECRET|output|cacheWrite/);
  }
});

test('Responses fingerprints system and developer input items without hashing user or tool results',async()=>{
  const f=fixture(), prompts=[{role:'developer',content:'SYSTEM SECRET'},{role:'system',content:'DELTA SECRET'}];
  for (const [i, instructions] of [undefined,undefined,'BASE SECRET'].entries()) {
    const payload=freeze({instructions,input:[prompts[0],{role:'user',content:`USER SECRET ${i}`},prompts[1],{type:'function_call_output',output:`TOOL SECRET ${i}`}],tools:[]});
    await f.emit('before_provider_request',{payload},ctx('openai-responses'));
    await f.emit('message_end',message());
    assert.equal(f.posts[i].system_sha256,hash(instructions?[instructions,...prompts]:prompts));
    assert.doesNotMatch(JSON.stringify(f.posts[i]),/SECRET/);
  }
});

test('native cache TTLs and top-level/system/tool/message breakpoints are inspected without overrides',async()=>{
  for(const [ttl,expected] of [[undefined,'ephemeral_5m'],['5m','ephemeral_5m'],['1h','ephemeral_1h'],['SECRET','unknown']]){
    const cc={type:'ephemeral',...(ttl===undefined?{}:{ttl})},payload=freeze({cache_control:cc,system:[{text:'SECRET',cache_control:cc}],tools:[{name:'tool',cache_control:cc}],messages:[{role:'user',content:[{text:'SECRET',cache_control:cc}]}]}),f=fixture();
    await f.emit('before_provider_request',{payload});await f.emit('message_end',message());assert.equal(f.posts[0].requested_cache_policy,expected);assert.equal(f.posts[0].breakpoint_count,4);
  }
});

test('unknown protocol, partial replacement and native error zeros stay unknown',async()=>{
  const f=fixture();await f.emit('before_provider_request',{payload:{system:'SECRET',tools:['SECRET']}},ctx('future-api'));
  await f.emit('before_provider_request',{payload:{system:[],tools:[]}});
  assert.equal(f.posts[0].protocol,'unknown');assert.equal(f.posts[0].system_sha256,'');assert.equal(f.posts[0].tools_bytes,null);assert.equal(f.posts[0].breakpoint_count,null);assert.equal(f.posts[0].settled,false);assert.deepEqual(f.posts[0].tokens,{});
  await f.emit('message_end',message({input:0,output:0,cacheRead:0,cacheWrite:0},'error'));assert.equal(f.posts[1].stop_reason,'error');assert.equal(f.posts[1].settled,false);assert.deepEqual(f.posts[1].tokens,{});assert.ok(f.posts[1].gap_ms>=0);
});

test('observer is capped at 128 requests and rejected telemetry never fails model execution',async()=>{
  const f=fixture(async()=>{throw new Error('SECRET')});
  for(let i=0;i<140;i++){await f.emit('before_provider_request',{payload:{system:[],tools:[]}});await f.emit('message_end',message());}
  assert.equal(f.posts.length,128);assert.equal(f.posts.at(-1).call,128);
});

test('best effort POST is abortable and bounded even if the bridge ignores its signal',async()=>{
  let signal;const f=fixture((_body,s)=>{signal=s;return new Promise(()=>{});});
  await f.emit('before_provider_request',{payload:{system:[]}});const start=Date.now();await f.emit('message_end',message());
  assert.ok(Date.now()-start<2000);assert.ok(Date.now()-start>=1400);assert.equal(signal.aborted,true);assert.equal(f.posts.length,1);await f.emit('agent_end');assert.equal(f.posts.length,1);
});

test('speed pairs exact output with Pi duration or the matching request stopwatch; gaps, first event, aborts and other models are not samples',async()=>{
  let now=0;const f=fixture(null,{now:()=>now}),request=()=>f.emit('before_provider_request',{payload:{}});
  const end=(extra={},usage={output:100},reason='stop')=>f.emit('message_end',{message:{...message(usage,reason).message,provider:'fixture',model:'model',...extra}});
  await request();now=3000;await end({durationMs:2500});
  now=60000;await request();now=61000;await f.emit('provider_stream_event',{provider:'fixture',model:'model'});now=64000;await end();
  await request();now+=1000;await end({model:'other'});
  await request();now+=1000;await end({}, {output:0},'aborted');
  await request();now+=1000;await end({}, {input:2000});
  assert.deepEqual(f.posts.map(o=>o.response_duration_ms),[2500,4000,undefined,undefined,undefined]);
});

test('speed includes first-output latency even for summarized reasoning and buffered tool calls',async()=>{
  let now=0;const f=fixture(null,{now:()=>now});
  for(const [type,usage,durationMs,firstDelta] of [
    ['thinking_delta',{output:400,reasoning:300},4000,3000],
    ['text_delta',{output:400,reasoning:300},4000,3000],
    ['text_delta',{output:400},undefined,3000], // no reasoning breakdown or Pi timer
    ['toolcall_delta',{output:400},4000,3980], // only the last 20 ms are visible
  ]){
    await f.emit('before_provider_request',{payload:{}});
    now+=firstDelta;await f.emit('message_update',{assistantMessageEvent:{type,delta:'fixture'}});
    now+=4000-firstDelta;
    await f.emit('message_end',{message:{...message(usage).message,provider:'fixture',model:'model',durationMs}});
    const o=f.posts.at(-1);
    assert.equal(o.tokens.output,400);
    assert.equal(o.response_duration_ms,4000,'400 tokens / 4 s = 100 tok/s, not 400 tok/s');
    now+=60000; // tool time between requests
  }
  await f.emit('before_provider_request',{payload:{}});now+=20;
  await f.emit('message_end',{message:{...message().message,provider:'fixture',model:'model'}});
  assert.equal(f.posts.at(-1).response_duration_ms,undefined,'a whole request under 50 ms stays unmeasured');
});
