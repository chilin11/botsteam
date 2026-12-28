// Read-only, Run-scoped presentation of observed assistant text and tool activity.
(function () {
  "use strict";
  const parse = value => { try { const data=JSON.parse(value);return data && typeof data==="object" && !Array.isArray(data)?data:{}; } catch { return {}; } };
  const clip = (value, max = 2048) => typeof value === "string" ? value.length > max ? value.slice(0, max - 10) + "\n[bounded]" : value : "";
  // Storage markers are not UI labels. Explain incomplete records once, inside
  // the expanded details; the collapsed command uses ordinary visual ellipsis.
  const previewText = value => value.replace(/\n?\[bounded\]/g, "…");
  const integer = value => Number.isSafeInteger(value) && value >= 0;
  const changes = value => value && integer(value.added) && integer(value.removed) ? {added:value.added,removed:value.removed} : null;
  const shell = name => ["bash","powershell"].includes(name);
  function redact(value) {
    return (typeof value === "string" ? value : "").replace(/(\b(?:Bearer|Basic)\s+)[\w.+/=-]+/gi, "$1[redacted]")
      .replace(/((?:api[_-]?key|access[_-]?token|password|secret|authorization)["']?\s*[=:]\s*)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/((?:--api-key|--token|--password|--secret)\s+)(?:"[^"]*"|'[^']*'|[^\s;&]+)/gi, "$1[redacted]")
      .replace(/\bsk-[a-z\d_-]{12,}/gi, "[redacted]");
  }
  const failureLabels = new Map([
    ["command_exit", ["命令返回非零状态", "Non-zero command exit"]],
    ["invalid_arguments", ["参数不符合工具要求", "Invalid tool arguments"]],
    ["search_options", ["文件搜索不分页，日志搜索不支持 glob 和上下文", "File searches do not page; log searches do not accept glob or context"]],
    ["invalid_offset", ["请使用上一页返回的偏移量", "Use the offset returned by the preceding page"]],
    ["revision_pair_required", ["新增记忆时省略替换信息，更新时需同时提供 ID 与版本", "Omit replacement fields on create; supply both ID and revision on edit"]],
    ["invalid_dependency", ["检查批次步骤和已完成的依赖任务", "Check batch steps and completed dependencies"]],
    ["task_scope", ["该任务不在当前会话或已完成的依赖范围内", "Task outside this chat or its completed dependencies"]],
    ["task_not_found", ["找不到任务，请核对任务 ID", "Task not found; check the task ID"]],
    ["file_unavailable", ["文件不可用，请检查路径、类型和访问范围", "File unavailable; check path, type and access scope"]],
    ["edit_mismatch", ["原文未唯一匹配，请重新读取文件", "Edit target not unique or missing; read the file again"]],
    ["log_unavailable", ["当前运行无法读取此日志", "Log unavailable in this run"]],
    ["conflict", ["内容或版本已变化，请重新读取", "Content or revision changed; read again"]],
    ["preview_unconfirmed", ["浏览器未确认预览，请先检查页面状态", "Preview unconfirmed; inspect the current page first"]],
    ["browser_offline", ["浏览器主机离线", "Browser host offline"]],
    ["permission_denied", ["权限不足或操作被拒绝", "Permission denied"]],
    ["rate_limited", ["搜索服务限流，请检查额度", "Search rate limited; check quota"]],
    ["network", ["网络连接失败", "Network connection failed"]],
    ["search_provider", ["搜索服务不可用或响应异常", "Search service unavailable or invalid response"]],
    ["search_config", ["请检查搜索服务密钥与订阅", "Check the search key and subscription"]],
    ["timeout", ["请求超时，结果未确认", "Request timed out; outcome unconfirmed"]],
    ["cancelled", ["调用已取消", "Call cancelled"]],
    ["script_error", ["脚本语法、变量或返回值类型错误", "Check script syntax, names and result types"]],
    ["script_restricted", ["脚本调用了不可用的工具", "Tool unavailable inside this script"]],
    ["script_failed", ["脚本未完成，请检查脚本及其子调用", "Script failed; check the script and its nested calls"]]
  ]);
  const memoryErrors = new Map([
    ["invalid_arguments", ["参数无效；请输入查询，或使用带版本号的记忆引用。", "Invalid arguments. Enter a query, or use a memory reference with its revision."]],
    ["invalid_cursor", ["分页游标无效；从该引用的第一页重新读取。", "Invalid page cursor. Restart at the first page of this reference."]],
    ["revision_changed", ["记忆已更新；请重新搜索，不要拼接旧分页。", "The memory changed. Search again rather than combining pages from different revisions."]],
    ["unavailable", ["该记忆引用不可用。", "This memory reference is unavailable."]],
    ["page_budget", ["记忆元数据超过单页大小限制。", "The memory metadata exceeds the page size limit."]],
    ["unclassified", ["未识别的记忆检索错误。", "Unclassified memory search error."]]
  ]);
  const itemLabels = new Map([
    ["requested",["请求","Requested"]], ["ok",["已读取","Read"]], ["partial",["已截断","Truncated"]],
    ["error",["读取失败","Failed"]], ["match",["匹配","Match"]], ["test",["相关测试","Related test"]], ["changed",["已修改","Changed"]]
  ]);
  function activityItems(data, previous) {
    if (!Array.isArray(data.toolItems)) return previous?.items || [];
    return data.toolItems.slice(0,32).filter(item => itemLabels.has(item?.status) && typeof item.path === "string" && item.path.length <= 512 && item.path === redact(item.path)
      && !/(^\/|(?:^|\/)\.\.(?:\/|$)|[:\\\x00-\x1f])/.test(item.path)).map(item => ({path:item.path, status:item.status,
        lines:typeof item.lines === "string" && /^[0-9, -]{1,256}$/.test(item.lines) ? item.lines : ""}));
  }
  function merge(previous, event) {
    const data = parse(event.payload);
    const ended = event.type === "tool_execution_end";
    if (previous?.ended && !ended) return previous;
    const metadata=data.result?.structuredContent, code=data.exitCode ?? metadata?.exit_code ?? data.result?.details?.exitCode;
    const exitCode=ended && shell(data.toolName || previous?.name) && Number.isInteger(code) && code >= -2147483648 && code <= 2147483647 ? code : null;
    const error=!!(data.isError || data.result?.isError) || exitCode !== null && exitCode !== 0;
    const memory = String(data.toolName || previous?.name || "").startsWith("memory_");
    const raw=memory ? "" : data.summary || data.result?.content?.filter(item => item.type === "text").map(item => item.text).join("\n") || "";
    const summary=clip(redact(raw));
    return {kind:"tool", id:previous?.id || `${event.run_id || event.task_id}:${data.toolCallId || event.id}`, taskID:event.task_id, runID:event.run_id,
      name:clip(data.toolName || previous?.name, 128), args:memory?{}:{...(previous?.args || {}), ...(data.args || {})}, ended, error, exitCode,
      items:memory ? [] : activityItems(data, previous), itemsClipped:!!data.itemsClipped,
      batchItems:integer(data.batchItems) && data.batchItems<=20 ? data.batchItems : null,
      batchComplete:integer(data.batchComplete) && data.batchComplete<=data.batchItems ? data.batchComplete : null,
      incomplete:ended && data.resultIncomplete===true,
      readConflict:ended && !error && ["read","read_batch"].includes(data.toolName || previous?.name) && data.readConflict===true,
      unconfirmed:ended && data.outcomeUnconfirmed === true && !error && exitCode === null,
      errorCode:ended && error && failureLabels.has(data.errorCode) ? data.errorCode : null,
      memoryErrorCode:ended && error && data.toolName === "memory_search" && memoryErrors.has(data.memoryErrorCode) ? data.memoryErrorCode : null,
      changes:ended && !error ? changes(data.changes || data.result?.details?.changes) : null,
      patchStatus:ended && (data.toolName === "apply_patch" || previous?.name === "apply_patch") && ["complete","partial","rejected","unknown"].includes(data.patchStatus) ? data.patchStatus : null,
      changedPaths:ended && ((!error && !data.outcomeUnconfirmed) || ((data.toolName === "apply_patch" || previous?.name === "apply_patch") && !data.outcomeUnconfirmed)) && Array.isArray(data.changedPaths) ? data.changedPaths.slice(0,8).filter(path=>typeof path==="string" && path.length<=512 && path===redact(path)) : [],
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
  const PROTOCOLS=["anthropic-messages","openai-responses","openai-completions","unknown"];
  const CACHE_POLICIES={provider_default:["Provider 默认","Provider default"],ephemeral_5m:["临时 5 分钟","Ephemeral 5m"],ephemeral_1h:["临时 1 小时","Ephemeral 1h"],mixed:["混合","Mixed"],unknown:["未知","Unknown"]};
  const SESSION_MODES={fresh:["新会话","Fresh"],resume:["续聊","Resume"],delegation:["委派","Delegation"],none:["无会话","None"]};
  const SESSION_REASONS={first_turn:["首次执行","First turn"],checkpoint_missing:["缺少 checkpoint","Checkpoint missing"],history_missing:["缺少历史","History missing"],uncheckpointed:["未保存 checkpoint","Uncheckpointed"],member_idle:["成员空闲","Member idle"],concurrent_assignment:["并发任务","Concurrent assignment"],previous_turn_active:["上一轮仍在执行","Previous turn active"],explicit_continuation:["明确续聊","Explicit continuation"],same_task:["同一任务","Same task"],same_conversation:["同一对话","Same conversation"],task_isolated:["任务隔离","Task isolated"]};
  SESSION_REASONS.configuration_changed=["运行配置变化","Run configuration changed"];
  SESSION_REASONS.chat_recap=["已从本聊天记录恢复上下文","Restored from this chat’s history"];
  const own=(object,key)=>Object.prototype.hasOwnProperty.call(object,key);
  const bounded=(value,max)=>value===null||integer(value)&&value<=max;
  // The turn report owns speed. Do not retain either of its optional fields
  // or allow them to suppress the existing per-call cache diagnostics.
  function observation({response_duration_ms, run_speed, ...data}) {
    const required=["call","protocol","system_sha256","tools_sha256","system_bytes","tools_bytes","gap_ms","requested_cache_policy","breakpoint_count","tokens","settled","stop_reason"],allowed=[...required,"first_stream_event_ms","cache_key_present","delivery_saved_bytes"];
    if(own(data,"delivery_saved_bytes") && (data.call!==1 || data.protocol==="unknown" || !integer(data.delivery_saved_bytes) || data.delivery_saved_bytes<1 || data.delivery_saved_bytes>33554432))return null;
    if(!required.every(key=>own(data,key))||Object.keys(data).some(key=>!allowed.includes(key))||!integer(data.call)||data.call<1||data.call>128||!PROTOCOLS.includes(data.protocol)||typeof data.requested_cache_policy!=="string"||!own(CACHE_POLICIES,data.requested_cache_policy)||typeof data.settled!=="boolean"||!["stop","length","toolUse","error","aborted","unknown"].includes(data.stop_reason)||data.settled!==["stop","length","toolUse"].includes(data.stop_reason))return null;
    if(!bounded(data.gap_ms,604800000)||data.call===1&&data.gap_ms!==null||!bounded(data.breakpoint_count,1024)||own(data,"first_stream_event_ms")&&!bounded(data.first_stream_event_ms,604800000)||own(data,"cache_key_present")&&typeof data.cache_key_present!=="boolean")return null;
    for(const prefix of ["system","tools"]){const hash=data[prefix+"_sha256"],bytes=data[prefix+"_bytes"];if(typeof hash!=="string"||hash!==""&&!/^[a-f0-9]{64}$/.test(hash)||!bounded(bytes,33554432)||(hash==="")!==(bytes===null))return null;}
    const tokens=data.tokens;if(!tokens||typeof tokens!=="object"||Array.isArray(tokens)||Object.keys(tokens).some(key=>!["input","output","cacheRead","cacheWrite"].includes(key)||!bounded(tokens[key],1000000000)||!data.settled&&tokens[key]!==null))return null;
    return {...data,tokens:{...tokens}};
  }
  function sessionContext(data) {
    const keys=["mode","reason","work_item_id","baseline","remote","prompt_bytes"];
    if(!keys.every(key=>own(data,key))||Object.keys(data).some(key=>!keys.includes(key))||typeof data.mode!=="string"||typeof data.reason!=="string"||!own(SESSION_MODES,data.mode)||!own(SESSION_REASONS,data.reason)||!["known","unknown","not_needed"].includes(data.baseline)||typeof data.remote!=="boolean"||!integer(data.prompt_bytes)||data.prompt_bytes>33554432||typeof data.work_item_id!=="string"||data.work_item_id.length>128)return null;
    // IDs and arbitrary payload text never become diagnostic labels.
    return {mode:data.mode,reason:data.reason,baseline:data.baseline,remote:data.remote,promptBytes:data.prompt_bytes};
  }
  function diagnosticLines(entry,english=false) {
    const en=english?1:0,text=(zh,en)=>english?en:zh,calls=[...entry.observations.values()].sort((a,b)=>a.call-b.call),latest=calls.at(-1),lines=[];
    if(entry.session){const s=entry.session;lines.push(text("会话：","Session: ")+SESSION_MODES[s.mode][en]+" · "+SESSION_REASONS[s.reason][en]+" · "+text("基线：","Baseline: ")+({known:["已知","Known"],unknown:["未知","Unknown"],not_needed:["不需要","Not needed"]}[s.baseline])[en]+(s.remote?text(" · 远端"," · Remote"):text(" · 本地"," · Local")));}
    const number=value=>integer(value)?String(value):"—";
    lines.push(text("已观测请求：","Observed requests: ")+calls.length+text("（最多 128）"," (up to 128)"));
    const first=entry.observations.get(1);
    if(first?.settled && first.delivery_saved_bytes)lines.push(text("首请求去重的交付正文：","First request: duplicate delivery text removed: ")+first.delivery_saved_bytes+" B");
    if(latest){
      lines.push(text("最近请求 #","Latest request #")+latest.call+" · "+latest.protocol+text(" · gap："," · gap: ")+(integer(latest.gap_ms)?latest.gap_ms+" ms":"—"));
      lines.push(text("请求缓存策略：","Requested cache policy: ")+CACHE_POLICIES[latest.requested_cache_policy][en]+text(" · 断点："," · Breakpoints: ")+number(latest.breakpoint_count));
      lines.push(text("最近缓存读取 / 写入 / 非缓存输入：","Latest cache read / write / uncached input: ")+[latest.tokens.cacheRead,latest.tokens.cacheWrite,latest.tokens.input].map(number).join(" / "));
      if(own(latest,"cache_key_present"))lines.push(text("请求已有 cache key：","Existing request cache key: ")+(latest.cache_key_present?text("有","Present"):text("无","Absent")));
      for(const key of ["system","tools"]){const known=calls.map(call=>call[key+"_sha256"]).filter(Boolean),changed=known.some(hash=>hash!==known[0]);lines.push(key+text(" 指纹："," fingerprint: ")+(changed?text("观察到变更","Change observed"):latest[key+"_sha256"]&&known.length>1?text("未观察到变更","No change observed"):"—"));}
      lines.push(text("首个 Provider 流事件延迟（非真实 TTFT）：","First provider stream event latency (not real TTFT): ")+(integer(latest.first_stream_event_ms)?latest.first_stream_event_ms+" ms":"—"));
      lines.push(latest.settled?text("请求已结束","Request settled"):text("请求未完整结算 / 出错 · 用量未知","Request incomplete / error · usage unknown"));
    }
    lines.push(text("仅请求诊断，不是账单或最终用量。未知显示为 —。","Request diagnostics only, not billing or final usage. Unknown is shown as —."));
    return lines;
  }
  function renderDiagnostic(container,entry,options={}) {
    container._entry=entry;container._options=options;
    container.classList.toggle("activity-diagnostic",true);
    const open=!!container._open,header=node("button","activity-heading");header.type="button";header.setAttribute("aria-expanded",String(open));
    const label=node("strong","",options.english?"Request observation · not billing":"请求观测·非账单");label.title=label.textContent;
    header.append(node("span","activity-mark","ⓘ"),label,node("span","activity-outcome",`${entry.observations.size} / 128`),node("span","activity-chevron",open?"▾":"▸"));
    header.addEventListener("click",()=>{container._open=!container._open;options.onToggle?.(container._open);renderDiagnostic(container,container._entry,container._options);});
    container.replaceChildren(header);container.classList.toggle("is-open",open);
    if(open)for(const line of diagnosticLines(entry,options.english))container.appendChild(node("div","activity-detail notice",line));
  }
  const labels = {
    read:["读取","Read"], write:["写入","Write"], edit:["修改","Edit"], bash:["命令","Bash"], powershell:["命令","PowerShell"],
    delegate_task:["委派子任务","Delegate task"], delegate_tasks:["安排团队分工","Plan team tasks"], team_list:["查看团队成员","List team members"],
    get_task_result:["查看子任务结果","Check task result"], task_status:["查看任务状态","Check task status"], preview_file:["请求页面预览","Request preview"],
    task_result:["查看子任务结果","Check task result"],task_history:["查找任务记录","Search task history"],skill_list:["查找技能","Find skills"],plugin_list:["查看可用插件","List plugins"],plugin_call:["执行插件工具","Run plugin tool"],context_compact:["压缩上下文","Compact context"],find:["查找","Find"],grep:["搜索","Grep"],ls:["目录","Ls"],
    memory_search:["检索记忆","Search memory"], memory_list:["浏览记忆目录","List memory"], memory_save:["保存记忆","Save memory"], memory_update:["更新记忆","Update memory"], memory_forget:["移除记忆","Forget memory"],
    todo_write:["更新清单","Update checklist"], computer_screenshot:["截取屏幕","Take screenshot"], computer_action:["操作桌面","Desktop action"], skill_search:["检索技能","Search skills"], skill_read:["读取技能","Read skill"], skill_save:["保存技能","Save skill"], plugin_execute:["执行插件","Run plugin"]
  };
  labels.ask_user=["询问用户","Ask user"]; labels.web_search=["网页搜索","Web search"]; labels.web_fetch=["读取网页","Read web page"]; labels.headless_browser=["无界面浏览器","Headless browser"];
  labels.read_batch=["批量读取","Batch read"]; labels.code_context=["代码上下文","Code context"]; labels.git_inspect=["Git 状态","Git inspect"]; labels.apply_patch=["多文件补丁","Apply patch"]; labels.test_impact=["测试影响","Test impact"]; labels.code_query=["代码查询","Code query"]; labels.repo_map=["仓库地图","Repo map"];
  // Pi codemode: one script; its nested tool calls appear as their own rows.
  labels.codemode=["脚本批量调用","Scripted tool batch"];
  // The built-in Browser drives this chat's right-panel Chromium page.
  labels.Browser=["操作浏览器","Browser"]; labels.BrowserPreview=["浏览器打开文件","Browser preview"];
  const browserTools=["Browser","BrowserPreview"];
  // Origin + path only: query strings and fragments may carry tokens.
  const pageAddress=value=>{try{const u=new URL(value);return /^https?:$/.test(u.protocol)?u.origin+u.pathname:u.protocol;}catch{return "";}};
  function describe(call, english = false, status = "running") {
    const text = (zh, en) => english ? en : zh, args = call.args || {}, file = ["read","write","edit"].includes(call.name), isShell=shell(call.name), changed=["write","edit","apply_patch"].includes(call.name);
    const first=(...values)=>values.find(value=>typeof value==="string"&&value.trim())||"";
    const title = labels[call.name]?.[english?1:0] || clip(redact(call.name),128) || text("调用工具","Tool");
    const path=clip(redact(first(args.path,args.file_path,args.filePath)),1024), command=clip(redact(first(args.command,args.cmd)),1024);
    const search=["grep","find"].includes(call.name), query=clip(redact(first(args.query,args.pattern,args.glob)),1024);
    const isPath=file||["ls","preview_file","BrowserPreview","code_context"].includes(call.name)||search&&!query&&!!path;
    let detail=clip(redact(first(path,command,args.operation,args.title,query,args.plugin_id,args.tool,args.task_id,[args.action,args.keys||args.app].filter(value=>typeof value==="string").join(" · "))),1024);
    if(search)detail=[query,path,args.glob!==query?clip(redact(args.glob),256):""].filter(Boolean).join(" · ");
    if(call.name==="git_inspect")detail=clip(redact(args.include),128);
    const items=call.items || [];
    if(items.length) {
      const count=call.batchItems || items.length;
      const prefix=call.name==="read_batch" ? text(`${count} 项`,`${count} ${count===1?"item":"items"}`) : detail;
      detail=[prefix,items[0].path+(items[0].lines ? `:${items[0].lines}` : "")].filter(Boolean).join(" · ");
    } else if(call.name==="read_batch") detail=call.batchItems ? text(`${call.batchItems} 项`,`${call.batchItems} items`) : text("未记录文件明细","File details not recorded");
    if(call.name==="Browser"&&typeof args.url==="string")detail=[detail,clip(redact(pageAddress(args.url)),512)].filter(Boolean).join(" · ");
    if (call.name === "read" && args.offset !== undefined && /^(0|[1-9]\d*)$/.test(String(args.offset))) detail += text(` · 从第 ${args.offset} 行`, ` · from line ${args.offset}`);
    if (call.name === "read" && args.limit !== undefined && /^(0|[1-9]\d*)$/.test(String(args.limit))) detail += text(` · 最多 ${args.limit} 行`, ` · up to ${args.limit} lines`);
    let outcome = call.ended ? (call.error ? text("失败","Failed") : text("已完成","Completed")) : ["running","pending"].includes(status) ? text("进行中","Running") : text("已停止 · 结果未确认","Stopped · outcome unconfirmed");
    if(call.handedOff)outcome=text("已交接 · 等待子任务","Handed off · waiting for child tasks");
    const exitCode=Number.isInteger(call.exitCode)?call.exitCode:null;
    if(isShell && call.ended)outcome=(call.error?text("失败","Failed"):text("成功","Succeeded")) + (exitCode===null?"":` · exit ${exitCode}`);
    if(call.unconfirmed)outcome=text("结果未确认","Outcome unconfirmed");
    if(call.incomplete && !call.error && !call.unconfirmed)outcome=text("结果不完整","Incomplete");
    if(call.ended && !call.error && !call.unconfirmed && call.batchItems && integer(call.batchComplete))outcome=text(`${call.batchComplete}/${call.batchItems} 完整`,`${call.batchComplete}/${call.batchItems} complete`);
    if(call.readConflict&&!call.incomplete&&!call.unconfirmed)outcome=text("队友负责中","Teammate's file");
    if(call.name==="apply_patch" && call.ended && call.patchStatus){
      const patchLabels={complete:["已完成","Completed"],partial:["部分应用","Partially applied"],rejected:["已拒绝","Rejected"],unknown:["结果未知","Status unknown"]};
      if(patchLabels[call.patchStatus])outcome=patchLabels[call.patchStatus][english?1:0];
    }
    let output = "";
    // Never reproduce file bodies or diffs, even when replaying older raw events.
    if (!file && !["read_batch","apply_patch","git_inspect","code_context","code_query","test_impact"].includes(call.name) && call.summary) {
      const raw = clip(redact(call.summary)).trim();
      if (!isShell && /^[\[{]/.test(raw)) {
        const result = parse(raw); output = redact(result.message || result.error || "");
      } else output = redact(raw);
    }
    if (call.name === "memory_search" && call.error && memoryErrors.has(call.memoryErrorCode)) output = memoryErrors.get(call.memoryErrorCode)[english ? 1 : 0];
    if (call.error && failureLabels.has(call.errorCode)) {
      const reason = failureLabels.get(call.errorCode)[english ? 1 : 0];
      outcome = reason + (isShell && exitCode !== null ? ` · exit ${exitCode}` : "");
      if (!isShell && !output) output = reason;
    } else if (file && call.error) outcome = text("失败 · 请检查路径、权限或运行状态","Failed · check path, permissions or run status");
    const commandTruncated=isShell && !!(call.commandTruncated || command.includes("[bounded]"));
    const outputTruncated=!!(call.outputTruncated || call.summary?.length>2048 || call.summary?.includes("[bounded]"));
    const subject=file?(path||text("文件未知","Unknown file")):isShell?(command||text("命令未知","Unknown command")):search?(query||path||text("目标未知","Unknown target")):detail;
    const counts=changed && call.ended && !call.error ? changes(call.changes) : null;
    const missing=commandTruncated&&outputTruncated?text("命令和输出","command and output"):commandTruncated?text("命令","command"):text("输出","output");
    return {title, subject:isShell?previewText(subject):subject, detail:isShell?previewText(detail):detail, outcome, output:isShell?previewText(output):output, counts, changed, isShell, isPath, quietOutcome:!call.incomplete&&!call.readConflict&&!call.unconfirmed&&!isShell&&!call.handedOff&&!call.error&&(call.ended||["running","pending"].includes(status)), commandTruncated, outputTruncated,
      outputLabel:isShell?text("输出","Output"):text("结果","Result"),
      previewNote:isShell&&(commandTruncated||outputTruncated)?text(`此记录仅保留了部分${missing}。`,`Only part of the ${missing} is available in this record.`):"",
      path, error:call.error, active:!call.ended && ["running","pending"].includes(status)};
  }
  const node = (tag, cls, value) => { const el=document.createElement(tag); el.className=cls; if(value !== undefined)el.textContent=value; return el; };
  // Keep opened historical tool/reasoning content attached during live or
  // terminal updates. Handlers close over the live row, never the draft DOM.
  function commitRow(container, next) {
    next.className = container.className;
    if (window.BotsTeamChatScroll) window.BotsTeamChatScroll.updateReadingNode(container, next);
    else container.replaceChildren(...next.children);
  }
  // Open changed files in the usual editor. Recorded turn diffs are available
  // from the turn and delivery summaries, not as a second action for this path.
  const changedFilePaths = (call, view, options) => view.changed && call.ended && (!view.error || call.name==="apply_patch") && !call.unconfirmed && !call.handedOff && options.openWrittenFile && window.BotsTeamTurnChanges?.receiptPath
    ? [...new Set((call.changedPaths?.length ? call.changedPaths : [view.path]).map(raw=>window.BotsTeamTurnChanges.receiptPath(raw,options.root)).filter(Boolean))] : [];
  // Shortcuts only offer a click; nothing navigates automatically.
  function toolActions(call,view,options,files){
    const kit=window.BotsTeamPreviewKit, en=options.english, buttons=[];
    const make=(label,title,onClick,data)=>{const b=node("button","activity-action",label);b.type="button";b.title=title;Object.assign(b.dataset,data);b.addEventListener("click",event=>{event.stopPropagation();onClick();});buttons.push(b);};
    // Reveal only: the page is already this chat's Browser page, so it is shown
    // as-is (also while the Bot is still driving it) and never re-navigated.
    const reveal=browserTools.includes(call.name)&&!!options.revealBrowser&&!call.unconfirmed&&!call.handedOff;
    if(reveal)make(en?"View in Browser panel":"在右侧浏览器查看",en?"Show this chat's Browser page in the right panel":"在右侧栏显示本对话的浏览器页面",()=>options.revealBrowser(),{browserReveal:"1"});
    if(!call.ended||view.error||call.unconfirmed||call.handedOff)return wrapActions(buttons);
    for (const path of files) make(path, (en?"Open file · ":"打开文件 · ")+path, ()=>options.openWrittenFile(path), {artifactPath:path});
    const path=view.path&&window.BotsTeamMessages?.localPath(view.path,options.root);
    const kind=path?kit?.previewKind(path):"";
    if(kit&&path&&options.open&&(call.name==="preview_file"||call.name==="BrowserPreview"&&!reveal||view.changed&&kind)){
      const label=kind==="markdown"?(en?"Preview Markdown":"预览 Markdown"):(en?"Open preview":"打开预览");
      make(label,path,()=>options.open(path),{previewPath:path});
    }
    if(kit&&view.isShell&&options.openUrl&&call.summary){
      for(const url of kit.localUrls(redact(call.summary)))make((en?"Open ":"打开 ")+kit.portLabel(url),url,()=>options.openUrl(url),{previewUrl:url});
    }
    return wrapActions(buttons);
  }
  function wrapActions(buttons){
    if(!buttons.length)return null;
    const row=node("div","activity-actions");row.append(...buttons);return row;
  }
  // The action and real target stay visible in one compact row. Full identifying
  // arguments are available on hover/expand; file bodies and patches stay private.
  function renderTool(container, call, options = {}) {
    container._call=call;container._options=options;
    container.classList.add("activity-tool");
    const next=node("div",container.className),view=describe(call, options.english, options.status), open=!!container._open, expandable=!!(view.detail||view.output||view.isShell);
    window.BotsTeamCommandJobs?.adjust(view,call,options.english); // a background job receipt is never shown as success
    const header=node(expandable?"button":"div","activity-heading"), mark=node("span","activity-mark",call.handedOff?"↳":view.active?"◌":call.unconfirmed?"–":call.ended?(view.error?"✕":call.incomplete?"!":"✓"):"–");
    mark.title=view.outcome;mark.setAttribute("aria-label",view.outcome);
    const title=node("strong","",view.title);title.title=view.title;header.append(mark,title);
    if(view.subject){
      const flat=view.subject.replace(/\s+/g," ").trim(), compact=!view.isShell&&flat.length>220?(view.isPath?flat.slice(0,64)+"…"+flat.slice(-155):flat.slice(0,219)+"…"):flat;
      const subject=node("code","activity-subject"+(view.isPath?" activity-path":""),compact);subject.title=view.subject;header.append(subject);
    }
    if(view.changed){
      const counts=node("span","activity-changes");
      if(view.counts)counts.append(node("span","activity-added",`+${view.counts.added}`),node("span","activity-removed",`-${view.counts.removed}`));
      else {counts.textContent="+? -?";counts.title=options.english?"Line counts unknown":"变更行数未知";}
      header.append(counts);
    }
    const outcome=node("span","activity-outcome"+(view.quietOutcome?" activity-outcome-quiet":""),view.outcome);outcome.title=view.outcome;header.append(outcome);
    if(expandable){
      header.type="button";header.setAttribute("aria-expanded",String(open));
      header.title=options.english?(open?"Hide details":"Show details"):(open?"收起详情":"查看详情");
      header.append(node("span","activity-chevron",open?"▾":"▸"));
      header.addEventListener("click",()=>{container._open=!container._open;options.onToggle?.(container._open);renderTool(container,container._call,container._options);});
    }
    next.appendChild(header);
    container.classList.toggle("is-error",view.error); container.classList.toggle("is-active",view.active); container.classList.toggle("is-open",open);
    const files=changedFilePaths(call,view,options), actions=toolActions(call,view,options,files);
    if(actions)next.appendChild(actions);
    window.BotsTeamCommandJobs?.decorate(next,call,options,()=>{if(container._call===call)renderTool(container,call,container._options);},()=>container.isConnected!==false);
    if(!open){
      if(container._liveUnsub){container._liveUnsub();container._liveUnsub=null;}
      commitRow(container,next);return;
    }
    const en=options.english, args=call.args||{}, parameters=node("dl","activity-parameters");
    const field=(zh,label,value,linkPath="")=>{
      if(value===undefined||value===null||value==="")return;
      const name=node("dt","",en?label:zh), body=node("dd","activity-parameter-value");
      const path=linkPath&&window.BotsTeamMessages?.localPath(linkPath,options.root);
      const alreadyLinked = linkPath && files.includes(window.BotsTeamTurnChanges?.receiptPath(linkPath,options.root));
      if(path&&options.open&&!alreadyLinked){const link=node("button","message-file-link",value);link.type="button";link.dataset.artifactPath=path;link.addEventListener("click",()=>options.open(path));body.appendChild(link);}
      else body.appendChild(node("code","",value));
      parameters.append(name,body);
    };
    if(["grep","find"].includes(call.name)){
      field("搜索条件","Pattern",clip(redact(args.query||args.pattern||args.glob||""),1024));
      field("目录","Folder",view.path);
      if(args.glob&&args.glob!==(args.query||args.pattern))field("文件匹配","Glob",clip(redact(args.glob),256));
    }else if(call.items?.length){
      if(args.operation)field("操作","Operation",clip(redact(args.operation),64));
      for(const item of call.items){
        const labels=itemLabels.get(item.status);
        field(labels[0],labels[1],item.path+(item.lines?` · L${item.lines}`:""),item.status==="error"||item.status==="requested"?"":item.path);
      }
    }else field(view.isShell?"命令":view.path?"路径":"参数",view.isShell?"Command":view.path?"Path":"Parameters",view.path||view.detail,view.path);
    if(call.readConflict)field("协作提示","Teamwork",en?"When this was read, another Bot was editing or assigned to at least one of these files. The Bot was told not to edit it.":"读取时，其中至少一个文件正由其他 Bot 修改或负责，已提醒当前 Bot 不要改动。");
    if(call.itemsClipped)field("提示","Note",en?"Only some items were recorded.":"仅保留了部分明细。");
    if(call.name==="read"){
      const range=["offset","limit"].filter(key=>args[key]!==undefined&&/^(0|[1-9]\d*)$/.test(String(args[key]))).map(key=>`${key} ${args[key]}`).join(" · ");
      field("请求范围","Requested range",range);
    }
    if(parameters.children.length)next.appendChild(parameters);
    const result=node("section","activity-result");
    if(view.output||view.isShell){
      result.appendChild(node("div","activity-preview-note activity-output-label",view.outputLabel));
      const pre=node("pre","activity-output",container._liveText||view.output||(en?"No output captured.":"未捕获到输出。"));
      result.appendChild(pre);container._livePre=pre; // re-renders replace the node; live callbacks always write the current one
      if(view.isShell && view.active && call.id && (options.taskID || call.taskID) && window.BotsTeamHistoryGap?.CommandOutputLive){
        if(!container._liveUnsub){
          const hub=new window.BotsTeamHistoryGap.CommandOutputLive();
          container._liveUnsub=hub.subscribe(options.taskID||call.taskID,call.id,{
            onSnapshot:snap=>{container._liveText=snap?.output||"";if(container._livePre)container._livePre.textContent=container._liveText||(en?"Waiting for output…":"等待命令输出…");},
            onDelta:delta=>{container._liveText=(container._liveText||"")+delta;if(container._livePre)container._livePre.textContent=container._liveText;},
            onDone:()=>{container._liveUnsub=null;}
          });
        }
      } else if(container._liveUnsub){container._liveUnsub();container._liveUnsub=null;}
    }
    if(view.previewNote)result.appendChild(node("p","activity-preview-note activity-preview-limit",view.previewNote));
    if(result.children.length)next.appendChild(result);
    commitRow(container,next);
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
  // The bar module resolves titles and offers feedback; without it, only honest counts.
  function renderMemory(container, entry, options = {}) {
    if (window.BotsTeamMemoryBar) return window.BotsTeamMemoryBar.render(container, entry, options);
    container.replaceChildren(node("strong", "", `${options.english ? "Memory provided this turn (not adoption)" : "本轮已提供记忆（不代表采用）"} · ${entry.items.length}`));
  }
  // Reasoning stays collapsed, with a short preview below the status heading.
  // Animate while the model is thinking; open it to read the full text.
  // Live tail: while streaming, the visible text only advances in whole 24-character
  // chunks (or to a line end) and the projection coalesces renders to one per 100 ms.
  // Settling renders the complete text once (Markdown), so nothing is lost.
  const THINKING_CHUNK=24, THINKING_THROTTLE_MS=100;
  function thinkingVisible(text,shown=0){
    if(!(shown>=0)||shown>text.length)shown=0;
    let next=shown+Math.floor((text.length-shown)/THINKING_CHUNK)*THINKING_CHUNK;
    const lineEnd=text.lastIndexOf("\n")+1;if(lineEnd>next)next=lineEnd;
    return next;
  }
  // Settled: the last line (first 120 chars). Streaming: the newest line's tail once it
  // has a full chunk; until then the previous complete line stays.
  function thinkingPreview(text,streaming){
    const clean=line=>line.replace(/[*_`#>]+/g,"").trim();
    if(!streaming)return(text.split("\n").map(clean).filter(Boolean).at(-1)||"").slice(0,120);
    const lines=text.split("\n"),partial=clean(lines.pop()||""),line=partial.length>=THINKING_CHUNK?partial:(lines.map(clean).filter(Boolean).at(-1)||"");
    return line.length>120?`…${line.slice(-119)}`:line;
  }
  // Length of the leading completed blocks (ending at a blank line outside a code fence).
  function completedBlocks(text){
    let at=text.lastIndexOf("\n\n");
    while(at>=0){if(((text.slice(0,at).match(/^ {0,3}(?:```|~~~)/gm)||[]).length%2)===0)return at+2;at=at>0?text.lastIndexOf("\n\n",at-1):-1;}
    return 0;
  }
  function renderMarkdown(target,text,options){if(window.BotsTeamMessages?.render)window.BotsTeamMessages.render(target,text,{english:options.english,root:options.root||""});else target.textContent=text;}
  // In-place streaming update: collapsed swaps only the preview text; expanded appends
  // completed blocks and keeps the unfinished tail as plain text (no re-render of earlier blocks).
  function updateLiveThinking(live,text){
    if(!live.open){const preview=thinkingPreview(text,true);if(live.preview.textContent!==preview)live.preview.textContent=preview;live.preview.hidden=!preview;return;}
    if(!text.startsWith(live.renderedText)){live.blocks.replaceChildren();live.renderedText="";}
    const rest=text.slice(live.renderedText.length),cut=completedBlocks(rest);
    if(cut>0){const block=node("div","activity-thinking-block");renderMarkdown(block,rest.slice(0,cut),live.options);live.blocks.appendChild(block);live.renderedText+=rest.slice(0,cut);}
    const tail=text.slice(live.renderedText.length);if(live.tail.textContent!==tail)live.tail.textContent=tail;
  }
  function scheduleThinking(row,entry,options){
    row._thinkingNext={entry,options};
    if(!options.streaming||!row._thinkingAt){flushThinking(row);return;}
    if(row._thinkingTimer)return;
    const wait=row._thinkingAt+THINKING_THROTTLE_MS-Date.now();
    if(wait<=0){flushThinking(row);return;}
    row._thinkingTimer=setTimeout(()=>{row._thinkingTimer=null;flushThinking(row);},wait);
  }
  function flushThinking(row){
    clearTimeout(row._thinkingTimer);row._thinkingTimer=null;
    const pending=row._thinkingNext;if(!pending)return;
    // A hidden window pauses live refreshes and catches up once visible again.
    if(pending.options.streaming&&typeof document!=="undefined"&&document.hidden&&document.addEventListener){
      if(!row._thinkingWaiting){row._thinkingWaiting=true;const resume=()=>{if(document.hidden)return;document.removeEventListener("visibilitychange",resume);row._thinkingWaiting=false;flushThinking(row);};document.addEventListener("visibilitychange",resume);}
      return;
    }
    row._thinkingNext=null;row._thinkingAt=Date.now();
    renderThinking(row,pending.entry,pending.options);
  }
  function renderThinking(container, entry, options = {}) {
    container._entry=entry;container._options=options;
    const english=options.english, open=!!container._open, active=!!options.streaming, full=redact(entry.text);
    let text=full;
    // Chunked reveal is for the collapsed tail preview; an opened body shows every received character.
    if(active&&!open){container._shown=thinkingVisible(full,container._shown||0);text=full.slice(0,container._shown);}else container._shown=0;
    const live=container._live;
    if(active&&live&&live.open===open&&live.english===english&&Array.prototype.includes.call(container.children,live.header)){live.options=options;updateLiveThinking(live,text);return;}
    container._live=null;
    const next=node("div",container.className), preview=thinkingPreview(text,active);
    const header=node("button","activity-heading activity-thinking-heading");header.type="button";header.setAttribute("aria-expanded",String(open));
    header.title=english?(open?"Hide thinking":"Show thinking"):(open?"收起思考":"展开思考");
    const mark=node("span","activity-mark",active?"◌":"✻"),label=node("strong","",active?(english?"Thinking":"思考中"):(english?"Thought":"已思考"));
    header.append(mark,label);
    const previewNode=node("span","activity-thinking-preview",preview);
    if(!open&&(preview||active)){previewNode.hidden=!preview;header.append(previewNode);}
    header.append(node("span","activity-chevron",open?"▾":"▸"));
    header.addEventListener("click",()=>{container._open=!container._open;renderThinking(container,container._entry,container._options);});
    next.appendChild(header);
    container.classList.toggle("is-active",active);container.classList.toggle("is-open",open);
    if(active){
      // Live structure is owned directly so later updates touch only the tail.
      const state={open,english,options,header,preview:previewNode,renderedText:""};
      if(open){const body=node("div","activity-thinking-body message-markdown");state.blocks=node("div","activity-thinking-blocks");state.tail=node("div","activity-thinking-tail");body.append(state.blocks,state.tail);next.appendChild(body);}
      if(container._liveUnsub&&!open){container._liveUnsub();container._liveUnsub=null;}
      container.replaceChildren(...next.children);container._live=state;
      if(open)updateLiveThinking(state,text);
      return;
    }
    if(!open){
      if(container._liveUnsub){container._liveUnsub();container._liveUnsub=null;}
      commitRow(container,next);return;
    }
    const body=node("div","activity-thinking-body message-markdown");
    renderMarkdown(body,text,options);
    next.appendChild(body);commitRow(container,next);
  }
  // Live state shown after the newest Run's entries so a quiet model never looks stuck.
  const WAITING={queued:["排队等待中","Queued"],conversation_queue:["等待前一条回复","Waiting for the previous response"],workspace_queue:["等待工作区","Waiting for workspace"],run_slot_queue:["等待空闲执行位","Waiting for a run slot"],waiting_dependency:["等待前置交付","Waiting for dependency"],waiting_approval:["等待你的授权","Waiting for your approval"]};
  WAITING.waiting_quota_reset=["等待额度重置后继续","Waiting for quota reset"];WAITING.waiting_input=["等待你的选择","Waiting for your choice"];WAITING.saving_attachments=["正在把附件保存到工程","Saving attachments to the project"];WAITING.compacting=["正在压缩上下文，完成后自动继续","Compacting context; continues automatically"];
  function liveState(run,options,status){
    if(!options.live||!["running","pending"].includes(status)||run?.status)return null;
    const phase=options.phase||"";
    if(phase==="waiting_children")return null; // the handed-off delegate row already says so
    if(WAITING[phase])return WAITING[phase][options.english?1:0];
    if(status==="pending")return WAITING.queued[options.english?1:0];
    if(run?.entries.some(entry=>entry.kind==="tool"&&!entry.ended&&!entry.handedOff))return null; // the running tool row shows it
    if(run?.lastStream==="thinking")return null; // the thinking row is live
    return options.english?"Waiting for the model":"等待模型响应";
  }
  // Every path that drops rows wholesale unregisters their memory bars (no later render needed).
  const releaseRows=rows=>{for(const row of rows?.values()||[])window.BotsTeamMemoryBar?.unmount?.(row);},releaseTask=container=>{for(const body of container?._runViews?.values()||[])releaseRows(body._activityRows);};
  class Projection {
    constructor(){this.clear();}
    // Event replay clears data, not the user's tool disclosure choices. Task/Run
    // identity scopes these booleans; fresh projections still start collapsed.
    clear(){this.tasks=new Map();this.expanded ||= new Map();this.memoryViews=new Map();this.epoch=(this.epoch||0)+1;}
    // Turn-level memory for a reply card: every Run of the task, memoized by versions.
    memory(taskID){
      const entries=[...(this.tasks.get(taskID)?.runs.values()||[])].flatMap(run=>run.entries.filter(entry=>entry.kind==="memory"));
      if(!entries.length||!window.BotsTeamMemoryBar)return null;
      const key=entries.map(entry=>entry.version).join("."),cached=this.memoryViews.get(taskID);
      if(cached?.key===key)return cached.entry;
      const entry=window.BotsTeamMemoryBar.merge(entries);this.memoryViews.set(taskID,{key,entry});return entry;
    }
    ingest(event){
      let task=this.tasks.get(event.task_id);if(!task){task={lastID:0,runs:new Map()};this.tasks.set(event.task_id,task);}
      if(event.id && event.id<=task.lastID)return false;task.lastID=event.id||task.lastID;
      if(event.type==="team_plan") {
        // Dispatch records may omit run_id. Like the main transcript, use the
        // owning Run at dispatch time, never an invented, empty legacy Run.
        const owner=[...task.runs.values()].at(-1);if(owner&&!owner.messageOpen)owner.textBreak=true;
        return true;
      }
      const key=event.run_id||"legacy";let run=task.runs.get(key);
      if(!run){run={entries:[],calls:new Map(),version:0};task.runs.set(key,run);}
      if(["assistant_message_start","assistant_message_end"].includes(event.type)){
        const data=parse(event.payload);if(!integer(data.index)||data.index<1)return false;
        if(event.type==="assistant_message_start"){if(run.messageIndex!==data.index)run.textBreak=true;run.messageOpen=true;}
        else {run.messageOpen=false;run.textBreak=true;}
        run.messageIndex=data.index;return true;
      }
      if(!run.messageOpen&&(["tool_execution_start","tool_execution_end","question_pending","question_answered","question_cancelled"].includes(event.type)||event.type.startsWith("permission_")||event.type==="task_phase"&&parse(event.payload).phase==="waiting_children"))run.textBreak=true;
      // Some visible boundaries (approval or speech continuing an earlier paragraph) have no new tool-list row.
      if(event.type === "permission_pending") {
        // Pending approvals do not identify a single call; preserve all in-flight rows.
        for(const call of run.calls.values())if(!call.ended)call.approval=true;
        run.version++;
      }
      if(event.type.startsWith("permission_") && event.type!=="permission_allowed_policy" || ["text_delta","thinking_delta"].includes(event.type) && event.payload) run.explorationEpoch=(run.explorationEpoch||0)+1;
      if(["model_observation","session_context"].includes(event.type)){
        if(!event.run_id)return false;
        const data=event.type==="model_observation"?observation(parse(event.payload)):sessionContext(parse(event.payload));if(!data)return false;
        let entry=run.entries.find(entry=>entry.kind==="diagnostic");
        if(!entry){entry={kind:"diagnostic",id:"diagnostic",observations:new Map(),session:null,version:0};run.entries.push(entry);}
        if(event.type==="model_observation"){if(entry.observations.has(data.call))return true;entry.observations.set(data.call,data);}
        else {if(entry.session)return true;entry.session=data;}
        entry.version++;run.version++;return true;
      }
      if (["memory_recalled", "memory_recorded", "memory_forgotten", "memory_boundary"].includes(event.type)) {
        // One bar per Run: handbook, references, new and archived records (IDs and revisions only).
        const bar = window.BotsTeamMemoryBar, existing = run.entries.find(item => item.kind === "memory");
        const entry = existing || bar?.create();
        if (!entry || !bar.collect(entry, event.type, event.payload)) return false;
        if (!existing) run.entries.push(entry);
        run.version++; return true;
      }
      if(event.type==="text_delta"||event.type==="thinking_delta"){
        if(!event.payload)return true; // an empty delta is not a spoken message
        const kind=event.type==="text_delta"?"text":"thinking";run.lastStream=kind;
        let last=kind==="text"&&!run.textBreak?run.speech:run.entries.at(-1);
        if(last?.kind!==kind||kind==="text"&&run.textBreak){last={kind,text:"",time:event.created_at,continuation:kind==="text"&&run.entries.some(entry=>entry.kind==="text"),version:0};run.entries.push(last);}
        if(kind==="text"){run.speech=last;run.textBreak=false;}
        last.text+=event.payload;last.version++;run.version++;
      }else if(["tool_execution_start","tool_execution_end"].includes(event.type)){
        run.lastStream="tool";
        const data=parse(event.payload),id=`${key}:${data.toolCallId||event.id}`,previous=run.calls.get(id),call=merge(previous,event);
        call.approval=previous?.approval;
        call.explorationEpoch=previous?.explorationEpoch ?? (run.explorationEpoch||0);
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
      const live=liveState(run,options,status),memoryEpoch=window.BotsTeamMemoryBar?.epoch?.()||0,empty=!run?.entries.some(entry=>entry.kind!=="diagnostic"||options.showDiagnostics); // clear/empty/memory reset invalidates render cache
      const stamp=`${this.epoch}:${taskID}:${runID}:${run?.version||0}:${empty}:${status}:${options.phase}:${options.english}:${options.version}:${options.continued}:${!!options.showDiagnostics}:${live}:${memoryEpoch}`;
      if(container._activityStamp===stamp)return;container._activityStamp=stamp;
      const rows=container._activityRows ||= new Map(), desired=[];
      container._failedCalls=[];
      const indicator=()=>{let row=rows.get("live");if(!row){row=node("div","activity-live");row.setAttribute("role","status");const dots=node("span","response-dots");dots.setAttribute("aria-hidden","true");for(let i=0;i<3;i++)dots.appendChild(node("i",""));row._label=node("span","activity-live-label");row.append(dots,row._label);rows.set("live",row);}row._label.textContent=`${live}…`;return row;};
      if(empty){releaseRows(rows);rows.clear();container.replaceChildren(live?indicator():node("p","activity-empty",options.english?"No execution activity observed yet.":"尚未观察到执行活动。"));return;}
      for(const [index,entry] of run.entries.entries()){
        if(entry.kind==="diagnostic"&&!options.showDiagnostics)continue;
        const key=JSON.stringify([taskID,runID||"legacy",entry.kind,["tool","question","diagnostic"].includes(entry.kind)?entry.id:index]);
        let row=rows.get(key);
        if(!row){row=node("div",entry.kind==="text"?"activity-assistant":entry.kind==="thinking"?"activity-row activity-thinking":entry.kind==="question"?"activity-row activity-question":"activity-row");rows.set(key,row);}
        const rowVersion=`${entry.version}:${entry.kind==="tool"&&!entry.ended?status:""}:${options.english}:${entry.kind==="memory"?memoryEpoch:""}`;
        if(entry.kind==="thinking"){const streaming=!!options.live&&status==="running"&&!run.status&&options.phase!=="waiting_children"&&run.lastStream==="thinking"&&entry===run.entries.filter(item=>item.kind==="thinking").at(-1);const version=`${entry.version}:${streaming}:${options.english}`;if(row._version!==version){scheduleThinking(row,entry,{...options,streaming});row._version=version;}}
        else if(entry.kind==="text"){
          const text=redact(entry.text),version=`${entry.version}:${options.english}:${options.version}:${options.continued}`;
          if(row._version!==version){
            const speech=[{id:`text:${index}`,text,time:entry.time,continuation:entry.continuation||options.continued}];
            if(window.BotsTeamMessageProjection?.renderSpeech)window.BotsTeamMessageProjection.renderSpeech(row,speech,options);
            else if(window.BotsTeamMessages?.render)window.BotsTeamMessages.render(row,text,options);else row.textContent=text;
            row._version=version;
          }
        }
        else if(entry.kind==="notice")row.textContent=options.english?"Session checkpoint could not be saved. History reuse is not reliable for this turn.":"会话 checkpoint 未能保存，本轮历史续用不保证可靠。";
        else if(row._version!==rowVersion || entry.kind==="tool" && row._call!==entry){
          const stateKey=entry.kind==="question"?JSON.stringify([taskID,runID||"legacy","question",entry.id]):JSON.stringify([taskID,runID||"legacy",entry.id]);row._open=this.expanded.get(stateKey)||false;
          const render=entry.kind==="memory"?renderMemory:entry.kind==="diagnostic"?renderDiagnostic:entry.kind==="question"?renderQuestion:renderTool;render(row,entry,{...options,status,taskID,onToggle:open=>this.expanded.set(stateKey,open)});row._version=rowVersion;
        }
        if(entry.kind==="tool" && entry.ended && entry.error)container._failedCalls.push(row);
        desired.push(row);
      }
      if(live)desired.push(indicator());
      const keep=new Set(desired);
      const context={taskID,runID:runID||"legacy",english:options.english,status,phase:options.phase,rows};
      if(options.history?.reconcile)options.history.reconcile(container,desired,context);
      else if(window.BotsTeamMemberHistory)window.BotsTeamMemberHistory.reconcileExploration(container,desired,context);
      else {
        for(let i=0;i<desired.length;i++)if(container.children[i]!==desired[i])container.insertBefore(desired[i],container.children[i]||null);
        for(const child of Array.from(container.children))if(!keep.has(child))child.remove();
      }
      for(const [key,row]of rows)if(!keep.has(row)){rows.delete(key);window.BotsTeamMemoryBar?.unmount?.(row);}
    }
    renderTask(container,taskID,options={}){
      const runs=this.tasks.get(taskID)?.runs;
      const populated=runs?[...runs].filter(([,run])=>run.entries.length).map(([id])=>id):[];
      const ids=populated.length?populated:[runs?.size?[...runs.keys()].at(-1):"legacy"];
      if(container._taskID!==taskID){releaseTask(container);container.replaceChildren();container._runViews=new Map();container._taskID=taskID;}
      const views=container._runViews;
      for(const id of ids){
        let body=views.get(id);
        if(!body){body=node("section","member-run-trace");body.dataset.runId=id;views.set(id,body);container.appendChild(body);}
        this.render(body,taskID,id,{...options,continued:ids.indexOf(id)>0,live:id===ids.at(-1)});
      }
      for(const [id,body]of views)if(!ids.includes(id)){releaseRows(body._activityRows);body.remove();views.delete(id);}
    }
    renderConversation(container,tasks,options={}){
      const views=container._turnViews ||= new Map(),desired=[];
      for(const task of tasks){
        let view=views.get(task.id);
        if(!view){const el=node("section","member-chat-turn"),request=node("div","member-chat-request message-markdown"),body=node("div","member-chat-trace");el.dataset.taskId=task.id;el.append(request,body);view={el,request,body};views.set(task.id,view);}
        const text=task.description||task.title||"",stamp=JSON.stringify([text,options.english,options.version]);
        if(view.stamp!==stamp){if(window.BotsTeamMessages?.render)window.BotsTeamMessages.render(view.request,text,options);else view.request.textContent=text;view.stamp=stamp;}
        this.renderTask(view.body,task.id,{...options,status:["cleanup_unknown","waiting_cleanup"].includes(task.phase)?"interrupted":task.status,phase:task.phase});
        desired.push(view.el);
      }
      for(let i=0;i<desired.length;i++)if(container.children[i]!==desired[i])container.insertBefore(desired[i],container.children[i]||null);
      for(const [id,view]of views)if(!tasks.some(task=>task.id===id)){releaseTask(view.body);view.el.remove();views.delete(id);}
    }
  }
  window.BotsTeamActivity=Object.freeze({Projection,merge,describe,renderTool,renderThinking,redact,handoff,diagnosticLines,thinkingVisible,thinkingPreview,completedBlocks,scheduleThinking,THINKING_CHUNK,THINKING_THROTTLE_MS});
})();
