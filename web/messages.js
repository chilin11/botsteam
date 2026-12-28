// Read-only projections of durable tasks/events; never a second chat history.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const parse = value => {try{return JSON.parse(value)||{};}catch{return {};}};
  // Phases before a Run actually starts; the pipeline clock begins after them.
  const QUEUE_PHASES = new Set(["waiting_dependency","conversation_queue","workspace_queue","run_slot_queue","dispatch_paused"]);
  function observedWait(run, kind) {
    if (!run || run.terminal || run.retry || run.approvals?.size || run.questions?.size) return null;
    if (kind === "tool") {
      if (!run.tools?.size) return null;
      let since = Infinity, command = false, count = 0, identified = true;
      for (const [id, name] of run.tools) {
        if (typeof id === "string" && id.includes("/")) continue;
        if (typeof id !== "string" || !id) identified = false;
        const start = run.toolStarts?.get(id);
        if (!Number.isFinite(start)) return null;
        count++;
        if (start < since) {
          since = start; command = name === "bash" || name === "powershell";
        }
      }
      if (!Number.isFinite(since)) return null;
      const wait = {since, command, count};
      if (run.batchReturned && identified) wait.returned=run.batchReturned;
      return wait;
    }
    if (!["responding","thinking","typing","starting"].includes(kind)) return null;
    const since = Date.parse(run.lastAt);
    return Number.isFinite(since) ? {since, count:0} : null;
  }
  function waitText(wait, english, now, compact = false) {
    if (!wait || !window.BotsTeamPipeline) return "";
    const age = now - wait.since;
    if (!Number.isFinite(age) || age < (wait.count ? 10000 : 60000)) return "";
    const clock = window.BotsTeamPipeline.clock(age);
    if (!wait.count) return english ? `No new activity for ${clock}` : `${clock} 无新活动`;
    if (wait.returned) {
      const progress = `${wait.returned}/${wait.returned + wait.count}`;
      if (compact) return english ? `${progress} back · ${clock}` : `${progress} 返回 · ${clock}`;
      const timing = wait.count > 1 ? (english ? "oldest" : "最长等待") : (english ? "waiting" : "等待");
      return english ? `${progress} returned · ${timing} ${clock}` : `已返回 ${progress} · ${timing} ${clock}`;
    }
    if (wait.count > 1) {
      if (compact) return english ? `${wait.count} tools · ${clock}` : `${wait.count} 项 · ${clock}`;
      return english ? `${wait.count} open · oldest ${clock}` : `${wait.count} 项未返回 · 最长 ${clock}`;
    }
    if (compact) return (wait.command ? (english ? "Command" : "命令") : (english ? "Tool" : "工具")) + ` · ${clock}`;
    return english ? `Awaiting result · ${clock}` : `等待结果 · ${clock}`;
  }
  const completionUnconfirmed = (event, data) => event.type === "task_interrupted" && !!event.run_id &&
    data.outcome === "completion_unconfirmed" && data.pi_failure?.source === "transport" &&
    data.pi_failure.code === "stdout_record_too_large" && !Object.hasOwn(data,"reply") &&
    (!Object.hasOwn(data,"status") || data.status === "interrupted");
  const completionUnconfirmedLabel = en => en ? "Result unconfirmed" : "结果待确认";
  const completionUnconfirmedNote = en => en ? "Pi’s closing record was too large. Check the workspace before retrying." : "Pi 的收尾记录超过限制，未能确认本轮完成。重试前请先检查工作区。";
  // Accept only the runtime's fixed vocabulary; never render upstream error text.
  const failureCodes=["unknown","authentication","permission","quota","rate_limit","network","unavailable","invalid_request","not_found","image_parameter","image_invalid","process_exit","process_start","model_unavailable"];
  const failureKinds=["api_error","authentication_error","permission_error","rate_limit_error","overloaded_error","invalid_request_error","not_found_error"];
  const failureDetails=["connection_reset","connection_refused","connection_closed","timeout"];
  const httpStatus = value => [400,401,403,404,408,429,500,502,503,504].includes(value) ? value : 0;
  const poolDetail = (value,status) => value === "upstream_auth_unavailable" && status === 503;
  const poolCooldown = (value,status) => value === "upstream_pool_cooldown" && status === 429;
  const safeFailure = value => {
    if(value?.source==="agent" && value.code==="acp_no_progress")return {source:"agent",code:"acp_no_progress",kind:"",detail:"",status:0,reset_seconds:0};
    if(!value || !["model","agent","process"].includes(value.source) || !failureCodes.includes(value.code))return null;
    const processCodes=["process_exit","process_start","model_unavailable"];if(value.source==="process" ? !processCodes.includes(value.code) : processCodes.includes(value.code))return null;
    const kind=failureKinds.includes(value.kind)?value.kind:"";
    const status=value.source==="process" ? (Number.isInteger(value.status)&&value.status>=1&&value.status<=255?value.status:0) : httpStatus(value.status);
    const detail=(value.code==="network" && failureDetails.includes(value.detail)) || (value.code==="unavailable" && poolDetail(value.detail,status)) || (value.code==="rate_limit" && poolCooldown(value.detail,status)) ? value.detail : "";
    const reset=["quota","rate_limit"].includes(value.code)&&Number.isInteger(value.reset_seconds)&&value.reset_seconds>=1&&value.reset_seconds<=604800?value.reset_seconds:0;
    return {source:value.source,code:value.code,kind,detail,status,reset_seconds:reset};
  };
  const failureLabels={
    acp_no_progress:["Antigravity 长时间没有响应","Antigravity stopped responding","本轮已停止，未自动重发。重试前请先检查已完成的操作。","This turn stopped without resending. Check completed actions before retrying."],
    unknown:["Pi 执行失败，原因未知","Pi execution failed; cause unknown","检查模型和服务商配置，或查看本地诊断。","Check the model and provider configuration, or inspect local diagnostics."],
    authentication:["服务商认证失败","Provider authentication failed","检查服务商密钥和认证方式。","Check the provider credentials and authentication method."],
    permission:["服务商拒绝访问","Provider access denied","检查账号权限和模型访问资格。","Check account permissions and model access."],
    quota:["服务商额度不足","Provider quota exhausted","检查额度或账单，再重试。","Check quota or billing before retrying."],
    rate_limit:["服务商限流","Provider rate limit","稍后再试，或检查服务商限流策略。","Retry later or check the provider rate limits."],
    network:["模型请求网络中断","Model request network error","检查网络、代理或服务商连接后再试。","Check the network, proxy, or provider connection before retrying."],
    unavailable:["服务商暂时不可用","Provider temporarily unavailable","稍后再试，并检查服务商状态。","Retry later and check the provider status."],
    invalid_request:["服务商拒绝了请求参数","Provider rejected the request","检查模型、协议和相关参数是否受支持。","Check that the model, protocol and parameters are supported."],
    not_found:["服务商未找到请求的资源","Provider resource not found","检查模型 ID、服务地址和账号权限。","Check the model ID, endpoint and account access."],
    image_parameter:["图像模型参数不受支持","Unsupported image model parameter","检查上游图像工具及其参数；不要直接修改聊天推理等级。","Check upstream image tools and parameters; do not assume the chat reasoning level is at fault."],
    image_invalid:["服务商无法处理对话中的图片","Provider could not process an image","请求里有损坏、截断、过大或格式不支持的图片；BotsTeam 会在后续请求中略去这类图片，可直接继续。查看图片请用 read 读取图片文件。","An image in the request was corrupt, truncated, oversized or unsupported; BotsTeam omits such images from later requests, so you can continue. To view an image, read the image file."],
    process_exit:["Pi 进程意外退出","Pi process exited unexpectedly","检查本地运行环境后再试；任务可能已修改文件。","Check the local runtime before retrying; the task may have modified files."],
    process_start:["Pi 进程启动失败","Pi process could not start","检查 Pi 可执行文件和工作目录是否可用。","Check that the Pi executable and workspace are available."],
    model_unavailable:["所选模型已不可用","Selected model is unavailable","这个 Bot 使用的服务商或模型已不在配置中（可能已被删除）。请在 设置 → 模型与角色 重新选择模型，或重新添加服务商。","The provider or model this Bot uses is no longer configured (it may have been deleted). Choose another model in Settings → Models & roles, or add the provider again."]
  };
  const failureDetailLabels={connection_reset:["连接被重置","Connection reset"],connection_refused:["连接被拒绝","Connection refused"],connection_closed:["连接意外关闭","Connection closed unexpectedly"],timeout:["连接超时","Connection timed out"],upstream_auth_unavailable:["网关暂无可用的上游账号","No upstream account available at the gateway"]};
  failureDetailLabels.upstream_pool_cooldown=["模型的上游账号均在冷却","All upstream accounts for this model are cooling down"];
  const retryReasons={rate_limit:["服务商限流","Provider rate limit"],network:["网络中断","Network error"],overloaded:["服务商暂时不可用","Provider unavailable"],quota:["服务商额度限制","Provider quota limit"],unknown:["模型请求暂时失败","Temporary model request failure"]};
  const retryProgress=(r,en,last=false)=>`${last?(en?"Last automatic retry":"最后一次自动重试"):(en?"Retry":"重试")} ${r.attempt}/${r.max}` + (Number.isInteger(r.delay)?(en?` · Backoff ${Math.ceil(r.delay/1000)}s`:` · 本次间隔 ${Math.ceil(r.delay/1000)} 秒`):"");
  function retryText(r,en) {
    const specific = (r.category==="overloaded" && poolDetail(r.detail,r.status)) || (r.category==="network" && failureDetails.includes(r.detail));
    const reason = specific ? failureDetailLabels[r.detail] : retryReasons[r.category] || retryReasons.unknown;
    return [httpStatus(r.status)?`HTTP ${r.status}`:"",reason[en?1:0],retryProgress(r,en)].filter(Boolean).join(" · ");
  }
  // Provider-stated reset delay (quota/rate limit); BotsTeam does not estimate it.
  function resetText(seconds,en) {
    const h=Math.floor(seconds/3600), m=Math.floor(seconds%3600/60), sec=seconds%60;
    const span=en?[h?`${h} h`:"",m?`${m} min`:"",!h&&sec?`${sec} s`:""].filter(Boolean).join(" "):[h?`${h} 小时`:"",m?`${m} 分钟`:"",!h&&sec?`${sec} 秒`:""].filter(Boolean).join("");
    return en?`Provider says it resets in about ${span}.`:`服务商提示约 ${span}后重置。`;
  }
  function failureParts(f,en,retry) {
    const label=failureLabels[f.code], detail=failureDetailLabels[f.detail];
    const head=[f.source!=="process"&&f.status?`HTTP ${f.status}`:"",detail?detail[en?1:0]:label[en?1:0]].filter(Boolean).join(" · ");
    const advice=f.detail==="upstream_pool_cooldown"?(en?"The gateway's reset is beyond the retry window; this attempt stopped without waiting.":"网关恢复时间超出重试窗口，本次未等待。")
      : f.detail==="upstream_auth_unavailable"?(en?"Wait for the gateway’s upstream accounts to recover, then continue the task.":"等网关恢复可用账号后，再继续任务。"):label[en?3:2];
    return [head,retry?retryProgress(retry,en,true):"",f.reset_seconds?resetText(f.reset_seconds,en):"",advice].filter(Boolean);
  }
  const failureText=(value,en=false,retry=null)=>{const f=safeFailure(value);return f?failureParts(f,en,retry).join("\n\n"):"";};
  // Same-Bot model fallback notices: fixed vocabulary plus bounded model IDs only.
  const fallbackReasons={bot_unavailable:["此 Bot 当前不可用","this Bot is unavailable"],antigravity_not_allowed:["Antigravity 不能用于此任务","Antigravity is not allowed for this task"],model_not_configured:["备用模型已不在配置中","the fallback model is no longer configured"],antigravity_ssh_attachments_unsupported:["SSH Antigravity 不支持本任务的附件","SSH Antigravity does not support this task’s attachments"],loop_round_limit:["Loop 轮数已用完","the Loop round limit was reached"]};
  const modelRef=(provider,model)=>typeof provider==="string"&&typeof model==="string"&&provider&&model&&provider.length<=256&&model.length<=256?`${provider}/${model}`:"";
  const safeFallback=(data,skipped)=>{
    const from=modelRef(data.from_provider,data.from_model),to=modelRef(data.to_provider,data.to_model);
    if(!from||!to||!failureCodes.includes(data.code)||skipped&&!Object.hasOwn(fallbackReasons,data.reason))return null;
    return {from,to,code:data.code,reason:skipped?data.reason:""};
  };
  function fallbackText(f,en=false) {
    if(f.reason)return en?`Fallback model ${f.to} not used: ${fallbackReasons[f.reason][1]}.`:`未切换到备用模型 ${f.to}：${fallbackReasons[f.reason][0]}。`;
    const cause=(failureLabels[f.code]||failureLabels.unknown)[en?1:0];
    return en?`${f.from} failed (${cause}). This Bot continues the task on its fallback model ${f.to}; the failed attempt may have left partial changes.`:`${f.from} 失败（${cause}），此 Bot 已改用备用模型 ${f.to} 继续本任务；失败那次可能留下部分改动。`;
  }
  const startupLabels={
    "project:read_failed":["无法读取项目配置。","Could not load the project settings."],
    "project:not_found":["找不到此项目。","Project not found."],
    "member:read_failed":["无法读取所选成员的配置。","Could not load the assigned member’s settings."],
    "member:not_found":["找不到所选成员。","Assigned member not found."],
    "member:disabled":["所选成员已停用。","The assigned member is disabled."],
    "model:resolve_failed":["无法读取此任务的模型配置。","Could not load this task’s model settings."],
    "model:not_configured":["成员尚未配置模型，请在设置中选择模型。","No model is configured for this member. Select one in Settings."],
    "workspace:target_check_failed":["未能确认任务的工作区，请检查所选工作区。","Could not verify the task’s workspace. Check the selected workspace."],
    "workspace:prepare_failed":["无法准备任务的工作目录。","Could not prepare the task’s working directory."],
    "workspace:ssh_offline":["远端工作区未连接，请重新连接 SSH。","Remote workspace is offline. Reconnect SSH."],
    "session:handover_failed":["无法核验此前的对话历史，请新建对话，以免丢失上下文。","Could not verify the previous conversation history. Start a new conversation to avoid losing context."],
    "session:busy":["对话正忙，请等待清理完成后重试。","The conversation is busy. Wait for cleanup to finish, then retry."],
    "runtime:check_failed":["运行环境检查未通过，请检查所选 Bot 和工作区。","Runtime checks failed. Check the selected Bot and workspace."],
    "prompt:prepare_failed":["无法准备任务提示词，请检查对话输入后重试。","Could not prepare the task prompt. Check the conversation inputs and retry."],
    "unknown:unknown":["原因未知。","Cause unknown."]
  };
  const startupKey=f=>{
    if(!f||typeof f!=="object")return "";
    const key=typeof f.stage==="string"&&typeof f.reason==="string"?`${f.stage}:${f.reason}`:"";
    return Object.hasOwn(startupLabels,key)?key:"unknown:unknown";
  };
  const startupText=(key,en)=>Object.hasOwn(startupLabels,key)?(en?"Task did not start: ":"任务未启动：")+startupLabels[key][en?1:0]:"";
  // Exact Go engine status summaries (internal/engine/finish_execution.go); never rewrites model replies.
  const engineSummaries={"Execution failed before a final result":"执行未产生最终结果，已失败","No model configured: add a model service in Settings → Providers, then send again":"未配置模型：请在 设置 → 服务商 添加模型服务后重新发送","Not executed: upstream was interrupted by the user":"未执行：上游被用户打断"};
  // internal/store/tasks.go swaps the prefix when the task already had a Run.
  for(const [message,key] of [
    ["cannot verify the previous conversation history; start a new conversation to avoid losing context","session:handover_failed"],
    ["conversation is busy; wait for cleanup and retry","session:busy"],
    ["runtime checks failed; check the selected Bot and workspace","runtime:check_failed"],
    ["could not prepare the task prompt; check conversation inputs and retry","prompt:prepare_failed"]
  ]){
    engineSummaries[`Task did not start: ${message}`]=startupText(key,false);
    engineSummaries[`Could not continue the task: ${message}`]=`无法继续任务：${startupLabels[key][0]}`;
  }
  const engineSummary=(text,english)=>!english&&Object.hasOwn(engineSummaries,String(text??"").trim())?engineSummaries[String(text).trim()]:text;
  // Only durable same-origin image resources, never provider URLs or tool-result base64.
  const generatedImage = (data, event) => {
    if (!data || typeof data.id !== "string" || data.id.length !== 38 || !/^image_[a-f0-9]{32}$/.test(data.id) || typeof data.task_id !== "string" ||
        !data.task_id || /[^A-Za-z0-9_-]/.test(data.task_id) || data.task_id !== event.task_id ||
        typeof data.run_id !== "string" || !data.run_id || (event.run_id && data.run_id !== event.run_id) ||
        data.url !== `/api/tasks/${data.task_id}/images/${data.id}` ||
        !["image/png", "image/jpeg", "image/webp"].includes(data.mime_type) ||
        typeof data.model_id !== "string" || !data.model_id || typeof data.provider_id !== "string" || !data.provider_id ||
        typeof data.file_name !== "string" || !["png", "jpg", "jpeg", "webp"].some(ext => data.file_name === `${data.id}.${ext}`)) return null;
    return {id:data.id, task_id:data.task_id, run_id:data.run_id, url:data.url, file_name:data.file_name,
      mime_type:data.mime_type, provider_id:data.provider_id, model_id:data.model_id,
      width:Number.isSafeInteger(data.width) && data.width > 0 ? data.width : 0,
      height:Number.isSafeInteger(data.height) && data.height > 0 ? data.height : 0};
  };
  // Offsets refer to the untouched delta stream, not formatted Markdown. Only
  // actual Pi boundaries (or durable interruptions in older event logs) split it.
  const messageBoundary = (run,event,data) => {
    if (!["assistant_message_start","assistant_message_end"].includes(event.type) || !Number.isSafeInteger(data.index) || data.index < 1) return false;
    if (event.type === "assistant_message_start") {
      if (run.messageIndex !== data.index) run.speechBreak = true;
      run.messageOpen = true;
    } else { run.messageOpen = false; run.speechBreak = true; }
    run.messageIndex = data.index;run.messageTime = event.created_at;return true;
  };
  const interrupted = type => ["tool_execution_start","tool_execution_end","question_pending","question_answered","question_cancelled","permission_requested","permission_pending","permission_granted","permission_denied","team_plan"].includes(type);
  function streamedSpeech(run) {
    if (!run?.text) return [];
    if (!run.segments?.length) return [{id:`${run.id}:stream`, start:0, time:run.time, text:run.text}];
    return run.segments.map(segment => ({...segment, text:run.text.slice(segment.start, segment.end)}));
  }
  // A captured stop message can complete a partial stream, but is not a
  // settled final reply. Preserve earlier milestones and don't append it twice.
  function capturedSpeech(run) {
    const blocks=streamedSpeech(run), last=blocks.at(-1), text=run.capturedReply;
    if (!text || run.text.endsWith(text)) return blocks;
    if (last && last.messageIndex===run.messageIndex && text.startsWith(last.text)) last.text=text;
    else blocks.push({id:`${run.id}:captured`,start:run.text.length,time:run.messageTime||run.endedAt,text});
    return blocks;
  }
  // Member delivery and stream are independent records. Remove only an observed
  // overlap; a terminal reply that did not stream must not erase the last milestone.
  function memberSpeech(run, final) {
    if (run?.outcome==="completion_unconfirmed") return capturedSpeech(run);
    const blocks = streamedSpeech(run), last = blocks.at(-1);
    if (typeof final !== "string" || !final.trim()) return blocks;
    let result = {id:`${run?.id}:final`, time:run?.endedAt, text:final, final:true};
    if (last && !(run.messageIndex && run.messageIndex !== last.messageIndex)) {
      const boundary = !run.messageIndex && run.speechBreak;
      // Some saved replies include the whole stream: retain its real sections.
      if (!boundary && blocks.length > 1 && final.startsWith(run.text)) {
        result = {...last, text:final.slice(last.start), final:true}; blocks.pop();
      } else if (!boundary && (final === last.text || final.startsWith(last.text))) {
        result = {...last, text:final, final:true}; blocks.pop();
      } else if (!run.messageIndex && !boundary && last.text.endsWith(final)) {
        // Legacy uninterrupted deltas may end with the exact durable final reply.
        last.text = last.text.slice(0, -final.length);
      }
    }
    return [...blocks, result];
  }
  function speech(run,text,continued) {
    let blocks=streamedSpeech(run);
    if (run.persistRound) for (const block of blocks) block.text = block.text.replace(/\r?\n<!-- PERSIST: (?:COMPLETE|CONTINUE|BLOCKED|REST \d+) -->\s*$/, "");
    const notice=run.fallback&&{id:`${run.id}:fallback`,start:run.text.length,time:run.fallback.at,text:fallbackText(run.fallback),fallback:run.fallback};
    if(run.outcome==="completion_unconfirmed")return capturedSpeech(run).map((block,index)=>({...block,continuation:continued||index>0}));
    if(run.terminal && run.status==="failed") {
      const summary=startupText(run.startup,false) || text || failureText(run.failure);
      if(run.persistRound && run.savedReply && summary.endsWith(run.savedReply) && blocks.at(-1)?.text.trim()===run.savedReply)blocks.pop();
      if(summary)blocks.push({id:`${run.id}:failure`,start:run.text.length,time:run.endedAt,text:summary,final:true,startup:run.startup,failure:run.failure,retry:run.lastRetry,runID:run.runID});
      if(notice)blocks.push(notice);
      return blocks.filter(block=>block.text).map((block,index)=>({...block,continuation:continued||index>0}));
    }
    if(text!==run.text){
      const last=blocks.at(-1);
      if(text.startsWith(run.text)&&last){last.text+=text.slice(run.text.length);}
      else if(last){
        // An empty newer Pi message (or a legacy tool interruption) can precede
        // a final result without streaming deltas. Do not replace the preamble.
        if(last.messageIndex!==run.messageIndex || !run.messageIndex && run.speechBreak && text!==last.text)blocks.push({id:`${run.id}:final`,start:run.text.length,time:run.messageTime||run.endedAt,text,final:true});
        else {last.text=text;last.final=true;}
      } else if(text)blocks=[{id:`${run.id}:final`,start:0,time:run.endedAt||run.time,text,final:true}];
    }
    if(notice)blocks.push(notice);
    return blocks.filter(block=>block.text).map((block,index)=>({...block,continuation:continued||index>0}));
  }
  const speechRange=(blocks,from=0,to=Infinity)=>blocks.flatMap(block=>{
    const start=Math.max(from,block.start),end=Math.min(to,block.start+block.text.length);
    return end>start?[{...block,start,text:block.text.slice(start-block.start,end-block.start)}]:[];
  });
  // A durable permission_expired event: the server let this request time out, so the
  // requested step did not run. Kept per (task, Run, request) and never cleared by settlement.
  function expiredApproval(event,data){
    if(event.type!=="permission_expired"||!data||typeof data.id!=="string"||!data.id||data.id.length>256||data.task_id!==event.task_id||(data.run_id||"")!==(event.run_id||"")||data.status!=="expired"||typeof data.capability!=="string"||!/^[a-z_]{1,64}$/.test(data.capability))return null;
    return {id:data.id,runID:event.run_id||"",taskID:event.task_id,capability:data.capability,employeeID:typeof data.employee_id==="string"?data.employee_id:"",at:event.created_at,eventID:event.id||0};
  }
  // Every expired request of these Runs, once each, in event order.
  const expiredOf=runs=>{const seen=new Map();for(const run of runs||[])for(const item of (typeof run?.expired?.values==="function"?run.expired.values():[]))if(item&&!seen.has(`${item.runID}\0${item.id}`))seen.set(`${item.runID}\0${item.id}`,item);return [...seen.values()].sort((a,b)=>(a.eventID||0)-(b.eventID||0));};
  class Messages {
    constructor() { this.clear(); }
    clear() { this.states = new Map(); }
    state(id) { if (!this.states.has(id)) this.states.set(id, {lastID:0, runs:new Map(), plans:new Map(), imageIDs:new Set(), steers:new Map(), steerEvents:new Set(), changedFiles:new Set(), compactions:new Map(), restores:new Map()}); return this.states.get(id); }
    ingest(event) {
      const state = this.state(event.task_id);
      const data=parse(event.payload);
      if (["steer_queued","steer_delivered","steer_failed","steer_recipient_queued","steer_recipient_delivered","steer_recipient_failed"].includes(event.type)) {
        const recipient=event.type.startsWith("steer_recipient_");
        if (typeof data.id !== "string" || !data.id || (event.type === "steer_queued" && typeof data.message !== "string") || (recipient && (typeof data.recipient_task_id !== "string" || !data.recipient_task_id || typeof data.employee_id !== "string" || !data.employee_id))) return false;
        if (event.id && state.steerEvents.has(event.id)) return false;
        if (event.id) state.steerEvents.add(event.id);
        let steer=state.steers.get(data.id);
        if(!steer){steer={id:`steer:${event.task_id}:${data.id}`,kind:"steer",status:"queued",statusID:0,recipients:new Map()};state.steers.set(data.id,steer);}
        if(recipient){
          const old=steer.recipients.get(data.recipient_task_id);
          if(!old || !old.eventID || (event.id||0)>old.eventID)steer.recipients.set(data.recipient_task_id,{taskID:data.recipient_task_id,employeeID:data.employee_id,status:event.type.slice("steer_recipient_".length),eventID:event.id||0});
          return true;
        }
        if(event.type==="steer_queued" && !steer.time){
          const run=state.runs.get(event.run_id || "legacy") || [...state.runs.values()].at(-1);
          Object.assign(steer,{text:data.message,time:event.created_at,eventID:event.id,runKey:run?.id,textAt:run?.text.length||0});
        } else if(event.type!=="steer_queued" && (!steer.statusID || (event.id||0)>steer.statusID)) {steer.status=event.type.slice(6);steer.statusID=event.id||0;}
        return true;
      }
      if (event.id && event.id <= state.lastID) return false;
      state.lastID = event.id || state.lastID;
      // A compaction is shown at a message boundary: before the reply of the Run it
      // preceded, otherwise after the task's words (never inside streaming text).
      if (event.type === "compaction_summary") {
        const summary = window.BotsTeamCompactionSummary?.parse(data), run = event.run_id ? state.runs.get(event.run_id) : null;
        if (!summary) return false;
        state.compactions.set(summary.id, {key:`${event.task_id}:${summary.id}`, eventID:event.id||0, time:event.created_at, data:summary, replyID:event.run_id ? `reply:${event.task_id}:${event.run_id}` : "", position:event.run_id && !run?.text ? "before" : "after"});
        return true;
      }
      // A committed safe restore is a light system row; messages stay untouched.
      if (event.type === "turn_restored") {
        if (data.state === "committed" && typeof data.operation_id === "string" && data.operation_id && data.task_id === event.task_id && Array.isArray(data.paths) && data.paths.every(path => typeof path === "string")) state.restores.set(data.operation_id, {id:`restore:${event.task_id}:${data.operation_id}`, kind:"restore", time:event.created_at, eventID:event.id||0, receipt:data});
        return true;
      }
      const image = event.type === "image_generated" ? generatedImage(data, event) : null;
      if (event.type === "image_generated" && (!image || state.imageIDs.has(image.id))) return true;
      if (event.type === "team_plan") {
        // The owning Run is the latest one seen before this plan (same rule as
        // project()). Words the Leader keeps saying until it yields (waiting for
        // members or the user) are still its dispatch message, so the pipeline
        // renders after them; only speech after that yield follows the pipeline.
        const ownerKey=[...state.runs.keys()].at(-1),owner=ownerKey===undefined?null:state.runs.get(ownerKey);
        if (Array.isArray(data.tasks) && data.tasks.length <= 9 && data.tasks.every(work => work && typeof work.title === "string" && (!work.depends_on || Array.isArray(work.depends_on)))) {
          const plan={id:`plan:${event.id}`,kind:"plan",plan:data,time:event.created_at,eventID:event.id,ownerKey,textAt:owner?owner.text.length:0};
          state.plans.set(event.id, plan);if(owner&&!owner.terminal)(owner.openPlans ||= []).push(plan);
        }
        if(owner&&!owner.messageOpen)owner.speechBreak=true;
      }
      // A cleanup receipt may stop an existing activity indicator. It does
      // not start a Run or replace the existing placeholder card before replay.
      if (event.type==="remote_execution") {
        const active=state.runs.get(event.run_id || "legacy");
        if(data.state==="unknown" && active && !active.terminal){active.phase="cleanup_unknown";active.tools.clear();active.toolStarts?.clear();active.approvals.clear();active.questions.clear();active.pendingImages.clear();}
        return true;
      }
      // Run telemetry for the pipeline cards: the Run's latest run-scoped token
      // snapshot and its cumulative request-paired output speed. Unknown stays unset.
      if (event.type==="context_usage"||event.type==="model_observation") {
        const run=event.run_id?state.runs.get(event.run_id):null;
        if(!run)return true;
        const count=n=>Number.isSafeInteger(n)&&n>=0;
        if(event.type==="context_usage"){
          const t=data.tokens;
          if(data.usage_scope==="run"&&t&&[t.input,t.output,t.cacheRead,t.cacheWrite].every(count))run.usage={input:t.input,output:t.output,cacheRead:t.cacheRead,cacheWrite:t.cacheWrite,final:data.usage_final===true};
          else if(data.usage_scope==="unknown"){run.usage=null;run.usageUnknown=true;}
        } else {
          const s=data.run_speed;
          if(s&&[s.output_tokens,s.duration_ms,s.measured_calls].every(n=>count(n)&&n>0)&&(!run.speed||s.measured_calls>=run.speed.calls))run.speed={output:s.output_tokens,duration:s.duration_ms,calls:s.measured_calls,partial:s.partial===true};
        }
        return true;
      }
      if (!["model_fallback","model_fallback_skipped","acp_account_switch","auto_retry_start","auto_retry_end","image_generated","run_starting","startup_phase","run_ready","text_delta","thinking_delta","assistant_message_start","assistant_message_end","task_phase","tool_execution_start","tool_execution_end","loop_round","loop_reset_wait","persist_round","task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)&&!event.type.startsWith("permission_")&&!event.type.startsWith("question_")) return true;
      const key = image?.run_id || event.run_id || "legacy";
      let run = state.runs.get(key);
      if(!run&&event.type==="tool_execution_end")return true;
      if (run && event.type==="tool_execution_start" && data.toolCallId && run.toolCalls.has(String(data.toolCallId))) return true;
      if (!run) { run = {id:`reply:${event.task_id}:${key}`,kind:"reply",runID:image?.run_id || event.run_id || "",time:event.created_at,eventID:event.id,text:"",segments:[],status:"running",tools:new Map(),toolCalls:new Set(),completedTools:new Set(),approvals:new Set(),questions:new Set(),images:new Map(),pendingImages:new Map()}; state.runs.set(key,run); }
      if (image) { run.images.set(image.id, image); state.imageIDs.add(image.id); }
      run.lastAt=event.created_at;run.lastEventID=event.id;
      // Pipeline time is the Bot's own run: waiting for earlier steps or a queue slot is not part of it.
      if(run.startedAt===undefined||run.startedAt===null)run.startedAt=event.type==="task_phase"&&QUEUE_PHASES.has(data.phase)?null:event.created_at;
      if(event.type==="run_starting")run.phase="starting";
      if(event.type==="startup_phase"&&typeof data.phase==="string"&&data.phase){run.startupPhase=data.phase;if(!run.phase)run.phase="starting";}
      if(event.type==="run_ready"){run.phase="responding";run.startupPhase="";}
      if(event.type==="auto_retry_start" && Number.isInteger(data.attempt) && Number.isInteger(data.max_attempts) && data.attempt>=1 && data.attempt<=data.max_attempts && data.max_attempts<=100 && Number.isInteger(data.delay_ms) && data.delay_ms>=0 && data.delay_ms<=3600000 && Object.hasOwn(retryReasons,data.category)) {
        run.lastRetry=run.retry={attempt:data.attempt,max:data.max_attempts,delay:data.delay_ms,category:data.category};
        if(httpStatus(data.status))run.retry.status=data.status;
        if(data.category==="overloaded"&&poolDetail(data.detail,data.status) || data.category==="network"&&failureDetails.includes(data.detail))run.retry.detail=data.detail;
      }
      if(event.type==="auto_retry_end"){run.retry=null;if(data.success===true)run.lastRetry=null;}
      if(event.type==="model_fallback"||event.type==="model_fallback_skipped"){const f=safeFallback(data,event.type==="model_fallback_skipped");if(f)run.fallback={...f,at:event.created_at};}
      if(event.type==="loop_round" && Number.isSafeInteger(data.round) && Number.isSafeInteger(data.max_rounds) && data.round>=1 && (data.max_rounds===0 || data.round<=data.max_rounds))run.loopRound={round:data.round,max:data.max_rounds};
      // The limited Run is over, nothing of it is still open; the engine starts the next Run at resume_at.
      if(event.type==="loop_reset_wait"){run.phase="waiting_quota_reset";run.resetWait=window.BotsTeamQuotaReset?.parse(data)||null;run.retry=null;run.tools.clear();run.toolStarts?.clear();run.approvals.clear();run.questions.clear();run.pendingImages.clear();}
      if(event.type==="persist_round" && Number.isSafeInteger(data.round) && Number.isSafeInteger(data.max_rounds) && data.round>=1 && data.round<=data.max_rounds) {
        run.persistRound={round:data.round,max:data.max_rounds}; run.speechBreak=true; run.phase="responding";
      }
      if (messageBoundary(run,event,data)) {
        run.lastStream = "";
        if (run.phase === "typing") run.phase = "responding";
      }
      if(event.type==="assistant_message_end"&&event.id&&run.text)run.forkEventID=event.id; // durable Fork anchor of the last spoken message
      if(!run.messageOpen&&(interrupted(event.type)||event.type.startsWith("permission_")||event.type==="task_phase"&&data.phase==="waiting_children"))run.speechBreak=true;
      if(run.openPlans?.length&&(event.type==="task_phase"&&data.phase==="waiting_children"||event.type==="question_pending")){for(const plan of run.openPlans)plan.yieldAt=run.text.length;run.openPlans=[];}
      if (event.type === "text_delta") {
        if(event.payload){let segment=run.segments.at(-1);if(!segment||run.speechBreak){segment={id:`${run.id}:speech:${event.id||run.segments.length}`,eventID:event.id,start:run.text.length,end:run.text.length,time:event.created_at,messageIndex:run.messageIndex};run.segments.push(segment);}run.text+=event.payload;segment.end=run.text.length;run.speechBreak=false;}
        run.phase="typing";run.textAt=Date.parse(event.created_at)||0;run.lastStream="text";
      }
      if (event.type === "thinking_delta") {run.thinking=(run.thinking||"")+event.payload;run.thinkingVersion=(run.thinkingVersion||0)+1;run.lastStream="thinking";}
      if (event.type === "tool_execution_start") {
        run.lastStream="tool";
        const topLevel=typeof data.toolCallId === "string" && !data.toolCallId.includes("/");
        if (!run.tools.size || (topLevel && run.batchReturned && [...run.tools.keys()].every(id=>typeof id==="string" && id.includes("/")))) run.batchReturned=0;
      }
      if (event.type === "tool_execution_end" && run.tools.size > 1 && run.tools.has(data.toolCallId) &&
          typeof data.toolCallId === "string" && !data.toolCallId.includes("/")) run.batchReturned++;
      if(event.type==="task_phase")run.phase=data.phase;
      // An observed, still-open GenerateImages call is the only placeholder source.
      if(event.type==="tool_execution_start") {const callKey=String(data.toolCallId||event.id||run.toolCalls.size);run.tools.set(data.toolCallId||event.id,data.toolName||"");run.toolCalls.add(callKey);run.phase="tool";if(data.toolName==="GenerateImages")run.pendingImages.set(data.toolCallId||event.id,{id:String(data.toolCallId||event.id),at:event.created_at});}
      if(event.type==="tool_execution_end") {const callKey=String(data.toolCallId||event.id||"");if(callKey){run.toolCalls.add(callKey);run.completedTools.add(callKey);}run.tools.delete(data.toolCallId||event.id);run.pendingImages.delete(data.toolCallId||event.id);if(run.phase!=="waiting_children")run.phase=run.tools.size?"tool":"responding";}
      if(["tool_execution_start","tool_execution_end"].includes(event.type)) {
        const at=Date.parse(event.created_at);
        const callID = data.toolCallId || event.id;
        if (event.type === "tool_execution_end") run.toolStarts?.delete(callID);
        else if (Number.isFinite(at)) (run.toolStarts ||= new Map()).set(callID, at);
        // Only a short target (file path or command) is kept for one-line status rows.
        const args=data.args&&typeof data.args==="object"?data.args:{},text=value=>typeof value==="string"?value.slice(0,1024):"";
        if(event.type==="tool_execution_end" && !data.outcomeUnconfirmed && ((!data.isError && (data.toolName==="write" || data.toolName==="edit")) || (data.toolName==="apply_patch" && Array.isArray(data.changedPaths) && data.changedPaths.length))) {
          const paths = Array.isArray(data.changedPaths) && data.changedPaths.length ? data.changedPaths : [args.path];
          for(const path of paths) if(typeof path==="string" && path.length && path.length<=1024 && state.changedFiles.size<64) state.changedFiles.add(path);
        }
        if(Number.isFinite(at)&&(!run.lastActivity||at>=run.lastActivity.at))run.lastActivity={at,tool:data.toolName||"",ended:event.type==="tool_execution_end",error:!!data.isError,args:{path:text(args.path||args.file_path||args.filePath),command:text(args.command||args.cmd)}};
      }
      const expired=expiredApproval(event,data);
      if(expired&&!(run.expired ||= new Map()).has(expired.id))run.expired.set(expired.id,expired);
      if(["permission_requested","permission_pending"].includes(event.type))run.approvals.add(data.id||event.id);
      else if(event.type.startsWith("permission_"))run.approvals.delete(data.id||event.id);
      if(event.type==="question_pending")run.questions.add(data.id||event.id);
      else if(event.type==="question_answered"||event.type==="question_cancelled")run.questions.delete(data.id||event.id);
      if(event.type==="task_phase"&&data.phase==="waiting_children"){run.tools.clear();run.toolStarts?.clear();run.pendingImages.clear();}
      if(event.type==="task_failed"&&!event.run_id)run.startup=startupKey(data.pre_run_failure);
      if (["task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)) {
        if(run.outcome==="completion_unconfirmed")return true; // the first committed outcome is terminal
        run.status=event.type.slice(5); run.summary=data.summary || "";
        if(completionUnconfirmed(event,data)){
          run.outcome="completion_unconfirmed";
          run.capturedReply=typeof data.captured_reply==="string" && data.captured_reply.trim()?data.captured_reply:"";
          run.forkEventID=0;
        }
        run.failure=event.type==="task_failed"?safeFailure(data.pi_failure):null;
        run.savedReply=typeof data.reply==="string" && (event.type!=="task_failed" || data.reply) ? data.reply : undefined;
        run.finalText=event.type==="task_failed" ? run.summary : run.savedReply;
        run.terminal=true;run.endedAt=event.created_at;run.endEventID=event.id;
        run.tools.clear();run.toolStarts?.clear();run.approvals.clear();run.questions.clear();run.pendingImages.clear();
      }
      return true;
    }
    response(task,run,latest=true,now=Date.now()) {
      if(!latest||run?.terminal||terminal(task.status))return null;
      if(["cleanup_unknown","waiting_cleanup"].includes(task.phase))return {kind:task.phase};
      if(run?.phase==="cleanup_unknown")return {kind:"cleanup_unknown"};
      if(task.control?.user_interrupted)return {kind:"stopping"};
      if(task.control?.dispatch_paused)return {kind:"dispatch_paused"};
      if((run?.phase||task.phase)==="waiting_quota_reset")return {kind:"waiting_quota_reset",wait:run?.resetWait||null};
      if(run?.approvals?.size||task.phase==="waiting_approval")return {kind:"waiting_approval"};
      if(run?.questions?.size||task.phase==="waiting_input")return {kind:"waiting_input"};
      if(run?.retry)return {kind:"retry",...run.retry};
      if(["waiting_children","waiting_dependency","conversation_queue","workspace_queue","run_slot_queue","queued","compacting","saving_attachments","resting"].includes(run?.phase||task.phase))return {kind:run?.phase||task.phase};
      if(run?.tools?.size)return {kind:"tool",tool:[...run.tools.values()].at(-1)};
      if(run?.lastStream==="thinking" && run.thinking)return {kind:"thinking"};
      if(run?.phase==="typing"&&now-(run.textAt||0)>=0&&now-run.textAt<1600)return {kind:"typing"};
      if(task.status==="pending")return {kind:"queued"};
      return {kind:run?.phase==="starting"?"starting":"responding", startupPhase:run?.phase==="starting"?(run?.startupPhase||""):""};
    }
    project(tasks) {
      const entries=[];
      for (const task of tasks) {
        if (task.title === "[Pivot] User requested task stop.") continue;
        const state=this.state(task.id);
        if (!task.parent_id) entries.push({id:`user:${task.id}`,kind:"user",task,time:task.created_at,eventID:0,changedFiles:[...state.changedFiles]});
        if (!task.parent_id) for(const steer of state.steers.values()) if(steer.time) entries.push({...steer,recipients:[...steer.recipients.values()],task});
        if (!task.parent_id) for(const restore of state.restores.values()) entries.push({...restore,task});
        // A plan belongs to the Leader Run that created it: delegate_tasks persists
        // team_plan inside that Run, so the owner is the last Run whose first event
        // precedes the plan. The pipeline renders as part of that message; plans
        // without a known Run (legacy) stay standalone after the user's message.
        const real=[...state.runs.values()],owned=new Map();
        for (const plan of state.plans.values()) {
          const owner=real.filter(run=>(run.eventID||0)<plan.eventID).at(-1);
          if(owner){if(!owned.has(owner))owned.set(owner,[]);owned.get(owner).push({...plan,task});}
          else entries.push({...plan,task});
        }
        let runs=real;
        if (!runs.length) runs=[{id:`reply:${task.id}:legacy`,kind:"reply",text:"",time:task.created_at,eventID:task.parent_id?Number.MAX_SAFE_INTEGER:0}];
        const last=runs.at(-1);
        for (const run of runs) {
          const latest=run===last,plans=owned.get(run)||[];
          if (!latest && !plans.length && !run.text && !run.summary && !run.finalText && !run.outcome && !run.thinking && !run.images?.size && !run.fallback && !run.expired?.size) continue;
          const unconfirmed=run.outcome==="completion_unconfirmed";
          const status=unconfirmed ? "interrupted" : latest ? (run.terminal&&!terminal(task.status)?run.status:task.status) : (run.terminal ? run.status : "settled");
          const text=unconfirmed ? (run.capturedReply || run.text) : run.finalText ?? (latest && terminal(status) ? (task.result_summary || run.summary || run.text) : (run.summary || run.text));
          const activity=this.response(task,run,latest);
          // A working Leader (e.g. waiting for its members) stays visible as a
          // status line next to the Pipeline; only idle empty entries collapse.
          if (!plans.length && !text && !run.thinking && !run.images?.size && !run.expired?.size && state.plans.size && (!latest || (task.status==="pending" && !activity))) continue;
          // Split the Leader's words around its first plan: its dispatch message
          // (everything said before yielding to members or the user), the
          // pipeline, then anything it said in the same Run after that yield.
          // Older Runs that ended without a recorded yield keep the plan offset.
          const splitAt=plan=>Number.isInteger(plan?.yieldAt)?plan.yieldAt:run.terminal?plan?.textAt:undefined;
          const anchor=plans.find(plan=>Number.isInteger(plan.textAt)&&state.runs.get(plan.ownerKey)===run);
          const blocks=speech(run,text,real.indexOf(run)>0&&real.slice(0,real.indexOf(run)).some(previous=>previous.text||previous.finalText));
          // Only a failed task's own Go summary may be localized, never a model reply that happens to match.
          if(!unconfirmed&&(run.finalText==null||run.status==="failed"&&!run.runID&&run.savedReply===undefined)&&latest&&["failed","cancelled","interrupted"].includes(task.status)&&task.result_summary&&text===task.result_summary)for(const block of blocks)if(block.text===text)block.engine=true;
          const anchorAt=splitAt(anchor),planAt=Number.isInteger(anchorAt)&&blocks.some(block=>block.start+block.text.length>anchorAt)?anchorAt:undefined;
          const pendingImages=latest&&!run.terminal&&!terminal(status)?[...(run.pendingImages?.values()||[])]:[];
          const compactions=[...state.compactions.values()].filter(item=>item.replyID===run.id||run===last&&!real.some(other=>other.id===item.replyID)).sort((a,b)=>a.eventID-b.eventID);
          const entry={...run,images:[...(run.images?.values() || [])],expired:expiredOf([run]),pendingImages,kind:"reply",task,latest,status,text,speech:blocks,activity,plans,planAt,compactions,runID:run.runID || (latest?task.run_id:"") || ""};
          // First actual speech fixes a member's place; completion cannot move it
          // and an unspoken dependency never reserves a visible slot.
          if (task.parent_id) {
            entry.orderAt=Date.parse(blocks[0]?.time || run.endedAt || (latest&&terminal(task.status)?task.updated_at:"") || run.time || task.created_at)||0;
            entry.orderSeq=blocks[0]?.eventID || run.eventID || 0;
          }
          const cuts=!task.parent_id?[...state.steers.values()].filter(s=>s.time&&s.runKey===run.id).sort((a,b)=>a.eventID-b.eventID):[];
          if(!cuts.length) entries.push(entry);
          else {
            // "Before" compaction bars belong to the first shown part, the rest to the last.
            let from=0, previous=null, before=entry.compactions.filter(item=>item.position==="before");
            const after=entry.compactions.filter(item=>item.position!=="before");
            for(const cut of [...cuts,null]) {
              const to=cut?cut.textAt:Infinity, part=speechRange(blocks,from,to), lastPart=!cut;
              const partPlans=plans.filter(plan=>(!previous||plan.eventID>previous.eventID)&&(!cut||plan.eventID<cut.eventID));
              const anchor=partPlans.find(plan=>Number.isInteger(plan.textAt)&&state.runs.get(plan.ownerKey)===run),partAt=splitAt(anchor);
              const partPlanAt=Number.isInteger(partAt)&&part.some(block=>block.start+block.text.length>partAt)?partAt:undefined;
              if(part.length || lastPart || partPlans.length) {const own=[...before,...(lastPart?after:[])];before=[];entries.push({...entry,id:previous?`${run.id}:after:${previous.id}`:entry.id,time:previous?.time||entry.time,eventID:previous?(previous.eventID||0)+0.5:entry.eventID,text:part.map(b=>b.text).join(""),speech:part,latest:lastPart&&entry.latest,activity:lastPart?entry.activity:null,outcome:lastPart?entry.outcome:undefined,capturedReply:lastPart?entry.capturedReply:undefined,plans:partPlans,planAt:partPlanAt,images:lastPart?entry.images:[],expired:lastPart?entry.expired:[],pendingImages:lastPart?entry.pendingImages:[],compactions:own,forkEventID:lastPart?entry.forkEventID:0,thinking:previous?"":entry.thinking});}
              if(cut){from=cut.textAt;previous=cut;}
            }
          }
        }
      }
      const time=e=>Date.parse(e.time)||0,at=e=>e.orderAt??time(e),cmp=(x,y)=>x===y?0:x<y?-1:1;
      entries.sort((a,b)=>cmp(at(a),at(b))||cmp(a.orderSeq??(a.eventID||0),b.orderSeq??(b.eventID||0))||cmp(time(a),time(b))||(a.kind==="user"?-1:b.kind==="user"?1:a.id.localeCompare(b.id)));
      return entries;
    }
    // Group by actual ancestry, never by Bot identity or proximity in time.
    group(entries,tasks) {
      const byID=new Map(tasks.map(task=>[task.id,task])),groups=new Map();
      for(const entry of entries){
        let root=entry.task,seen=new Set([root.id]);
        while(root.parent_id&&byID.has(root.parent_id)&&!seen.has(root.parent_id)) {const parent=byID.get(root.parent_id);if(parent.project_id!==entry.task.project_id||parent.channel!==entry.task.channel)break;root=parent;seen.add(root.id);}
        if(!groups.has(root.id))groups.set(root.id,{id:root.id,root,entries:[],children:[]});
        const group=groups.get(root.id);group.entries.push(entry);if(entry.task.id!==root.id&&!group.children.some(child=>child.id===entry.task.id))group.children.push(entry.task);
      }
      return [...groups.values()].sort((a,b)=>(Date.parse(a.root.created_at)||0)-(Date.parse(b.root.created_at)||0)||a.id.localeCompare(b.id));
    }
  }
  const node=(tag,cls,text)=>{const el=document.createElement(tag);el.className=cls;if(text!==undefined)el.textContent=text;return el;};
  function expiredText(item,english,label){
    const capability=(typeof label==="function"?label(item.capability,english):"")||item.capability;
    return english?`Approval expired · this request did not run · ${capability}`:`授权已过期 · 本次请求未执行 · ${capability}`;
  }
  const reconcile=(parent,nodes)=>{for(let i=0;i<nodes.length;i++)if(parent.children[i]!==nodes[i])parent.insertBefore(nodes[i],parent.children[i]||null);const keep=new Set(nodes);for(const child of Array.from(parent.children))if(!keep.has(child))child.remove();};
  // Stable DOM outside Markdown: streaming/final text updates cannot erase the gallery.
  function renderImages(ref, entry, english) {
    const images = (entry.images || []).filter(image => generatedImage(image, {task_id:entry.task.id, run_id:entry.runID}));
    const pending = Array.isArray(entry.pendingImages) ? entry.pendingImages.filter(item => item && typeof item.id === "string" && item.id) : [];
    if (!images.length && !pending.length && !ref.imageGallery) return;
    if (!ref.imageGallery) {
      ref.imageGallery = node("section", "imagegen-gallery"); ref.imageNodes = new Map();
      ref.card.insertBefore(ref.imageGallery, ref.actions || null);
    }
    const gallery = ref.imageGallery; gallery.hidden = !images.length && !pending.length;
    // The viewer group is this message's finished images only (no placeholders, no other messages).
    ref.imageItems = images;
    gallery.setAttribute("aria-label", english ? "Generated images" : "生成的图片");
    const desired = images.map((image, index) => {
      let card = ref.imageNodes.get(image.id);
      if (!card) {
        card = node("figure", "imagegen-image"); card.style.setProperty("--imagegen-delay", `${Math.min(index, 4) * 32}ms`);
        const preview = node("div", "imagegen-thumbnail"), img = node("img"), status = node("span", "imagegen-image-status");
        preview.dataset.state = "loading"; status.setAttribute("role", "status"); img.loading = "lazy"; img.decoding = "async";
        if (image.width && image.height) { img.width = image.width; img.height = image.height; }
        const caption = node("figcaption", "imagegen-caption"), model = node("strong", "", image.model_id);
        const dimensions = image.width && image.height ? ` · ${image.width} × ${image.height}` : "";
        caption.append(model, node("small", "", `${image.provider_id}${dimensions}`));
        const actions = node("div", "imagegen-image-actions"), original = node("button", "imagegen-view"), download = node("a"), retry = node("button", "text-btn");
        original.type = "button";
        // Open the shared viewer with the live group; focus returns to this button.
        const view = () => { const group = ref.imageItems || [image], current = group.find(item => item.id === image.id) || image; window.BotsTeamImageGeneration?.openImage?.(current, card._english, group, original); };
        original.addEventListener("click", view);
        img.addEventListener("click", () => { if (preview.dataset.state === "ready") view(); });
        download.href = `${image.url}?download=1`; download.download = image.file_name;
        retry.type = "button"; retry.hidden = true;
        card._localize = en => {
          card._english = en; img.alt = en ? "Generated image" : "生成的图片";
          original.textContent = en ? "View larger" : "查看大图"; download.textContent = en ? "Download" : "下载";
          retry.textContent = en ? "Retry preview" : "重试预览";
          status.textContent = preview.dataset.state === "error" ? (en ? "Preview unavailable. Retry or view the larger image." : "预览加载失败，可重试或查看大图。") : (en ? "Loading image…" : "正在加载图片…");
        };
        img.addEventListener("load", () => { preview.dataset.state = "ready"; status.hidden = true; retry.hidden = true; });
        img.addEventListener("error", () => { preview.dataset.state = "error"; status.hidden = false; retry.hidden = false; card._localize(card._english); });
        retry.addEventListener("click", () => { preview.dataset.state = "loading"; retry.hidden = true; status.hidden = false; card._localize(card._english); img.src = image.url; });
        preview.append(img, status); actions.append(original, download, retry); caption.appendChild(actions); card.append(preview, caption);
        card._localize(english); img.src = image.url; ref.imageNodes.set(image.id, card);
      }
      card._localize(english); return card;
    });
    // Placeholder only while the observed GenerateImages call is still open;
    // it carries no prompt, provider data or progress claim.
    for (const item of pending) {
      const key = `pending:${item.id}`;
      let card = ref.imageNodes.get(key);
      if (!card) {
        card = node("figure", "imagegen-image imagegen-pending");
        const preview = node("div", "imagegen-thumbnail"), status = node("span", "sr-only"), caption = node("figcaption", "imagegen-caption"), title = node("strong", ""), hint = node("small", "");
        preview.dataset.state = "generating"; preview.setAttribute("aria-hidden", "true"); status.setAttribute("role", "status");
        caption.append(title, hint); card.append(preview, status, caption);
        card._localize = en => { status.textContent = en ? "Generating image…" : "正在生成图片…"; title.textContent = en ? "Generating image" : "正在生成图片"; hint.textContent = en ? "The image appears here when ready" : "完成后会显示在这里"; };
        ref.imageNodes.set(key, card);
      }
      card._localize(english); desired.push(card);
    }
    reconcile(gallery, desired);
    const keep = new Set([...images.map(image => image.id), ...pending.map(item => `pending:${item.id}`)]);
    for (const id of ref.imageNodes.keys()) if (!keep.has(id)) ref.imageNodes.delete(id);
  }
  class ConversationUI {
    constructor(){this.scope="";this.turns=new Map();this.calls=new Map();this.footer=null;}
    tickPresence(ref, now = Date.now(), connected = true) {
      const wait = ref?.observedWait;
      if (!wait || ref.presence.hidden) return;
      const text = connected ? waitText(wait,wait.english,now) : wait.english ? "Reconnecting…" : "正在重连…";
      const quiet = !connected || !!text && !wait.count;
      const time = ref.presenceTime;
      if (time.textContent !== text) time.textContent = text;
      if (time.hidden !== !text) time.hidden = !text;
      if (ref.presence.dataset.quiet !== String(quiet)) ref.presence.dataset.quiet = String(quiet);
    }
    update(ref,entry,english=false,speechOnly=false,connected=true){
      renderImages(ref, entry, english);
      this.renderExpired(ref, entry, english);
      window.BotsTeamCompactionSummary?.render(ref, entry, english);
      window.BotsTeamForkReply?.decorate(ref, entry, english);
      if(!ref.presence){
        ref.presence=node("div","chat-response-state");ref.presence.setAttribute("role","status");
        const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));
        ref.presenceLabel=node("span","response-label");ref.presenceTime=node("span","response-last-time");ref.presenceTime.setAttribute("aria-live","off");ref.presence.append(dots,ref.presenceLabel,ref.presenceTime);ref.authorInfo.appendChild(ref.presence);
      }
      const state=entry.activity;ref.presence.hidden=!state;if(!state)ref.presence.dataset.busy="false";ref.typingCursor.style.display=state?.kind==="typing"&&entry.text?"inline-block":"none";
      // Main team conversation is speech-only. Full replies stay inline; tools and
      // context live in the right-side IDE view, never inside a disclosure here.
      const last=entry.lastActivity,view=last&&window.BotsTeamActivity?.describe({name:last.tool,args:{},ended:last.ended,error:last.error},english,entry.status);
      // Cached formatter: same options and text as toLocaleTimeString(locale,{hour12:false}).
      const clock=last&&view?timeFormat(english?"en-GB":"zh-CN").format(last.at):"";
      const observed=last&&view?`${english?"Last observed":"最近活动"}：${view.title} · ${view.outcome} · ${clock}`:"";
      ref.lastActivityLabel.textContent=observed;
      ref.observedWait=null;
      if (!state || !speechOnly) ref.presence.dataset.quiet="false";
      if (!speechOnly || !state) ref.presenceTime.hidden=!observed||!["responding","tool"].includes(state?.kind);
      if(observed && !speechOnly){ref.presenceTime.textContent=`· ${clock}`;ref.presenceTime.title=observed;}
      const checkpoint=entry.persistRound, persist=checkpoint ? `∞ Persist ${checkpoint.round}/${checkpoint.max}` : "";
      if (!state && persist && entry.latest && terminal(entry.status) && entry.outcome!=="completion_unconfirmed") {
        const summary=entry.task?.result_summary || entry.summary || "";
        let outcome=english?"Stopped · goal unconfirmed":"已停止 · 目标未确认";
        if(entry.status==="completed")outcome=english?"Model reported completion":"模型报告已完成";
        else if(summary.startsWith("Persist round limit"))outcome=english?"Round limit reached":"已达轮次上限";
        else if(summary.startsWith("Persist blocked"))outcome=english?"Blocked":"遇到阻碍";
        else if(summary.startsWith("Persist stopped"))outcome=english?"Checkpoint missing":"未收到有效验收结果";
        ref.presence.hidden=false; ref.presenceTime.hidden=true; ref.presenceLabel.textContent=persist+" · "+outcome; ref.presence.dataset.state="settled"; return;
      }
      if(!state && entry.loopRound) { ref.presence.hidden=false; ref.presenceTime.hidden=true; const loop=entry.loopRound, summary=entry.summary||entry.task?.result_summary||""; let outcome=english?"stopped or incomplete; not verified":"已停止或未完成，未验证"; if(entry.status==="completed")outcome=english?"model-reported, not independently verified":"模型报告结果，未独立验证"; else if(summary.includes("round limit"))outcome=english?"round limit reached; not verified":"达到轮次上限，未验证"; else if(entry.resetWait&&!entry.latest)outcome=english?"limit reached; continued after the reset":"已达限额，重置后已继续"; else if(summary.includes("Loop blocked"))outcome=english?"blocked; not verified":"遇到阻碍，未验证"; ref.presenceLabel.textContent=`Loop ${loop.round}${loop.max ? `/${loop.max}` : ""} · ${outcome}`; ref.presence.dataset.state="settled"; return; }
      if(!state && entry.outcome==="completion_unconfirmed" && !["cleanup_unknown","waiting_cleanup"].includes(entry.task.phase)) {
        ref.presence.hidden=false; ref.presenceTime.hidden=true;
        ref.presenceLabel.textContent=completionUnconfirmedNote(english);
        ref.presence.dataset.state="completion_unconfirmed"; return;
      }
      if(!state)return;
      const labels={typing:["正在回复","Replying"],responding:["等待响应","Waiting for response"],starting:["正在启动","Starting"],queued:["已收到 · 等待执行","Received · queued"],waiting_children:["等待本轮成员交付","Waiting for this turn’s members"],waiting_dependency:["等待前置交付","Waiting for dependency"],workspace_queue:["等待工作区","Waiting for workspace"],run_slot_queue:["等待空闲执行位","Waiting for a run slot"],waiting_approval:["等待你的授权","Waiting for your approval"],dispatch_paused:["自动派工已暂停","Auto-dispatch paused"]};
      labels.resting=["休息中 · 等待下次检查", "Resting · awaiting next check"];
      labels.thinking=["思考中", "Thinking"]; labels.stopping=["正在停止", "Stopping"];
      if (entry.messageOpen && !entry.lastStream) labels.responding=["等待模型输出", "Waiting for model output"];
      labels.conversation_queue = ["等待前一条回复", "Waiting for the previous response"];
      labels.waiting_quota_reset=["等待额度重置后继续","Waiting for quota reset"];
      labels.waiting_input=["等待你的选择","Waiting for your choice"];labels.saving_attachments=["正在把附件保存到工程","Saving attachments to the project"];labels.compacting=["正在压缩上下文，完成后自动继续","Compacting context; continues automatically"];
      labels.cleanup_unknown=["已中断 · 清理待核验","Interrupted · cleanup unconfirmed"];
      labels.waiting_cleanup=["等待远端清理","Waiting for remote cleanup"];
      const startupText = state.kind === "starting" && state.startupPhase ? window.BotsTeamCapabilities?.startupLabel?.(state.startupPhase, english) : "";
      const label=state.kind==="retry" ? retryText(state,english) : state.kind==="waiting_quota_reset"&&window.BotsTeamQuotaReset ? window.BotsTeamQuotaReset.label(state.wait,english) : state.kind==="tool" ? (window.BotsTeamTeamBlock?.actionText(entry,english) || window.BotsTeamActivity?.describe({name:state.tool,args:{}},english).title || (english?"Using tool":"正在使用工具")) : (startupText || (labels[state.kind]||labels.responding)[english?1:0]);
      const loop = entry.loopRound; const displayLabel = persist ? persist+" · "+label : loop ? `Loop ${loop.round}${loop.max ? `/${loop.max}` : ""} · ${label}` : label;
      if(ref.presenceLabel.textContent!==displayLabel)ref.presenceLabel.textContent=displayLabel;ref.presence.dataset.state=state.kind;
      ref.presence.dataset.busy=String(["typing","thinking","responding","starting","tool","queued","waiting_children","conversation_queue","workspace_queue","run_slot_queue","compacting","saving_attachments"].includes(state.kind));
      if(speechOnly) {
        const wait = !entry.task?.parent_id && observedWait(entry,state.kind);
        if (wait) {
          ref.observedWait={...wait,english};
          ref.presenceTime.title=wait.count ? (english?"Since the tool call, including any approval wait. Not process CPU time.":"从工具调用开始计时，包含等待审批的时间，不代表进程实际执行时长。") : (english?"Since the latest observed activity. Silence alone does not mean failure.":"从最近一次活动事件计时，暂时没有新事件并不表示任务失败。");
          this.tickPresence(ref, Date.now(), connected);
        } else {
          ref.presenceTime.hidden=true; ref.presence.dataset.quiet="false";
        }
      }
    }
    // "Approval expired · not run · capability" stays on the reply after settlement and
    // after a reload (rebuilt from SSE history). Continuing is the existing retry path.
    renderExpired(ref,entry,english=false){
      const records=Array.isArray(entry.expired)?entry.expired:[];
      if(!records.length&&!ref.expiredBox)return;
      if(!ref.expiredBox){ref.expiredBox=node("div","permission-expired-list");ref.expiredBox.setAttribute("role","note");ref.expiredRows=node("div","permission-expired-rows");ref.expiredContinue=node("button","text-btn permission-expired-continue");ref.expiredContinue.type="button";ref.expiredContinue.addEventListener("click",()=>{const id=ref.expiredTask;if(id&&!ref.expiredContinue.hidden)this.continueTask?.(id);});ref.expiredBox.append(ref.expiredRows,ref.expiredContinue);}
      if(ref.expiredBox.parentElement!==ref.card)ref.card.insertBefore(ref.expiredBox,ref.actions&&ref.actions.parentElement===ref.card?ref.actions:null);
      ref.expiredBox.hidden=!records.length;
      const stamp=JSON.stringify([english,records.map(item=>[item.runID,item.id,item.capability])]);
      if(ref.expiredStamp!==stamp){ref.expiredStamp=stamp;ref.expiredRows.replaceChildren(...records.map(item=>node("p","permission-expired",expiredText(item,english,this.capability))));}
      const task=entry.task||{},settled=terminal(task.status);
      ref.expiredTask=task.id;
      ref.expiredContinue.hidden=!records.length||!settled||!entry.latest||!!task.control?.replacement_task_id||!!task.loop_id||!this.continueTask||this.canContinue?.(task)===false;
      ref.expiredContinue.textContent=task.parent_id?(english?"Let it continue":"让它继续"):(english?"Continue task":"继续任务");
    }
    layout(entries,nodes,tasks,scope,english=false){
      if(this.scope!==scope){this.scope=scope;this.turns.clear();this.calls.clear();}
      const projection=new Messages(),groups=projection.group(entries,tasks),rendered=new Map(entries.map((entry,index)=>[entry.id,nodes[index]]));
      const latestTeam=[...groups].reverse().find(group=>group.children.length)?.id;
      const owners=new Map(groups.flatMap(group=>group.entries.map(entry=>[entry.id,group]))),segments=[];
      // One voice per turn: the Leader. Members are rows in its team block and
      // their full replies live in the member detail, never in the timeline. Drop
      // them before splitting, so a late member reply can neither open a segment
      // nor carry its turn's footer below a newer turn.
      const members=new Set(groups.flatMap(group=>group.children.map(task=>task.id))),visible=entries.filter(entry=>!members.has(entry.task.id)),lastVisible=new Map();
      // Restore rows are appended notes: they never carry a turn's footer.
      for(const entry of visible)if(entry.kind!=="restore")lastVisible.set(owners.get(entry.id),entry);
      // Task ownership must not pull a newly sent steer back above a newer turn.
      // Split only the visual wrapper when chronological entries change owners.
      for(const entry of visible){const group=owners.get(entry.id),last=segments.at(-1);if(last?.group===group)last.entries.push(entry);else segments.push({group,entries:[entry]});}
      return segments.map(segment=>{
        const group=segment.group,key=`${group.id}:${segment.entries[0].id}`;
        let turn=this.turns.get(key);if(!turn){turn=node("section","conversation-turn");turn.dataset.conversationId=group.id;this.turns.set(key,turn);}
        // Legacy plans without a known Run sit right after the user message.
        const ordered=[...segment.entries.filter(e=>e.kind==="user"),...segment.entries.filter(e=>e.kind==="plan"),...segment.entries.filter(e=>!["user","plan","restore"].includes(e.kind))];
        const items=ordered.map(entry=>rendered.get(entry.id)).filter(Boolean);
        const footer=segment.entries.includes(lastVisible.get(group))?this.footer?.(group,group.id===latestTeam,english):null;if(footer)items.push(...(Array.isArray(footer)?footer:[footer]));
        items.push(...segment.entries.filter(e=>e.kind==="restore").map(entry=>rendered.get(entry.id)).filter(Boolean));
        reconcile(turn,items);return items.length?turn:null;
      }).filter(Boolean);
    }
    sending(timeline,english=false,options={}) {
      const receipt=node("div","chat-send-receipt"), user=node("div","chat-user-message"), author=node("span","chat-user-author",english?"You":"你"), bubble=node("div","chat-user-bubble",options.text||"");
      user.append(author,bubble);
      const bot=node("div","chat-card speech-only status-only"), header=node("div","chat-card-header"), who=node("div","chat-author"), avatar=node("span","chat-avatar"), info=node("div","chat-author-info"), name=node("span","chat-author-name",options.name||"Bot");
      options.avatar?.(avatar);
      const status=node("div","chat-response-state"), label=node("span","response-label",english?"Sending message…":"正在发送消息…");
      status.setAttribute("role","status");status.dataset.state="sending";status.dataset.busy="true";
      const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));
      status.append(dots,label);info.append(name,status);who.append(avatar,info);header.appendChild(who);bot.appendChild(header);receipt.append(user,bot);timeline.appendChild(receipt);return receipt;
    }
  }
  // Presentation only: markers never enter raw text, copy or final reply data.
  const timeFormats=new Map(),timeFormat=locale=>{let format=timeFormats.get(locale);if(!format)timeFormats.set(locale,format=new Intl.DateTimeFormat(locale,{hour:"numeric",minute:"numeric",second:"numeric",hour12:false}));return format;};
  // Re-render a row only when an input changed: primitives compare with ===, the small
  // structured notices (startup/failure/retry/fallback) by their serialized value.
  const speechStamp=(block,options)=>[block.text,block.plain,block.engine,block.runID,options.english,options.root,options.version,JSON.stringify([block.startup,block.failure,block.retry,block.fallback])];
  function renderSpeech(container,blocks,options={}) {
    if(!container._speechActive){container.replaceChildren();container._speechActive=true;}
    const rows=container._speechRows ||= new Map(),desired=[];
    for(const block of blocks){
      let row=rows.get(block.id);
      if(!row){row=node("section","transcript-speech");row._marker=node("div","transcript-continuation");row._label=node("span","");row._label.hidden=true;row._time=node("time","");row._timeText="";row._marker.append(row._label,row._time);row._body=node("div","transcript-speech-body message-markdown");row.append(row._marker,row._body);rows.set(block.id,row);}
      const at=Date.parse(block.time),timed=block.continuation&&Number.isFinite(at);
      const timeText=timed?timeFormat(options.english?"en-GB":"zh-CN").format(at):"";
      if(row._marker.hidden!==!timed){row._marker.hidden=!timed;row._time.hidden=!timed;}
      if(row._timeText!==timeText)row._time.textContent=row._timeText=timeText;
      if(timed&&row._time.dateTime!==block.time){row._time.dateTime=block.time;row._time.title=block.time;}
      const stamp=speechStamp(block,options);
      if(!row._stamp||stamp.some((value,i)=>value!==row._stamp[i])){
        row.classList?.toggle("model-fallback-notice",!!block.fallback);
        if(block.fallback)row._body.textContent=fallbackText(block.fallback,!!options.english);
        else if(block.startup)row._body.textContent=startupText(block.startup,!!options.english);
        else if(block.failure){
          const f=block.failure,en=!!options.english,[title,...body]=failureParts(f,en,block.retry),head=node("strong","pi-failure-heading",title);
          const details=node("details","pi-failure-details"),summary=node("summary","",en?"Diagnostics":"诊断详情"),lines=[];
          lines.push(`${en?"Source":"来源"}: ${f.source==="model"?(en?"Pi model response":"Pi 模型响应"):f.source==="agent"?(en?"Pi agent event":"Pi Agent 事件"):(en?"Pi process":"Pi 进程")}`);
          lines.push(`${en?"Category":"类别"}: ${f.code}`);
          if(f.kind)lines.push(`${en?"Provider error type":"服务商错误类型"}: ${f.kind}`);
          if(f.detail)lines.push(`${en?"Detail":"详情"}: ${failureDetailLabels[f.detail][en?1:0]}`);
          if(f.status)lines.push(`${f.source==="process"?(en?"Exit code":"退出码"):"HTTP"}: ${f.status}`);
          if(typeof block.runID==="string" && /^[A-Za-z0-9_-]{1,128}$/.test(block.runID))lines.push(`Run: ${block.runID}`);
          if(block.retry)lines.push(`${en?"Last observed automatic retry":"最后观察到的自动重试"}: ${block.retry.attempt}/${block.retry.max}`);
          details.append(summary,...lines.map(line=>node("div","",line)));row._body.replaceChildren(head,...body.map(line=>node("p","pi-failure-note",line)),details);
        }else{const shown=block.engine?engineSummary(block.text,!!options.english):block.text;if(!block.plain && window.BotsTeamMessages?.render)window.BotsTeamMessages.render(row._body,shown,options);else row._body.textContent=shown;}
        row._stamp=stamp;
      }
      desired.push(row);
    }
    reconcile(container,desired);for(const [id,row]of rows)if(!desired.includes(row))rows.delete(id);
  }
  Messages.renderSpeech=renderSpeech;
  Messages.expired=expiredOf;Messages.expiredText=(item,english,label)=>expiredText(item,english,label);
  Messages.memberSpeech=memberSpeech;
  Messages.speechRange=speechRange;
  window.BotsTeamMessageProjection = Messages;
  window.BotsTeamConversationUI = ConversationUI;
  Messages.failureText=failureText;Messages.retryText=retryText;Messages.fallbackText=fallbackText;Messages.engineSummary=engineSummary;
  Messages.recoverySettings = (run, english) => {
    const code = safeFailure(run?.failure)?.code;
    if (code === "model_unavailable" || ["model:not_configured", "model:resolve_failed", "member:disabled"].includes(run?.startup)) {
      return {tab:"bots", label:english ? "Check Bot settings" : "检查 Bot 设置"};
    }
    if (["authentication", "permission", "not_found"].includes(code)) {
      return {tab:"providers", label:english ? "Check providers" : "检查服务商"};
    }
    return null;
  };
  Messages.observedWait=observedWait;Messages.waitText=waitText;
  Messages.startupText=startupText;
  Messages.completionUnconfirmedLabel=completionUnconfirmedLabel;Messages.completionUnconfirmed=completionUnconfirmed;
})();
