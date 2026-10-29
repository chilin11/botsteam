// Read-only, Run-scoped presentation of observed assistant text and tool activity.
(function () {
  "use strict";
  const parse = value => { try { const data=JSON.parse(value);return data && typeof data==="object" && !Array.isArray(data)?data:{}; } catch { return {}; } };
  const clip = (value, max = 2000) => typeof value === "string" ? value.slice(0, max) : "";
  function redact(value) {
    return (typeof value === "string" ? value : "").replace(/(\b(?:Bearer|Basic)\s+)[\w.+/=-]+/gi, "$1[redacted]")
      .replace(/((?:api[_-]?key|access[_-]?token|password|secret|authorization)\s*[=:]\s*)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/((?:--api-key|--token|--password|--secret)\s+)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/\bsk-[a-z\d_-]{12,}/gi, "[redacted]");
  }
  function merge(previous, event) {
    const data = parse(event.payload);
    const ended = event.type === "tool_execution_end";
    if (previous?.ended && !ended) return previous;
    return {kind:"tool", id:previous?.id || `${event.run_id || event.task_id}:${data.toolCallId || event.id}`, taskID:event.task_id, runID:event.run_id,
      name:clip(data.toolName || previous?.name, 128), args:{...(previous?.args || {}), ...(data.args || {})}, ended,
      error:!!data.isError, summary:clip(data.summary || data.result?.content?.filter(item => item.type === "text").map(item => item.text).join("\n")), version:(previous?.version || 0)+1};
  }
  const handoff = call => Object.assign(call,{handedOff:true,ended:true,error:false,summary:"",version:(call.version||0)+1});
  const labels = {
    read:["读取文件","Read file"], write:["写入文件","Write file"], edit:["修改文件","Edit file"], bash:["运行命令","Run command"],
    delegate_task:["委派子任务","Delegate task"], delegate_tasks:["安排团队分工","Plan team tasks"], team_list:["查看团队成员","List team members"],
    get_task_result:["查看子任务结果","Check task result"], task_status:["查看任务状态","Check task status"], preview_file:["请求页面预览","Request preview"],
    task_result:["查看子任务结果","Check task result"],task_history:["查找任务记录","Search task history"],skill_list:["查找技能","Find skills"],plugin_list:["查看可用插件","List plugins"],plugin_call:["执行插件工具","Run plugin tool"],context_compact:["压缩上下文","Compact context"],find:["查找文件","Find files"],grep:["搜索文件内容","Search file contents"],ls:["列出目录","List directory"],
    memory_search:["检索记忆","Search memory"], memory_save:["保存记忆","Save memory"], memory_update:["更新记忆","Update memory"], memory_forget:["移除记忆","Forget memory"],
    todo_write:["更新清单","Update checklist"], computer_screenshot:["截取屏幕","Take screenshot"], computer_action:["操作桌面","Desktop action"], skill_search:["检索技能","Search skills"], skill_read:["读取技能","Read skill"], skill_save:["保存技能","Save skill"], plugin_execute:["执行插件","Run plugin"]
  };
  function describe(call, english = false, status = "running") {
    const text = (zh, en) => english ? en : zh, args = call.args || {}, file = ["read","write","edit"].includes(call.name);
    const title = (labels[call.name] || ["调用工具","Run tool"])[english ? 1 : 0];
    let detail = redact(args.path || args.command || args.title || args.query || args.plugin_id || args.task_id || [args.action, args.keys || args.app].filter(Boolean).join(" · ") || "");
    if (call.name === "read" && args.offset) detail += text(` · 从第 ${args.offset} 行`, ` · from line ${args.offset}`);
    if (call.name === "read" && args.limit) detail += text(` · 最多 ${args.limit} 行`, ` · up to ${args.limit} lines`);
    let outcome = call.ended ? (call.error ? text("失败","Failed") : text("已完成","Completed")) : ["running","pending"].includes(status) ? text("进行中","Running") : text("已停止 · 结果未确认","Stopped · outcome unconfirmed");
    if(call.handedOff)outcome=text("已交接 · 等待子任务","Handed off · waiting for child tasks");
    let output = "";
    // Never reproduce file bodies or diffs, even when replaying older raw events.
    if (!file && call.summary) {
      const raw = call.summary.trim();
      if (/^[\[{]/.test(raw)) {
        const result = parse(raw); output = redact(result.message || result.error || "");
      } else output = redact(raw);
    }
    if (file && call.error) outcome = text("失败 · 请检查路径、权限或运行状态","Failed · check path, permissions or run status");
    return {title, detail, outcome, output, path:args.path || "", error:call.error, active:!call.ended && ["running","pending"].includes(status)};
  }
  const node = (tag, cls, value) => { const el=document.createElement(tag); el.className=cls; if(value !== undefined)el.textContent=value; return el; };
  function renderTool(container, call, options = {}) {
    const view=describe(call, options.english, options.status), header=node("div","activity-heading"), mark=node("span","activity-mark",call.handedOff?"↳":view.active?"◌":call.ended?(view.error?"✕":"✓"):"–");
    header.append(mark,node("strong","",view.title),node("span","activity-outcome",view.outcome));
    const body=node("div","activity-detail");
    const path=view.path && window.BotsTeamMessages?.localPath(view.path,options.root);
    if(path && options.open){const link=node("button","message-file-link",view.detail);link.type="button";link.dataset.artifactPath=path;link.addEventListener("click",()=>options.open(path));body.appendChild(link);}
    else body.textContent=view.detail;
    container.replaceChildren(header,body);
    container.classList.toggle("is-error",view.error); container.classList.toggle("is-active",view.active);
    if(view.output)container.appendChild(node("pre","activity-output",view.output));
  }
  class Projection {
    constructor(){this.clear();}
    clear(){this.tasks=new Map();}
    ingest(event){
      let task=this.tasks.get(event.task_id);if(!task){task={lastID:0,runs:new Map()};this.tasks.set(event.task_id,task);}
      if(event.id && event.id<=task.lastID)return false;task.lastID=event.id||task.lastID;
      const key=event.run_id||"legacy";let run=task.runs.get(key);
      if(!run){run={entries:[],calls:new Map(),version:0};task.runs.set(key,run);}
      if(event.type==="text_delta"){
        let last=run.entries.at(-1);if(last?.kind!=="text"){last={kind:"text",text:""};run.entries.push(last);}
        last.text+=event.payload;run.version++;
      }else if(["tool_execution_start","tool_execution_end"].includes(event.type)){
        const data=parse(event.payload),id=`${key}:${data.toolCallId||event.id}`,previous=run.calls.get(id),call=merge(previous,event);
        if(previous){const index=run.entries.indexOf(previous);if(index>=0)run.entries[index]=call;}else run.entries.push(call);
        run.calls.set(id,call);run.version++;
      }else if(event.type==="session_warning" && parse(event.payload).code==="session_checkpoint_unavailable") {run.entries.push({kind:"notice"});run.version++;}
      else if(event.type.startsWith("task_")&&["task_completed","task_failed","task_cancelled","task_interrupted"].includes(event.type)) {run.status=event.type.slice(5);run.version++;}
      if(event.type==="task_phase" && parse(event.payload).phase==="waiting_children"){
        const call=[...run.calls.values()].reverse().find(call=>["delegate_task","delegate_tasks"].includes(call.name));
        if(call){handoff(call);run.version++;}
      }
      return true;
    }
    render(container,taskID,runID,options={}){
      const runs=this.tasks.get(taskID)?.runs,run=runs?.get(runID||"legacy"),status=run?.status||options.status||"running";
      const stamp=`${taskID}:${runID}:${run?.version||0}:${status}:${options.english}`;
      if(container._activityStamp===stamp)return;container._activityStamp=stamp;
      const rows=container._activityRows ||= new Map(), desired=[];
      if(!run?.entries.length){container.replaceChildren(node("p","activity-empty",options.english?"No execution activity observed yet.":"尚未观察到执行活动。"));rows.clear();return;}
      for(const [index,entry] of run.entries.entries()){
        const key=entry.kind==="tool"?entry.id:`text:${index}`;
        let row=rows.get(key);
        if(!row){row=node("div",entry.kind==="text"?"activity-assistant":"activity-row");rows.set(key,row);}
        if(entry.kind==="text"){const text=redact(entry.text);if(row.textContent!==text)row.textContent=text;}
        else if(entry.kind==="notice")row.textContent=options.english?"Session checkpoint could not be saved. History reuse is not reliable for this turn.":"会话 checkpoint 未能保存，本轮历史续用不保证可靠。";
        else if(row._version!==`${entry.version}:${status}:${options.english}`){renderTool(row,entry,{...options,status});row._version=`${entry.version}:${status}:${options.english}`;}
        desired.push(row);
      }
      for(let i=0;i<desired.length;i++)if(container.children[i]!==desired[i])container.insertBefore(desired[i],container.children[i]||null);
      for(const child of Array.from(container.children))if(!desired.includes(child))child.remove();
      for(const [key,row]of rows)if(!desired.includes(row))rows.delete(key);
    }
    renderTask(container,taskID,options={}){
      const runs=this.tasks.get(taskID)?.runs;
      const populated=runs?[...runs].filter(([,run])=>run.entries.length).map(([id])=>id):[];
      const ids=populated.length?populated:[runs?.size?[...runs.keys()].at(-1):"legacy"];
      if(container._taskID!==taskID){container.replaceChildren();container._runViews=new Map();container._taskID=taskID;}
      const views=container._runViews;
      for(const id of ids){
        let body=views.get(id);
        if(!body){body=node("section","member-run-trace");body.dataset.runId=id;views.set(id,body);container.appendChild(body);}
        this.render(body,taskID,id,options);
      }
      for(const [id,body]of views)if(!ids.includes(id)){body.remove();views.delete(id);}
    }
  }
  window.BotsTeamActivity=Object.freeze({Projection,merge,describe,renderTool,redact,handoff});
})();
