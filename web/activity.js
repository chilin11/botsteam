// Read-only, Run-scoped presentation of observed assistant text and tool activity.
(function () {
  "use strict";
  const parse = value => { try { const data=JSON.parse(value);return data && typeof data==="object" && !Array.isArray(data)?data:{}; } catch { return {}; } };
  const clip = (value, max = 2048) => typeof value === "string" ? value.length > max ? value.slice(0, max - 10) + "\n[bounded]" : value : "";
  const integer = value => Number.isSafeInteger(value) && value >= 0;
  const changes = value => value && integer(value.added) && integer(value.removed) ? {added:value.added,removed:value.removed} : null;
  const shell = name => ["bash","powershell"].includes(name);
  function redact(value) {
    return (typeof value === "string" ? value : "").replace(/(\b(?:Bearer|Basic)\s+)[\w.+/=-]+/gi, "$1[redacted]")
      .replace(/((?:api[_-]?key|access[_-]?token|password|secret|authorization)["']?\s*[=:]\s*)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/((?:--api-key|--token|--password|--secret)\s+)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/\bsk-[a-z\d_-]{12,}/gi, "[redacted]");
  }
  function merge(previous, event) {
    const data = parse(event.payload);
    const ended = event.type === "tool_execution_end";
    if (previous?.ended && !ended) return previous;
    const metadata=data.result?.structuredContent, code=data.exitCode ?? metadata?.exit_code ?? data.result?.details?.exitCode;
    const exitCode=ended && shell(data.toolName || previous?.name) && Number.isInteger(code) && code >= -2147483648 && code <= 2147483647 ? code : null;
    const error=!!(data.isError || data.result?.isError) || exitCode !== null && exitCode !== 0;
    const raw=data.summary || data.result?.content?.filter(item => item.type === "text").map(item => item.text).join("\n") || "";
    const summary=clip(redact(raw));
    return {kind:"tool", id:previous?.id || `${event.run_id || event.task_id}:${data.toolCallId || event.id}`, taskID:event.task_id, runID:event.run_id,
      name:clip(data.toolName || previous?.name, 128), args:{...(previous?.args || {}), ...(data.args || {})}, ended, error, exitCode,
      changes:ended && !error ? changes(data.changes || data.result?.details?.changes) : null,
      commandTruncated:!!(data.commandTruncated || previous?.commandTruncated), outputTruncated:!!(data.outputTruncated || metadata?.truncated || data.result?.details?.truncation?.truncated || raw.length>2048 || raw.includes("[bounded]")),
      summary, version:(previous?.version || 0)+1};
  }
  const handoff = call => Object.assign(call,{handedOff:true,ended:true,error:false,summary:"",version:(call.version||0)+1});
  // Durable question events, not Inbox drafts or tool-result summaries, own the
  // audit. Keep it in the same task/Run entries as tools; an answer updates one row.
  function mergeQuestion(previous,event) {
    const q=parse(event.payload),status={question_pending:"pending",question_answered:"answered",question_cancelled:"cancelled"}[event.type];
    if(![q.id,q.project_id,q.task_id,q.run_id,q.question].every(value=>typeof value==="string"&&value.length)||q.task_id!==event.task_id||q.run_id!==event.run_id||q.status!==status)return null;
    if(previous?.projectID&&previous.projectID!==q.project_id)return null;
    if(previous&&previous.answerKind!=="pending")return previous; // settlement is immutable, including replay
    let answerKind=status==="cancelled"?"closed":"pending",answer="";
    if(status==="answered"){
      const a=q.answer;
      if(!a||typeof a!=="object"||Array.isArray(a))return null;
      if(a.cancelled===true&&a.choice_index==null&&!a.text&&!a.label)answerKind="cancelled";
      else if(integer(a.choice_index)&&typeof a.label==="string"&&a.label.trim()&&!a.text&&!a.cancelled){answerKind="choice";answer=a.label;}
      else if(a.choice_index==null&&typeof a.text==="string"&&a.text.trim()&&!a.label&&!a.cancelled){answerKind="custom";answer=a.text;}
      else return null;
    }
    return {kind:"question",id:q.id,projectID:q.project_id,question:previous?.question||clip(redact(q.question),4096),answerKind,answer:clip(redact(answer),4096),version:(previous?.version||0)+1};
  }
  const labels = {
    read:["读取文件","Read file"], write:["写入文件","Write file"], edit:["修改文件","Edit file"], bash:["运行命令","Run command"], powershell:["运行命令","Run command"],
    delegate_task:["委派子任务","Delegate task"], delegate_tasks:["安排团队分工","Plan team tasks"], team_list:["查看团队成员","List team members"],
    get_task_result:["查看子任务结果","Check task result"], task_status:["查看任务状态","Check task status"], preview_file:["请求页面预览","Request preview"],
    task_result:["查看子任务结果","Check task result"],task_history:["查找任务记录","Search task history"],skill_list:["查找技能","Find skills"],plugin_list:["查看可用插件","List plugins"],plugin_call:["执行插件工具","Run plugin tool"],context_compact:["压缩上下文","Compact context"],find:["查找文件","Find files"],grep:["搜索文件内容","Search file contents"],ls:["列出目录","List directory"],
    memory_search:["检索记忆","Search memory"], memory_save:["保存记忆","Save memory"], memory_update:["更新记忆","Update memory"], memory_forget:["移除记忆","Forget memory"],
    todo_write:["更新清单","Update checklist"], computer_screenshot:["截取屏幕","Take screenshot"], computer_action:["操作桌面","Desktop action"], skill_search:["检索技能","Search skills"], skill_read:["读取技能","Read skill"], skill_save:["保存技能","Save skill"], plugin_execute:["执行插件","Run plugin"]
  };
  labels.ask_user=["询问用户","Ask user"];
  function describe(call, english = false, status = "running") {
    const text = (zh, en) => english ? en : zh, args = call.args || {}, file = ["read","write","edit"].includes(call.name), isShell=shell(call.name), changed=["write","edit"].includes(call.name);
    const title = (labels[call.name] || ["调用工具","Run tool"])[english ? 1 : 0];
    let detail = clip(redact(args.path || args.command || args.title || args.query || args.plugin_id || args.task_id || [args.action, args.keys || args.app].filter(Boolean).join(" · ") || ""), 1024);
    if (call.name === "read" && args.offset) detail += text(` · 从第 ${args.offset} 行`, ` · from line ${args.offset}`);
    if (call.name === "read" && args.limit) detail += text(` · 最多 ${args.limit} 行`, ` · up to ${args.limit} lines`);
    let outcome = call.ended ? (call.error ? text("失败","Failed") : text("已完成","Completed")) : ["running","pending"].includes(status) ? text("进行中","Running") : text("已停止 · 结果未确认","Stopped · outcome unconfirmed");
    if(call.handedOff)outcome=text("已交接 · 等待子任务","Handed off · waiting for child tasks");
    const exitCode=Number.isInteger(call.exitCode)?call.exitCode:null;
    if(isShell && call.ended)outcome=(call.error?text("失败","Failed"):text("成功","Succeeded")) + (exitCode===null?text(" · 退出码未知"," · exit unknown"):` · exit ${exitCode}`);
    let output = "";
    // Never reproduce file bodies or diffs, even when replaying older raw events.
    if (!file && call.summary) {
      const raw = clip(redact(call.summary)).trim();
      if (!isShell && /^[\[{]/.test(raw)) {
        const result = parse(raw); output = redact(result.message || result.error || "");
      } else output = redact(raw);
    }
    if (file && call.error) outcome = text("失败 · 请检查路径、权限或运行状态","Failed · check path, permissions or run status");
    const subject=changed?(detail||text("文件未知","Unknown file")):isShell?(detail||text("命令未知","Unknown command")):"";
    const counts=changed && call.ended && !call.error ? changes(call.changes) : null;
    return {title, subject, detail, outcome, output, counts, changed, isShell, commandTruncated:isShell && (call.commandTruncated || /\[bounded\]/.test(detail)),
      outputLabel:isShell?text("输出/错误预览","Output/error preview")+(call.outputTruncated || call.summary?.length>2048 || call.summary?.includes("[bounded]")?text(" · 已截断（非完整日志）"," · truncated (not a complete log)"):text("（非完整日志）"," (not a complete log)")):"",
      path:args.path || "", error:call.error, active:!call.ended && ["running","pending"].includes(status)};
  }
  const node = (tag, cls, value) => { const el=document.createElement(tag); el.className=cls; if(value !== undefined)el.textContent=value; return el; };
  // One compact line per tool call; actual changed path/command and counts stay
  // visible while output is collapsed. Never expose file bodies or patches.
  function renderTool(container, call, options = {}) {
    container._call=call;container._options=options;
    const view=describe(call, options.english, options.status), open=!!container._open, expandable=!!(view.detail||view.output||view.isShell);
    const header=node(expandable?"button":"div","activity-heading"), mark=node("span","activity-mark",call.handedOff?"↳":view.active?"◌":call.ended?(view.error?"✕":"✓"):"–");
    header.append(mark,node("strong","",view.title));
    if(view.subject){
      const compact=view.changed?(view.subject.split(/[\\/]/).filter(Boolean).at(-1)||view.subject):view.subject;
      const subject=node("code","activity-subject"+(view.changed?" activity-path":""),compact);subject.title=view.subject;header.append(subject);
    }
    if(view.changed){
      const counts=node("span","activity-changes");
      if(view.counts)counts.append(node("span","activity-added",`+${view.counts.added}`),node("span","activity-removed",`-${view.counts.removed}`));
      else {counts.textContent="+? -?";counts.title=options.english?"Line counts unknown":"变更行数未知";}
      header.append(counts);
    }
    if(view.commandTruncated)header.append(node("span","activity-preview-note",options.english?"Command truncated":"命令已截断"));
    header.append(node("span","activity-outcome",view.outcome));
    if(expandable){
      header.type="button";header.setAttribute("aria-expanded",String(open));
      header.title=options.english?(open?"Hide details":"Show details"):(open?"收起详情":"查看详情");
      header.append(node("span","activity-chevron",open?"▾":"▸"));
      header.addEventListener("click",()=>{container._open=!container._open;options.onToggle?.(container._open);renderTool(container,container._call,container._options);});
    }
    container.replaceChildren(header);
    container.classList.toggle("is-error",view.error); container.classList.toggle("is-active",view.active); container.classList.toggle("is-open",open);
    if(!open)return;
    const body=node("div","activity-detail");
    const path=view.path && window.BotsTeamMessages?.localPath(view.path,options.root);
    if(path && options.open){const link=node("button","message-file-link",view.detail);link.type="button";link.dataset.artifactPath=path;link.addEventListener("click",()=>options.open(path));body.appendChild(link);}
    else body.textContent=view.detail;
    if(view.detail)container.appendChild(body);
    if(view.outputLabel)container.appendChild(node("div","activity-preview-note activity-output-label",view.outputLabel));
    if(view.output || view.isShell)container.appendChild(node("pre","activity-output",view.output || (options.english?"No output captured.":"未捕获到输出。")));
  }
  function renderQuestion(container,entry,options={}) {
    container._entry=entry;container._options=options;
    const en=options.english,open=!!container._open;
    const outcome=({pending:["等待你的选择","Waiting for your choice"],choice:["已回答 · 选项","Answered · option"],custom:["已回答 · 自定义","Answered · custom"],cancelled:["你已取消本项","Cancelled by you"],closed:["提问已取消","Question cancelled"]}[entry.answerKind])[en?1:0];
    const header=node("button","activity-heading");header.type="button";header.setAttribute("aria-expanded",String(open));
    header.title=en?(open?"Hide question and answer":"Show question and answer"):(open?"收起提问与回答":"查看提问与回答");
    header.append(node("span","activity-mark",entry.answerKind==="pending"?"?":entry.answerKind==="choice"||entry.answerKind==="custom"?"✓":"–"),node("strong","",en?"Ask user":"询问用户"),node("span","activity-outcome",outcome),node("span","activity-chevron",open?"▾":"▸"));
    header.addEventListener("click",()=>{container._open=!container._open;options.onToggle?.(container._open);renderQuestion(container,container._entry,container._options);});
    container.replaceChildren(header);container.classList.toggle("is-open",open);
    if(!open)return;
    container.append(node("div","activity-preview-note activity-output-label",en?"Question":"提问"),node("div","activity-detail",entry.question));
    const label=entry.answerKind==="choice"?(en?"Selected option":"所选选项"):entry.answerKind==="custom"?(en?"Custom answer":"自定义回答"):outcome;
    container.appendChild(node("div","activity-preview-note activity-output-label",label));
    if(entry.answer)container.appendChild(node("pre","activity-output",entry.answer));
  }
  // Reasoning stays one collapsed line: a short preview of its latest heading/line,
  // animated while the model is still thinking; open it to read the full text.
  function renderThinking(container, entry, options = {}) {
    container._entry=entry;container._options=options;
    const english=options.english, open=!!container._open, active=!!options.streaming, text=redact(entry.text);
    const lines=text.split("\n").map(line=>line.replace(/[*_`#>]+/g,"").trim()).filter(Boolean), preview=(lines.at(-1)||"").slice(0,120);
    const header=node("button","activity-heading activity-thinking-heading");header.type="button";header.setAttribute("aria-expanded",String(open));
    header.title=english?(open?"Hide thinking":"Show thinking"):(open?"收起思考":"展开思考");
    const mark=node("span","activity-mark",active?"◌":"✻"),label=node("strong","",active?(english?"Thinking":"思考中"):(english?"Thought":"已思考"));
    header.append(mark,label);
    if(preview&&!open)header.append(node("span","activity-thinking-preview",preview));
    header.append(node("span","activity-chevron",open?"▾":"▸"));
    header.addEventListener("click",()=>{container._open=!container._open;renderThinking(container,container._entry,container._options);});
    container.replaceChildren(header);
    container.classList.toggle("is-active",active);container.classList.toggle("is-open",open);
    if(!open)return;
    const body=node("div","activity-thinking-body message-markdown");
    if(window.BotsTeamMessages?.render)window.BotsTeamMessages.render(body,text,{english,root:options.root||""});else body.textContent=text;
    container.appendChild(body);
  }
  // Live state shown after the newest Run's entries so a quiet model never looks stuck.
  const WAITING={queued:["排队等待中","Queued"],conversation_queue:["等待前一条回复","Waiting for the previous response"],workspace_queue:["等待工作区","Waiting for workspace"],run_slot_queue:["等待空闲执行位","Waiting for a run slot"],waiting_dependency:["等待前置交付","Waiting for dependency"],waiting_approval:["等待你的授权","Waiting for your approval"]};
  WAITING.waiting_input=["等待你的选择","Waiting for your choice"];
  function liveState(run,options,status){
    if(!options.live||!["running","pending"].includes(status)||run?.status)return null;
    const phase=options.phase||"";
    if(phase==="waiting_children")return null; // the handed-off delegate row already says so
    if(WAITING[phase])return WAITING[phase][options.english?1:0];
    if(status==="pending")return WAITING.queued[options.english?1:0];
    if(run?.entries.some(entry=>entry.kind==="tool"&&!entry.ended&&!entry.handedOff))return null; // the running tool row shows it
    if(run?.entries.at(-1)?.kind==="thinking")return null; // the thinking row is live
    return options.english?"Waiting for the model":"等待模型响应";
  }
  class Projection {
    constructor(){this.clear();}
    // Event replay clears data, not the user's tool disclosure choices. Task/Run
    // identity scopes these booleans; fresh projections still start collapsed.
    clear(){this.tasks=new Map();this.expanded ||= new Map();}
    ingest(event){
      let task=this.tasks.get(event.task_id);if(!task){task={lastID:0,runs:new Map()};this.tasks.set(event.task_id,task);}
      if(event.id && event.id<=task.lastID)return false;task.lastID=event.id||task.lastID;
      const key=event.run_id||"legacy";let run=task.runs.get(key);
      if(!run){run={entries:[],calls:new Map(),version:0};task.runs.set(key,run);}
      if(event.type==="text_delta"||event.type==="thinking_delta"){
        const kind=event.type==="text_delta"?"text":"thinking";
        let last=run.entries.at(-1);if(last?.kind!==kind){last={kind,text:"",version:0};run.entries.push(last);}
        last.text+=event.payload;last.version++;run.version++;
      }else if(["tool_execution_start","tool_execution_end"].includes(event.type)){
        const data=parse(event.payload),id=`${key}:${data.toolCallId||event.id}`,previous=run.calls.get(id),call=merge(previous,event);
        if(previous){const index=run.entries.indexOf(previous);if(index>=0)run.entries[index]=call;}else run.entries.push(call);
        run.calls.set(id,call);run.version++;
      }else if(["question_pending","question_answered","question_cancelled"].includes(event.type)){
        const id=parse(event.payload).id,previous=run.entries.find(entry=>entry.kind==="question"&&entry.id===id),entry=mergeQuestion(previous,event);
        if(!entry)return false;if(entry===previous)return true;
        if(previous)run.entries[run.entries.indexOf(previous)]=entry;else run.entries.push(entry);
        run.version++;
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
      const live=liveState(run,options,status);
      const stamp=`${taskID}:${runID}:${run?.version||0}:${status}:${options.english}:${live}`;
      if(container._activityStamp===stamp)return;container._activityStamp=stamp;
      const rows=container._activityRows ||= new Map(), desired=[];
      const indicator=()=>{let row=rows.get("live");if(!row){row=node("div","activity-live");row.setAttribute("role","status");const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));row._label=node("span","activity-live-label");row.append(dots,row._label);rows.set("live",row);}row._label.textContent=`${live}…`;return row;};
      if(!run?.entries.length){rows.clear();container.replaceChildren(live?indicator():node("p","activity-empty",options.english?"No execution activity observed yet.":"尚未观察到执行活动。"));return;}
      for(const [index,entry] of run.entries.entries()){
        const key=["tool","question"].includes(entry.kind)?JSON.stringify([taskID,runID||"legacy",entry.kind,entry.id]):`${entry.kind}:${index}`;
        let row=rows.get(key);
        if(!row){row=node("div",entry.kind==="text"?"activity-assistant":entry.kind==="thinking"?"activity-row activity-thinking":entry.kind==="question"?"activity-row activity-question":"activity-row");rows.set(key,row);}
        if(entry.kind==="thinking"){const streaming=!!options.live&&status==="running"&&!run.status&&options.phase!=="waiting_children"&&index===run.entries.length-1;const version=`${entry.version}:${streaming}:${options.english}`;if(row._version!==version){renderThinking(row,entry,{...options,streaming});row._version=version;}}
        else if(entry.kind==="text"){const text=redact(entry.text);if(row.textContent!==text)row.textContent=text;}
        else if(entry.kind==="notice")row.textContent=options.english?"Session checkpoint could not be saved. History reuse is not reliable for this turn.":"会话 checkpoint 未能保存，本轮历史续用不保证可靠。";
        else if(row._version!==`${entry.version}:${status}:${options.english}`){
          const stateKey=entry.kind==="question"?JSON.stringify([taskID,runID||"legacy","question",entry.id]):JSON.stringify([taskID,runID||"legacy",entry.id]);row._open=this.expanded.get(stateKey)||false;
          const render=entry.kind==="question"?renderQuestion:renderTool;render(row,entry,{...options,status,onToggle:open=>this.expanded.set(stateKey,open)});row._version=`${entry.version}:${status}:${options.english}`;
        }
        desired.push(row);
      }
      if(live)desired.push(indicator());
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
        this.render(body,taskID,id,{...options,live:id===ids.at(-1)});
      }
      for(const [id,body]of views)if(!ids.includes(id)){body.remove();views.delete(id);}
    }
  }
  window.BotsTeamActivity=Object.freeze({Projection,merge,describe,renderTool,renderThinking,redact,handoff});
})();
