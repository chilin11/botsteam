// Read-only projections of durable tasks/events; never a second chat history.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const parse = value => {try{return JSON.parse(value)||{};}catch{return {};}};
  class Messages {
    constructor() { this.clear(); }
    clear() { this.states = new Map(); }
    state(id) { if (!this.states.has(id)) this.states.set(id, {lastID:0, runs:new Map(), plans:new Map()}); return this.states.get(id); }
    ingest(event) {
      const state = this.state(event.task_id);
      if (event.id && event.id <= state.lastID) return false;
      state.lastID = event.id || state.lastID;
      const data=parse(event.payload);
      if (event.type === "team_plan") {
        if (Array.isArray(data.tasks) && data.tasks.length <= 9 && data.tasks.every(work => work && typeof work.title === "string" && (!work.depends_on || Array.isArray(work.depends_on)))) state.plans.set(event.id, {id:`plan:${event.id}`,kind:"plan",plan:data,time:event.created_at,eventID:event.id});
      }
      if (!["run_starting","run_ready","text_delta","task_phase","tool_execution_start","tool_execution_end","task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)&&!event.type.startsWith("permission_")) return true;
      const key = event.run_id || "legacy";
      let run = state.runs.get(key);
      if(!run&&event.type==="tool_execution_end")return true;
      if (!run) { run = {id:`reply:${event.task_id}:${key}`,kind:"reply",runID:event.run_id || "",time:event.created_at,eventID:event.id,text:"",status:"running",tools:new Map(),approvals:new Set()}; state.runs.set(key,run); }
      if(event.type==="run_starting")run.phase="starting";
      if(event.type==="run_ready")run.phase="responding";
      if (event.type === "text_delta") {run.text = (run.text + event.payload).slice(-40000);run.phase="typing";run.textAt=Date.parse(event.created_at)||0;}
      if(event.type==="task_phase")run.phase=data.phase;
      if(event.type==="tool_execution_start") {run.tools.set(data.toolCallId||event.id,data.toolName||"");run.phase="tool";}
      if(event.type==="tool_execution_end") {run.tools.delete(data.toolCallId||event.id);if(run.phase!=="waiting_children")run.phase=run.tools.size?"tool":"responding";}
      if(["tool_execution_start","tool_execution_end"].includes(event.type)) {
        const at=Date.parse(event.created_at);
        if(Number.isFinite(at)&&(!run.lastActivity||at>=run.lastActivity.at))run.lastActivity={at,tool:data.toolName||"",ended:event.type==="tool_execution_end",error:!!data.isError};
      }
      if(["permission_requested","permission_pending"].includes(event.type))run.approvals.add(data.id||event.id);
      else if(event.type.startsWith("permission_"))run.approvals.delete(data.id||event.id);
      if(event.type==="task_phase"&&data.phase==="waiting_children")run.tools.clear();
      if (["task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)) { run.status=event.type.slice(5); run.summary=data.summary || ""; run.terminal=true;run.tools.clear();run.approvals.clear(); }
      return true;
    }
    response(task,run,latest=true,now=Date.now()) {
      if(!latest||run?.terminal||terminal(task.status))return null;
      if(task.control?.dispatch_paused)return {kind:"dispatch_paused"};
      if(run?.approvals?.size||task.phase==="waiting_approval")return {kind:"waiting_approval"};
      if(["waiting_children","waiting_dependency","conversation_queue","workspace_queue","run_slot_queue","queued"].includes(run?.phase||task.phase))return {kind:run?.phase||task.phase};
      if(run?.tools?.size)return {kind:"tool",tool:[...run.tools.values()].at(-1)};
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
        for (const plan of state.plans.values()) entries.push({...plan,task});
        let runs=[...state.runs.values()];
        if (!runs.length) runs=[{id:`reply:${task.id}:legacy`,kind:"reply",text:"",time:task.created_at,eventID:task.parent_id?Number.MAX_SAFE_INTEGER:0}];
        const last=runs.at(-1);
        for (const run of runs) {
          const latest=run===last;
          if (!latest && !run.text && !run.summary) continue;
          const status=latest ? (run.terminal&&!terminal(task.status)?run.status:task.status) : (run.terminal ? run.status : "settled");
          const text=latest && terminal(status) ? (task.result_summary || run.summary || run.text) : (run.summary || run.text);
          if (!text && state.plans.size && (!latest || task.status==="pending")) continue;
          entries.push({...run,kind:"reply",task,latest,status,text,activity:this.response(task,run,latest),runID:run.runID || (latest?task.run_id:"") || ""});
        }
      }
      const time=e=>Date.parse(e.time)||0;
      entries.sort((a,b)=>time(a)-time(b)||(a.eventID||0)-(b.eventID||0)||(a.kind==="user"?-1:b.kind==="user"?1:a.id.localeCompare(b.id)));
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
  class ConversationUI {
    constructor(){this.scope="";this.turns=new Map();this.calls=new Map();this.footer=null;}
    update(ref,entry,english=false){
      if(!ref.presence){
        ref.presence=node("div","chat-response-state");ref.presence.setAttribute("role","status");
        const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));
        ref.presenceLabel=node("span","response-label");ref.presenceTime=node("time","response-last-time");ref.presence.append(dots,ref.presenceLabel,ref.presenceTime);ref.authorInfo.appendChild(ref.presence);
      }
      const state=entry.activity;ref.presence.hidden=!state;ref.typingCursor.style.display=state?.kind==="typing"&&entry.text?"inline-block":"none";
      // Long member deliveries share the same disclosure as execution details.
      const abbreviated=!!entry.task.parent_id&&entry.text?.length>320;
      if(abbreviated&&!ref.memberPreview){
        ref.memberPreview=node("p","member-reply-preview");ref.sumContent.insertBefore(ref.memberPreview,ref.typingCursor);
        ref.fullReply=node("div","member-full-reply");ref.fullReplyLabel=node("h4","");ref.fullReply.appendChild(ref.fullReplyLabel);ref.details.insertBefore(ref.fullReply,ref.detailsBody);
      }
      if(ref.memberPreview){
        ref.memberPreview.hidden=ref.fullReply.hidden=!abbreviated;
        if(abbreviated){ref.memberPreview.textContent=entry.text.replace(/\s+/g," ").trim().slice(0,240)+"…";ref.fullReplyLabel.textContent=english?"Full member reply":"成员完整回复";if(ref.sumTextNode.parentElement!==ref.fullReply)ref.fullReply.appendChild(ref.sumTextNode);}
        else if(ref.sumTextNode.parentElement!==ref.sumContent)ref.sumContent.insertBefore(ref.sumTextNode,ref.memberPreview);
      }
      const last=entry.lastActivity,view=last&&window.BotsTeamActivity?.describe({name:last.tool,args:{},ended:last.ended,error:last.error},english,entry.status);
      const observed=last&&view?`${english?"Last observed":"最近活动"}：${view.title} · ${view.outcome} · ${new Date(last.at).toLocaleTimeString(english?"en-GB":"zh-CN",{hour12:false})}`:"";
      ref.lastActivityLabel.textContent=observed;
      ref.presenceTime.hidden=!observed||!["responding","tool"].includes(state?.kind);
      if(observed){ref.presenceTime.textContent=`· ${new Date(last.at).toLocaleTimeString(english?"en-GB":"zh-CN",{hour12:false})}`;ref.presenceTime.dateTime=new Date(last.at).toISOString();ref.presenceTime.title=observed;}
      if(!state)return;
      const labels={typing:["正在回复","Replying"],responding:["等待响应","Waiting for response"],starting:["正在启动","Starting"],queued:["已收到 · 等待执行","Received · queued"],waiting_children:["等待本轮成员交付","Waiting for this turn’s members"],waiting_dependency:["等待前置交付","Waiting for dependency"],workspace_queue:["等待工作区","Waiting for workspace"],run_slot_queue:["等待空闲执行位","Waiting for a run slot"],waiting_approval:["等待你的授权","Waiting for your approval"],dispatch_paused:["自动派工已暂停","Auto-dispatch paused"]};
      labels.conversation_queue = ["等待前一条回复", "Waiting for the previous response"];
      const label=state.kind==="tool"?(window.BotsTeamActivity?.describe({name:state.tool,args:{}},english).title||(english?"Using tool":"正在使用工具")):(labels[state.kind]||labels.responding)[english?1:0];
      if(ref.presenceLabel.textContent!==label)ref.presenceLabel.textContent=label;ref.presence.dataset.state=state.kind;
    }
    layout(entries,nodes,tasks,scope,english=false){
      if(this.scope!==scope){this.scope=scope;this.turns.clear();this.calls.clear();}
      const projection=new Messages(),groups=projection.group(entries,tasks),rendered=new Map(entries.map((entry,index)=>[entry.id,nodes[index]]));
      const latestTeam=[...groups].reverse().find(group=>group.children.length)?.id;
      return groups.map(group=>{
        let turn=this.turns.get(group.id);if(!turn){turn=node("section","conversation-turn");turn.dataset.conversationId=group.id;this.turns.set(group.id,turn);}
        const children=new Set(group.children.map(task=>task.id)),items=[];let added=false;
        for(const entry of group.entries){
          if(!children.has(entry.task.id)){items.push(rendered.get(entry.id));continue;}
          if(group.children.length <= 1){items.push(rendered.get(entry.id));continue;}
          if(added)continue;added=true;
          let call=this.calls.get(group.id);
          if(!call){
            const el=node("details","team-call-group"),summary=node("summary","team-call-heading"),title=node("span","team-call-title"),status=node("span","team-call-progress"),body=node("div","team-call-body");
            summary.append(title,status);el.append(summary,body);
            el.addEventListener("toggle",()=>{el.dataset.userToggled="true";});
            call={el,title,status,body};this.calls.set(group.id,call);
          }
          const isLive = group.children.some(task => !terminal(task.status));
          if(call.el.dataset.userToggled !== "true") call.el.open = true;
          const members=new Set(group.children.map(task=>task.assigned_employee_id)),settled=group.children.filter(task=>terminal(task.status)).length,failed=group.children.filter(task=>["failed","cancelled","interrupted"].includes(task.status)).length;
          call.title.textContent=english?`Team activity · ${members.size} Bots`:`本轮成员活动 · ${members.size} 位 Bot`;
          call.status.textContent=english?`${settled}/${group.children.length} settled${failed?` · ${failed} incomplete`:""}`:`${settled}/${group.children.length} 已结算${failed?` · ${failed} 未完成`:""}`;
          call.el.dataset.parentTaskId=group.id;
          const childByID=new Map(group.children.map(c=>[c.id,c])),childDepth=new Map(),indexByID=new Map(group.children.map((c,i)=>[c.id,i]));
          const visitChild=(t,visited)=>{
            if(childDepth.has(t.id))return childDepth.get(t.id);
            if(visited.has(t.id))return 0;visited.add(t.id);let d=0;
            for(const depID of t.dependency_task_ids||[]){const dep=childByID.get(depID);if(dep)d=Math.max(d,visitChild(dep,visited)+1);else d=Math.max(d,1);}
            childDepth.set(t.id,d);return d;
          };
          const childEntries=group.entries.filter(item=>children.has(item.task.id));
          childEntries.sort((a,b)=>{
            const aRev=a.task.kind==="review"?1:0,bRev=b.task.kind==="review"?1:0;
            if(aRev!==bRev)return aRev-bRev;
            const da=visitChild(a.task,new Set()),db=visitChild(b.task,new Set());
            if(da!==db)return da-db;
            const dt=(Date.parse(a.task.created_at)||0)-(Date.parse(b.task.created_at)||0);if(dt!==0)return dt;return (indexByID.get(a.task.id)||0)-(indexByID.get(b.task.id)||0);
          });
          const childNodes=childEntries.map(item=>{const child=rendered.get(item.id);if(child)child.classList.add("team-member-call");return child;}).filter(Boolean);
          reconcile(call.body,childNodes);items.push(call.el);
        }
        const footer=this.footer?.(group,group.id===latestTeam,english);if(footer)items.push(...(Array.isArray(footer)?footer:[footer]));
        reconcile(turn,items);return turn;
      });
    }
    sending(timeline,english=false){const receipt=node("div","chat-send-receipt",english?"Sending message…":"正在发送消息…");receipt.setAttribute("role","status");timeline.appendChild(receipt);return receipt;}
  }
  window.BotsTeamMessageProjection = Messages;
  window.BotsTeamConversationUI = ConversationUI;
})();
