// Read-only projections of durable tasks/events; never a second chat history.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const parse = value => {try{return JSON.parse(value)||{};}catch{return {};}};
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
  function speech(run,text,continued) {
    let blocks=(run.segments||[]).map(segment=>({...segment,text:run.text.slice(segment.start,segment.end)}));
    if(run.terminal && run.status==="failed") { if(text)blocks.push({id:`${run.id}:failure`,start:run.text.length,time:run.endedAt,text,final:true}); return blocks.filter(block=>block.text).map((block,index)=>({...block,continuation:continued||index>0})); }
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
    return blocks.filter(block=>block.text).map((block,index)=>({...block,continuation:continued||index>0}));
  }
  const speechRange=(blocks,from=0,to=Infinity)=>blocks.flatMap(block=>{
    const start=Math.max(from,block.start),end=Math.min(to,block.start+block.text.length);
    return end>start?[{...block,start,text:block.text.slice(start-block.start,end-block.start)}]:[];
  });
  class Messages {
    constructor() { this.clear(); }
    clear() { this.states = new Map(); }
    state(id) { if (!this.states.has(id)) this.states.set(id, {lastID:0, runs:new Map(), plans:new Map(), imageIDs:new Set(), steers:new Map(), steerEvents:new Set()}); return this.states.get(id); }
    ingest(event) {
      const state = this.state(event.task_id);
      const data=parse(event.payload);
      if (["steer_queued","steer_delivered","steer_failed"].includes(event.type)) {
        if (typeof data.id !== "string" || !data.id || (event.type === "steer_queued" && typeof data.message !== "string")) return false;
        if (event.id && state.steerEvents.has(event.id)) return false;
        if (event.id) state.steerEvents.add(event.id);
        let steer=state.steers.get(data.id);
        if(!steer){steer={id:`steer:${event.task_id}:${data.id}`,kind:"steer",status:"queued",statusID:0};state.steers.set(data.id,steer);}
        if(event.type==="steer_queued" && !steer.time){
          const run=state.runs.get(event.run_id || "legacy") || [...state.runs.values()].at(-1);
          Object.assign(steer,{text:data.message,time:event.created_at,eventID:event.id,runKey:run?.id,textAt:run?.text.length||0});
        } else if(event.type!=="steer_queued" && (!steer.statusID || (event.id||0)>steer.statusID)) {steer.status=event.type.slice(6);steer.statusID=event.id||0;}
        return true;
      }
      if (event.id && event.id <= state.lastID) return false;
      state.lastID = event.id || state.lastID;
      const image = event.type === "image_generated" ? generatedImage(data, event) : null;
      if (event.type === "image_generated" && (!image || state.imageIDs.has(image.id))) return true;
      if (event.type === "team_plan") {
        // The owning Run is the latest one seen before this plan (same rule as
        // project()); remember how much of its text preceded the plan so the
        // pipeline renders between the Leader's opening words and what follows.
        const ownerKey=[...state.runs.keys()].at(-1),owner=ownerKey===undefined?null:state.runs.get(ownerKey);
        if (Array.isArray(data.tasks) && data.tasks.length <= 9 && data.tasks.every(work => work && typeof work.title === "string" && (!work.depends_on || Array.isArray(work.depends_on)))) state.plans.set(event.id, {id:`plan:${event.id}`,kind:"plan",plan:data,time:event.created_at,eventID:event.id,ownerKey,textAt:owner?owner.text.length:0});
        if(owner&&!owner.messageOpen)owner.speechBreak=true;
      }
      if (!["auto_retry_start","auto_retry_end","image_generated","run_starting","run_ready","text_delta","thinking_delta","assistant_message_start","assistant_message_end","task_phase","tool_execution_start","tool_execution_end","loop_round","task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)&&!event.type.startsWith("permission_")&&!event.type.startsWith("question_")) return true;
      const key = image?.run_id || event.run_id || "legacy";
      let run = state.runs.get(key);
      if(!run&&event.type==="tool_execution_end")return true;
      if (!run) { run = {id:`reply:${event.task_id}:${key}`,kind:"reply",runID:image?.run_id || event.run_id || "",time:event.created_at,eventID:event.id,text:"",segments:[],status:"running",tools:new Map(),approvals:new Set(),questions:new Set(),images:new Map(),pendingImages:new Map()}; state.runs.set(key,run); }
      if (image) { run.images.set(image.id, image); state.imageIDs.add(image.id); }
      run.lastAt=event.created_at;run.lastEventID=event.id;
      if(event.type==="run_starting")run.phase="starting";
      if(event.type==="run_ready")run.phase="responding";
      if(event.type==="auto_retry_start" && Number.isInteger(data.attempt) && Number.isInteger(data.max_attempts) && data.attempt>=1 && data.attempt<=data.max_attempts && data.max_attempts<=100 && Number.isInteger(data.delay_ms) && data.delay_ms>=0 && data.delay_ms<=3600000 && ["rate_limit","network","overloaded","quota","unknown"].includes(data.category))run.retry={attempt:data.attempt,max:data.max_attempts,delay:data.delay_ms,category:data.category};
      if(event.type==="auto_retry_end")run.retry=null;
      if(event.type==="loop_round" && Number.isSafeInteger(data.round) && Number.isSafeInteger(data.max_rounds) && data.round>=1 && (data.max_rounds===0 || data.round<=data.max_rounds))run.loopRound={round:data.round,max:data.max_rounds};
      messageBoundary(run,event,data);
      if(!run.messageOpen&&(interrupted(event.type)||event.type.startsWith("permission_")||event.type==="task_phase"&&data.phase==="waiting_children"))run.speechBreak=true;
      if (event.type === "text_delta") {
        if(event.payload){let segment=run.segments.at(-1);if(!segment||run.speechBreak){segment={id:`${run.id}:speech:${event.id||run.segments.length}`,eventID:event.id,start:run.text.length,end:run.text.length,time:event.created_at,messageIndex:run.messageIndex};run.segments.push(segment);}run.text+=event.payload;segment.end=run.text.length;run.speechBreak=false;}
        run.phase="typing";run.textAt=Date.parse(event.created_at)||0;run.lastStream="text";
      }
      if (event.type === "thinking_delta") {run.thinking=(run.thinking||"")+event.payload;run.thinkingVersion=(run.thinkingVersion||0)+1;run.lastStream="thinking";}
      if (event.type === "tool_execution_start") run.lastStream="tool";
      if(event.type==="task_phase")run.phase=data.phase;
      // An observed, still-open GenerateImages call is the only placeholder source.
      if(event.type==="tool_execution_start") {run.tools.set(data.toolCallId||event.id,data.toolName||"");run.phase="tool";if(data.toolName==="GenerateImages")run.pendingImages.set(data.toolCallId||event.id,{id:String(data.toolCallId||event.id),at:event.created_at});}
      if(event.type==="tool_execution_end") {run.tools.delete(data.toolCallId||event.id);run.pendingImages.delete(data.toolCallId||event.id);if(run.phase!=="waiting_children")run.phase=run.tools.size?"tool":"responding";}
      if(["tool_execution_start","tool_execution_end"].includes(event.type)) {
        const at=Date.parse(event.created_at);
        // Only a short target (file path or command) is kept for one-line status rows.
        const args=data.args&&typeof data.args==="object"?data.args:{},text=value=>typeof value==="string"?value.slice(0,1024):"";
        if(Number.isFinite(at)&&(!run.lastActivity||at>=run.lastActivity.at))run.lastActivity={at,tool:data.toolName||"",ended:event.type==="tool_execution_end",error:!!data.isError,args:{path:text(args.path||args.file_path||args.filePath),command:text(args.command||args.cmd)}};
      }
      if(["permission_requested","permission_pending"].includes(event.type))run.approvals.add(data.id||event.id);
      else if(event.type.startsWith("permission_"))run.approvals.delete(data.id||event.id);
      if(event.type==="question_pending")run.questions.add(data.id||event.id);
      else if(event.type==="question_answered"||event.type==="question_cancelled")run.questions.delete(data.id||event.id);
      if(event.type==="task_phase"&&data.phase==="waiting_children"){run.tools.clear();run.pendingImages.clear();}
      if(event.type==="remote_execution"&&data.state==="unknown"){run.phase="cleanup_unknown";run.tools.clear();run.approvals.clear();run.questions.clear();run.pendingImages.clear();}
      if (["task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)) { run.status=event.type.slice(5); run.summary=data.summary || ""; run.savedReply=typeof data.reply==="string" && (event.type!=="task_failed" || data.reply) ? data.reply : undefined; run.finalText=event.type==="task_failed" ? run.summary : run.savedReply; run.terminal=true;run.endedAt=event.created_at;run.endEventID=event.id;run.tools.clear();run.approvals.clear();run.questions.clear();run.pendingImages.clear(); }
      return true;
    }
    response(task,run,latest=true,now=Date.now()) {
      if(!latest||run?.terminal||terminal(task.status))return null;
      if(["cleanup_unknown","waiting_cleanup"].includes(task.phase))return {kind:task.phase};
      if(run?.phase==="cleanup_unknown")return {kind:"cleanup_unknown"};
      if(task.control?.user_interrupted)return {kind:"stopping"};
      if(task.control?.dispatch_paused)return {kind:"dispatch_paused"};
      if(run?.approvals?.size||task.phase==="waiting_approval")return {kind:"waiting_approval"};
      if(run?.questions?.size||task.phase==="waiting_input")return {kind:"waiting_input"};
      if(run?.retry)return {kind:"retry",...run.retry};
      if(["waiting_children","waiting_dependency","conversation_queue","workspace_queue","run_slot_queue","queued"].includes(run?.phase||task.phase))return {kind:run?.phase||task.phase};
      if(run?.tools?.size)return {kind:"tool",tool:[...run.tools.values()].at(-1)};
      if(run?.lastStream==="thinking" && run.thinking)return {kind:"thinking"};
      if(run?.phase==="typing"&&now-(run.textAt||0)>=0&&now-run.textAt<1600)return {kind:"typing"};
      if(task.status==="pending")return {kind:"queued"};
      return {kind:run?.phase==="starting"?"starting":"responding"};
    }
    project(tasks) {
      const entries=[];
      for (const task of tasks) {
        if (task.title === "[Pivot] User requested task stop.") continue;
        const state=this.state(task.id);
        if (!task.parent_id) entries.push({id:`user:${task.id}`,kind:"user",task,time:task.created_at,eventID:0});
        if (!task.parent_id) for(const steer of state.steers.values()) if(steer.time) entries.push({...steer,task});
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
          if (!latest && !plans.length && !run.text && !run.summary && !run.finalText && !run.thinking && !run.images?.size) continue;
          const status=latest ? (run.terminal&&!terminal(task.status)?run.status:task.status) : (run.terminal ? run.status : "settled");
          const text=run.finalText ?? (latest && terminal(status) ? (task.result_summary || run.summary || run.text) : (run.summary || run.text));
          const activity=this.response(task,run,latest);
          // A working Leader (e.g. waiting for its members) stays visible as a
          // status line next to the Pipeline; only idle empty entries collapse.
          if (!plans.length && !text && !run.thinking && !run.images?.size && state.plans.size && (!latest || (task.status==="pending" && !activity))) continue;
          // Split the Leader's words around its first plan: opening text, the
          // pipeline, then anything it said after delegating in the same Run.
          const anchor=plans.find(plan=>Number.isInteger(plan.textAt)&&state.runs.get(plan.ownerKey)===run);
          const blocks=speech(run,text,real.indexOf(run)>0&&real.slice(0,real.indexOf(run)).some(previous=>previous.text||previous.finalText));
          const planAt=anchor&&blocks.some(block=>block.start+block.text.length>anchor.textAt)?anchor.textAt:undefined;
          const pendingImages=latest&&!run.terminal&&!terminal(status)?[...(run.pendingImages?.values()||[])]:[];
          const entry={...run,images:[...(run.images?.values() || [])],pendingImages,kind:"reply",task,latest,status,text,speech:blocks,activity,plans,planAt,runID:run.runID || (latest?task.run_id:"") || ""};
          // First actual speech fixes a member's place; completion cannot move it
          // and an unspoken dependency never reserves a visible slot.
          if (task.parent_id) {
            entry.orderAt=Date.parse(blocks[0]?.time || run.endedAt || (latest&&terminal(task.status)?task.updated_at:"") || run.time || task.created_at)||0;
            entry.orderSeq=blocks[0]?.eventID || run.eventID || 0;
          }
          const cuts=!task.parent_id?[...state.steers.values()].filter(s=>s.time&&s.runKey===run.id).sort((a,b)=>a.eventID-b.eventID):[];
          if(!cuts.length) entries.push(entry);
          else {
            let from=0, previous=null;
            for(const cut of [...cuts,null]) {
              const to=cut?cut.textAt:Infinity, part=speechRange(blocks,from,to), lastPart=!cut;
              const partPlans=plans.filter(plan=>(!previous||plan.eventID>previous.eventID)&&(!cut||plan.eventID<cut.eventID));
              const anchor=partPlans.find(plan=>Number.isInteger(plan.textAt)&&state.runs.get(plan.ownerKey)===run);
              const partPlanAt=anchor&&part.some(block=>block.start+block.text.length>anchor.textAt)?anchor.textAt:undefined;
              if(part.length || lastPart || partPlans.length) entries.push({...entry,id:previous?`${run.id}:after:${previous.id}`:entry.id,time:previous?.time||entry.time,eventID:previous?(previous.eventID||0)+0.5:entry.eventID,text:part.map(b=>b.text).join(""),speech:part,latest:lastPart&&entry.latest,activity:lastPart?entry.activity:null,plans:partPlans,planAt:partPlanAt,images:lastPart?entry.images:[],pendingImages:lastPart?entry.pendingImages:[],thinking:previous?"":entry.thinking});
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
        const actions = node("div", "imagegen-image-actions"), original = node("a"), download = node("a"), retry = node("button", "text-btn");
        original.href = image.url; original.target = "_blank"; original.rel = "noopener noreferrer";
        original.addEventListener("click", event => { if (window.BotsTeamImageGeneration?.openImage) { event.preventDefault(); window.BotsTeamImageGeneration.openImage(image, card._english); } });
        download.href = `${image.url}?download=1`; download.download = image.file_name;
        retry.type = "button"; retry.hidden = true;
        card._localize = en => {
          card._english = en; img.alt = en ? "Generated image" : "生成的图片";
          original.textContent = en ? "Open original ↗" : "打开原图 ↗"; download.textContent = en ? "Download" : "下载";
          retry.textContent = en ? "Retry preview" : "重试预览";
          status.textContent = preview.dataset.state === "error" ? (en ? "Preview unavailable. Retry or open the original." : "预览加载失败，可重试或打开原图。") : (en ? "Loading image…" : "正在加载图片…");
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
    update(ref,entry,english=false,speechOnly=false){
      renderImages(ref, entry, english);
      if(!ref.presence){
        ref.presence=node("div","chat-response-state");ref.presence.setAttribute("role","status");
        const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));
        ref.presenceLabel=node("span","response-label");ref.presenceTime=node("time","response-last-time");ref.presence.append(dots,ref.presenceLabel,ref.presenceTime);ref.authorInfo.appendChild(ref.presence);
      }
      const state=entry.activity;ref.presence.hidden=!state;if(!state)ref.presence.dataset.busy="false";ref.typingCursor.style.display=state?.kind==="typing"&&entry.text?"inline-block":"none";
      // Main team conversation is speech-only. Full replies stay inline; tools and
      // context live in the right-side IDE view, never inside a disclosure here.
      const last=entry.lastActivity,view=last&&window.BotsTeamActivity?.describe({name:last.tool,args:{},ended:last.ended,error:last.error},english,entry.status);
      const observed=last&&view?`${english?"Last observed":"最近活动"}：${view.title} · ${view.outcome} · ${new Date(last.at).toLocaleTimeString(english?"en-GB":"zh-CN",{hour12:false})}`:"";
      ref.lastActivityLabel.textContent=observed;
      ref.presenceTime.hidden=!observed||!["responding","tool"].includes(state?.kind);
      if(observed){ref.presenceTime.textContent=`· ${new Date(last.at).toLocaleTimeString(english?"en-GB":"zh-CN",{hour12:false})}`;ref.presenceTime.dateTime=new Date(last.at).toISOString();ref.presenceTime.title=observed;}
      if(!state && entry.loopRound) { ref.presence.hidden=false; ref.presenceTime.hidden=true; const loop=entry.loopRound, summary=entry.summary||entry.task?.result_summary||""; let outcome=english?"stopped or incomplete; not verified":"已停止或未完成，未验证"; if(entry.status==="completed")outcome=english?"model-reported, not independently verified":"模型报告结果，未独立验证"; else if(summary.includes("round limit"))outcome=english?"round limit reached; not verified":"达到轮次上限，未验证"; else if(summary.includes("Loop blocked"))outcome=english?"blocked; not verified":"遇到阻碍，未验证"; ref.presenceLabel.textContent=`Loop ${loop.round}${loop.max ? `/${loop.max}` : ""} · ${outcome}`; ref.presence.dataset.state="settled"; return; }
      if(!state)return;
      const labels={typing:["正在回复","Replying"],responding:["等待响应","Waiting for response"],starting:["正在启动","Starting"],queued:["已收到 · 等待执行","Received · queued"],waiting_children:["等待本轮成员交付","Waiting for this turn’s members"],waiting_dependency:["等待前置交付","Waiting for dependency"],workspace_queue:["等待工作区","Waiting for workspace"],run_slot_queue:["等待空闲执行位","Waiting for a run slot"],waiting_approval:["等待你的授权","Waiting for your approval"],dispatch_paused:["自动派工已暂停","Auto-dispatch paused"]};
      labels.thinking=["思考中", "Thinking"]; labels.stopping=["正在停止", "Stopping"];
      labels.conversation_queue = ["等待前一条回复", "Waiting for the previous response"];
      labels.waiting_input=["等待你的选择","Waiting for your choice"];
      labels.cleanup_unknown=["已中断 · 清理待核验","Interrupted · cleanup unconfirmed"];
      labels.waiting_cleanup=["等待远端清理","Waiting for remote cleanup"];
      const retryReasons={rate_limit:["服务商限流 (429)","Provider rate limit (429)"],network:["网络中断","Network error"],overloaded:["服务暂时繁忙","Provider unavailable"],quota:["服务商额度或账单限制","Provider quota or billing limit"],unknown:["请求暂时失败","Temporary request failure"]};
      const label=state.kind==="retry" ? `${(retryReasons[state.category]||retryReasons.unknown)[english?1:0]} · ${english?"Retry":"重试"} ${state.attempt}/${state.max} · ${Math.ceil(state.delay/1000)}s` : state.kind==="tool" ? (window.BotsTeamTeamBlock?.actionText(entry,english) || window.BotsTeamActivity?.describe({name:state.tool,args:{}},english).title || (english?"Using tool":"正在使用工具")) : (labels[state.kind]||labels.responding)[english?1:0];
      const loop = entry.loopRound; const displayLabel = loop ? `Loop ${loop.round}${loop.max ? `/${loop.max}` : ""} · ${label}` : label;
      if(ref.presenceLabel.textContent!==displayLabel)ref.presenceLabel.textContent=displayLabel;ref.presence.dataset.state=state.kind;
      ref.presence.dataset.busy=String(["typing","thinking","responding","starting","tool","queued","waiting_children","conversation_queue","workspace_queue","run_slot_queue"].includes(state.kind));
      if(speechOnly)ref.presenceTime.hidden=true;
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
      for(const entry of visible)lastVisible.set(owners.get(entry.id),entry);
      // Task ownership must not pull a newly sent steer back above a newer turn.
      // Split only the visual wrapper when chronological entries change owners.
      for(const entry of visible){const group=owners.get(entry.id),last=segments.at(-1);if(last?.group===group)last.entries.push(entry);else segments.push({group,entries:[entry]});}
      return segments.map(segment=>{
        const group=segment.group,key=`${group.id}:${segment.entries[0].id}`;
        let turn=this.turns.get(key);if(!turn){turn=node("section","conversation-turn");turn.dataset.conversationId=group.id;this.turns.set(key,turn);}
        // Legacy plans without a known Run sit right after the user message.
        const ordered=[...segment.entries.filter(e=>e.kind==="user"),...segment.entries.filter(e=>e.kind==="plan"),...segment.entries.filter(e=>e.kind!=="user"&&e.kind!=="plan")];
        const items=ordered.map(entry=>rendered.get(entry.id)).filter(Boolean);
        const footer=segment.entries.at(-1)===lastVisible.get(group)?this.footer?.(group,group.id===latestTeam,english):null;if(footer)items.push(...(Array.isArray(footer)?footer:[footer]));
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
  function renderSpeech(container,blocks,options={}) {
    if(!container._speechActive){container.replaceChildren();container._speechActive=true;}
    const rows=container._speechRows ||= new Map(),desired=[];
    for(const block of blocks){
      let row=rows.get(block.id);
      if(!row){row=node("section","transcript-speech");row._marker=node("div","transcript-continuation");row._label=node("span","");row._time=node("time","");row._marker.append(row._label,row._time);row._body=node("div","transcript-speech-body message-markdown");row.append(row._marker,row._body);rows.set(block.id,row);}
      const at=Date.parse(block.time),timed=block.continuation&&Number.isFinite(at);
      row._marker.hidden=!timed;row._label.hidden=true;row._label.textContent="";
      row._time.hidden=!timed;row._time.textContent="";
      if(timed){row._time.dateTime=block.time;row._time.textContent=new Date(at).toLocaleTimeString(options.english?"en-GB":"zh-CN",{hour12:false});row._time.title=block.time;}
      const stamp=JSON.stringify([block.text,options.english,options.root,options.version]);
      if(row._stamp!==stamp){if(window.BotsTeamMessages?.render)window.BotsTeamMessages.render(row._body,block.text,options);else row._body.textContent=block.text;row._stamp=stamp;}
      desired.push(row);
    }
    reconcile(container,desired);for(const [id,row]of rows)if(!desired.includes(row))rows.delete(id);
  }
  Messages.renderSpeech=renderSpeech;
  Messages.speechRange=speechRange;
  window.BotsTeamMessageProjection = Messages;
  window.BotsTeamConversationUI = ConversationUI;
})();
