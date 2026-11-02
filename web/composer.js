// Compact composer controls backed by existing model, project and permission APIs.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el=document.createElement(tag); el.className=cls||""; if(text!==undefined)el.textContent=text; return el; };
  class Composer {
    constructor(options) { this.options=options; this.kind=""; this.scope=""; this.busy=false; }
    el(id) { return document.getElementById(id); }
    text(zh,en) { return this.options.language()==="en"?en:zh; }
    init() {
      const fast=this.createFastButton();this.el("btn-composer-reasoning").after(fast);
      for(const kind of ["target","model","reasoning","permission","workspace"])this.el(`btn-composer-${kind}`).addEventListener("click",()=>this.toggle(kind));
      this.el("btn-close-composer-popover").addEventListener("click",()=>this.close());
      document.addEventListener("click",event=>{if(this.kind&&!event.composedPath().includes(this.el("composer-popover"))&&!event.target.closest?.("[data-composer-control]"))this.close(false);});
      this.el("composer-popover").addEventListener("keydown",event=>{
        if(event.key==="Escape"){event.preventDefault();event.stopPropagation();this.close();return;}
        if(!["ArrowDown","ArrowUp"].includes(event.key)||event.target.tagName==="INPUT")return;
        const buttons=Array.from(this.el("composer-popover").querySelectorAll("button:not(:disabled)")).filter(el=>!el.hidden);
        const index=buttons.indexOf(document.activeElement),delta=event.key==="ArrowDown"?1:-1;
        event.preventDefault();buttons[(index+delta+buttons.length)%buttons.length]?.focus();
      });
      window.addEventListener("resize",()=>this.positionPopover());
      new ResizeObserver(()=>this.positionPopover()).observe(this.el("bot-workspace-bar").closest(".dispatcher-island"));
      this.refresh();
    }
    createFastButton() {
      const fast=node("button","composer-chip composer-fast-chip");fast.type="button";fast.id="btn-composer-fast";fast.dataset.composerControl="";
      fast.setAttribute("aria-controls","composer-popover");fast.setAttribute("aria-expanded","false");fast.setAttribute("aria-label","GPT Fast");
      const svg=document.createElementNS("http://www.w3.org/2000/svg","svg"),path=document.createElementNS("http://www.w3.org/2000/svg","path");
      for(const [key,value]of Object.entries({viewBox:"0 0 24 24",width:"16",height:"16",fill:"none",stroke:"currentColor","stroke-width":"1.7","stroke-linecap":"round","stroke-linejoin":"round","aria-hidden":"true",focusable:"false"}))svg.setAttribute(key,value);
      path.setAttribute("d","m13 2-9 12h7l-1 8 10-12h-7l1-8Z");svg.appendChild(path);fast.appendChild(svg);
      fast.addEventListener("click",()=>this.toggle("fast"));return fast;
    }
    refreshFast(employee,model,workspaceBusy=false) {
      const tier=window.BotsTeamServiceTier,cap=tier.capability(model||{id:employee?.model_id},this.options.providers().find(p=>p.id===employee?.provider_id)?.api),button=this.el("btn-composer-fast");
      const available=cap.eligible&&cap.supported,state=!available?"unavailable":employee?.service_tier==="fast"?"fast":"default";
      const label=state==="fast"?this.text("开启 · Fast 请求","On · request Fast"):state==="unavailable"?this.text("普通 · Fast 不可用","Standard · Fast unavailable"):this.text("关闭 · 普通","Off · Standard");
      button.dataset.state=state;button.setAttribute("aria-pressed",String(state==="fast"));button.setAttribute("aria-label",`GPT Fast · ${label}`);
      button.disabled=!employee||this.busy||workspaceBusy||!!this.options.serviceTierBusy?.(employee?.id);button.title=`GPT Fast · ${label} — ${tier.stateLabel(cap,this.options.language()==="en")}${this.options.language()==="en"?". ":"。"}${tier.warning(this.options.language()==="en")}`;
    }
    employee() { return this.options.employee(); }
    positionPopover() {
      if(!this.kind)return;
      const anchor=this.el("bot-workspace-bar").closest(".dispatcher-island").getBoundingClientRect(),top=document.querySelector(".app-titlebar")?.getBoundingClientRect().bottom||0;
      this.el("composer-popover").style.maxHeight=`${Math.max(80,Math.floor(Math.min(380,anchor.top-top-16)))}px`;
    }
    refresh() {
      const project=this.options.project(),view=this.options.view(),employee=this.employee();
      const scope=`${project?.id||""}:${view.type}:${view.id||""}`;
      if(scope!==this.scope){this.close(false);this.scope=scope;}
      this.el("composer-target-label").textContent=view.type==="bot"?this.options.employeeName(employee):this.options.target()==="team"?this.text("团队协作","Team"):this.options.employeeName(employee);
      const workspaceBusy = !!this.options.workspaceBusy?.(), hasWorkspace = !!window.BotsTeamWorkspace.root(project);
      this.el("btn-composer-target").disabled=!project||view.type==="bot"||this.busy||workspaceBusy;
      this.el("composer-model-label").textContent=employee?.model_id||this.text("选择模型","Choose model");
      this.el("btn-composer-model").disabled=!employee||this.busy||workspaceBusy;
      this.el("btn-composer-model").title=employee?`${employee.provider_id||""} / ${employee.model_id||""} · ${employee.thinking_level||"off"}`:"";
      const model=employee&&this.options.model(employee),levels=model?window.BotsTeamModelCapabilities.supported(model):[];
      const available=levels.some(level=>level!=="off"),level=employee?.thinking_level||window.BotsTeamModelCapabilities.defaultThinking(model);
      this.el("composer-reasoning-label").textContent=`Reasoning · ${model?(available?window.BotsTeamModelCapabilities.label(level,this.options.language()==="en"):this.text("不支持","Unavailable")):this.text("未确认","Unconfirmed")}`;
      this.el("btn-composer-reasoning").disabled=!employee||!model||!available||this.busy||workspaceBusy;
      this.el("btn-composer-reasoning").title=this.text("当前成员的后续任务推理强度；实际以 Pi 回读为准","Reasoning for this member's next tasks; native Pi readback is authoritative");
      this.refreshFast(employee,model,workspaceBusy);
      const manager=this.options.permissions(),mode=manager?.mode()||"unknown";
      const labels={ask:this.text("每次询问","Ask"),files:this.text("允许编辑","Allow edits"),trusted:this.text("信任项目","Trusted"),custom:this.text("自定义权限","Custom"),unknown:this.text(manager?.busy?"读取权限…":"权限未载入",manager?.busy?"Loading…":"Permissions unavailable")};
      this.el("composer-permission-label").textContent=hasWorkspace?labels[mode]:this.text("无工作目录","No workspace");
      this.el("btn-composer-permission").dataset.mode=mode;
      this.el("btn-composer-permission").disabled=!hasWorkspace||workspaceBusy;
      this.el("btn-composer-permission").setAttribute("aria-busy",String(!!manager?.busy));
      const root=window.BotsTeamWorkspace.root(project)||"",leaf=root.split(/[\\/]/).filter(Boolean).at(-1),name=leaf?(window.BotsTeamWorkspace.isRemote(project)?`SSH · ${leaf}`:leaf):this.text("添加工作目录","Add workspace");
      this.el("composer-workspace-label").textContent=name;
      this.el("btn-composer-workspace").title=root||this.text("选择本地目录","Choose a local folder");
      this.el("composer-workspace-path").textContent=root;
      this.el("btn-composer-workspace").disabled=this.busy||workspaceBusy;
      this.el("btn-bot-workspace-folder").disabled=this.busy||workspaceBusy;
      if(this.kind==="permission")this.renderModes();
      this.positionPopover();
    }
    close(focus=true) {
      const previous=this.kind;this.kind="";this.el("composer-popover").hidden=true;
      for(const kind of ["target","model","reasoning","fast","permission","workspace"])this.el(`btn-composer-${kind}`).setAttribute("aria-expanded","false");
      if(focus&&previous)this.el(`btn-composer-${previous}`).focus();
    }
    toggle(kind) {
      if(this.kind===kind){this.close();return;}
      this.close(false);this.kind=kind;
      this.el("composer-popover").hidden=false;
      this.el(`btn-composer-${kind}`).setAttribute("aria-expanded","true");
      this.el("composer-popover-title").textContent={target:this.text("对话对象","Conversation"),model:this.text("选择模型","Choose model"),reasoning:this.text("推理强度 · Reasoning","Reasoning level"),permission:this.text("项目权限模式","Project permissions"),workspace:this.text("工作目录","Workspace")}[kind];
      if(kind==="fast")this.el("composer-popover-title").textContent=this.text("GPT Fast · 当前 Bot","GPT Fast · this Bot");
      if(kind==="permission")this.renderModes();
      if(kind==="workspace")this.renderWorkspaces();
      if(kind==="target")this.renderTargets();
      if(kind==="model")this.renderModels();
      if(kind==="reasoning")this.renderReasoning();
      if(kind==="fast")this.renderFast();
      this.positionPopover();
      (this.el("composer-popover-body").querySelector("input")||this.el("composer-popover")).focus();
    }
    row(title,detail,selected,action) {
      const button=node("button","composer-option"+(selected?" is-selected":""));button.type="button";
      button.setAttribute("aria-pressed",String(!!selected));button.append(node("strong","",title),node("small","",detail||""));
      button.disabled=this.busy;button.addEventListener("click",action);return button;
    }
    searchable(placeholder,render) {
      const body=this.el("composer-popover-body");body.replaceChildren();
      const input=node("input","grok-input composer-search"),list=node("div","composer-option-list");input.type="search";input.placeholder=placeholder;input.setAttribute("aria-label",placeholder);
      input.addEventListener("input",()=>render(input.value.toLowerCase().trim(),list));body.append(input,list);render("",list);return body;
    }
    renderWorkspaces() {
      const current=this.options.project();
      const body=this.searchable(this.text("搜索名称或绝对路径","Search name or absolute path"),(query,list)=>{
        list.replaceChildren();const projects=this.options.projects().filter(p=>`${p.name} ${window.BotsTeamWorkspace.root(p)}`.toLowerCase().includes(query));
        for(const project of projects)list.appendChild(this.row(project.name,window.BotsTeamWorkspace.root(project),project.id===current?.id,async()=>{if(await this.options.changeWorkspace(project.id))this.close();}));
        if(!projects.length)list.appendChild(node("p","field-hint",this.text("没有匹配的目录","No matching workspace")));
      });
      const add=node("button","composer-add-workspace",this.text("＋ 添加本地文件夹…","＋ Add local folder…"));add.type="button";
      add.addEventListener("click",()=>{this.close(false);this.options.addWorkspace();});
      const ssh=node("button","composer-add-workspace",window.BotsTeamWorkspace.isRemote(current)?this.text("SSH 连接与授权…","SSH connection & approvals…"):this.text("＋ 连接 SSH 工作区…","＋ Connect SSH workspace…"));ssh.type="button";ssh.hidden=!this.options.addRemoteWorkspace;
      ssh.addEventListener("click",()=>{this.close(false);this.options.addRemoteWorkspace?.();});
      body.append(add,ssh,node("p","composer-popover-note",this.options.view().type==="bot"?this.text("添加目录后，当前单聊会归入该项目并继续与此 Bot 对话；文件不会移动。","Adding a folder moves this chat into the project and keeps the same Bot. Files stay in place."):this.text("文件留在原目录；切换不会移动文件或停止任务。","Files stay in place. Switching does not move files or stop work.")));
    }
    renderTargets() {
      const body=this.searchable(this.text("搜索团队成员","Search team members"),(query,list)=>{
        list.replaceChildren();
        if(!query||"team 团队".includes(query))list.appendChild(this.row(this.text("团队协作 · Leader 分工","Team · Leader coordinates"),this.text("由主管决定必要的任务分工","Leader chooses the smallest useful split"),this.options.target()==="team",()=>{this.options.setTarget("team");this.close();this.refresh();}));
        for(const employee of this.options.employees().filter(e=>`${this.options.employeeName(e)} ${e.model_id}`.toLowerCase().includes(query)))list.appendChild(this.row(this.options.employeeName(employee),employee.model_id,this.options.target()===employee.id,()=>{this.options.setTarget(employee.id);this.close();this.refresh();}));
      });
      body.appendChild(node("p","composer-popover-note",this.text("选择成员直接执行；点击侧栏 Bot 可进入独立单聊。","Choose a member for direct execution; use the sidebar for a separate Bot chat.")));
    }
    renderModes() {
      const body=this.el("composer-popover-body"),manager=this.options.permissions();body.replaceChildren();
      body.appendChild(node("p","composer-scope-path",window.BotsTeamWorkspace.root(this.options.project())||""));
      if(!manager?.loaded){
        body.appendChild(node("p","field-hint",this.text(manager?.busy?"正在读取实际授权…":"无法读取授权；不会使用猜测的权限模式。",manager?.busy?"Reading saved policy…":"Policy unavailable; no assumed permission mode.")));
        const retry=node("button","text-btn",this.text("重新读取","Retry"));retry.disabled=!!manager?.busy;retry.addEventListener("click",()=>manager?.load());body.appendChild(retry);return;
      }
      for(const[mode,zh,en,zhHint,enHint]of[
        ["ask","每次询问","Ask each time","写入、命令及工具操作按需确认","Confirm writes, commands and tool operations"],
        ["files","允许项目编辑","Allow project edits","自动允许项目文件写入，终端仍需确认","Allow project file writes; shell still asks"],
        ["trusted","信任此项目","Trust this project","允许文件、终端和已接入工具；不是系统沙箱","Allow files, shell and connected tools; not an OS sandbox"]
      ]){
        const button=this.row(this.text(zh,en),this.text(zhHint,enHint),manager.mode()===mode,async()=>{if(await manager.applyMode(mode))this.close();});
        button.disabled=manager.busy;button.dataset.permissionMode=mode;body.appendChild(button);
      }
      const custom=node("button","text-btn composer-custom-permissions",this.text("自定义能力与撤销授权…","Custom capabilities & revoke…"));custom.addEventListener("click",()=>{this.close(false);this.options.openSettings("permissions");});body.append(custom,node("p","composer-popover-note",this.text("保存到当前项目及真实目录，直到撤销；提高权限仍需明确确认。","Saved for this project and canonical root until revoked. Escalation requires confirmation.")));
    }
    renderModels() {
      const employee=this.employee();if(!employee)return;
      const body=this.searchable(this.text("搜索已启用的模型","Search enabled models"),(query,list)=>{
        list.replaceChildren();
        for(const provider of this.options.providers())for(const model of provider.models||[]){
          if(!`${provider.id} ${model.id} ${model.name||""}`.toLowerCase().includes(query))continue;
          const effective=window.BotsTeamModelCapabilities.effective(model),selected=provider.id===employee.provider_id&&model.id===employee.model_id;
          const button=this.row(model.id,`${provider.id} · ${effective.contextWindow.toLocaleString()} ctx · ${effective.reasoning?this.text("推理","Reasoning"):this.text("普通","Standard")}`,selected,()=>this.saveModel(employee,provider.id,model));
          button.dataset.modelId=model.id;list.appendChild(button);
        }
        if(!list.childElementCount)list.appendChild(node("p","field-hint",this.text("没有已启用的匹配模型；请先在设置中添加。","No enabled matching model. Add models in Settings first.")));
      });
      const reasoning=node("button","text-btn",this.text("调整当前 Reasoning…","Adjust current reasoning…"));reasoning.type="button";reasoning.addEventListener("click",()=>this.toggle("reasoning"));body.prepend(reasoning);
      const settings=node("button","text-btn",this.text("设置模型参数与角色…","Model parameters & role settings…"));settings.addEventListener("click",()=>{this.close(false);this.options.openSettings("bots",employee.id);});
      body.append(settings,node("p","composer-popover-note",this.text("更改只用于此 Bot 的后续任务，不改变正在运行的任务。","Changes apply to this Bot's next tasks, not running work.")));
    }
    renderReasoning() {
      const employee=this.employee(),model=employee&&this.options.model(employee),body=this.el("composer-popover-body");body.replaceChildren();
      if(!employee||!model){body.appendChild(node("p","field-hint",this.text("先选择已配置的模型。","Select a configured model first.")));return;}
      const levels=window.BotsTeamModelCapabilities.supported(model),group=node("div","choice-group composer-reasoning-levels");group.setAttribute("role","group");group.setAttribute("aria-label","Reasoning");
      for(const level of levels){const button=node("button","choice-button",window.BotsTeamModelCapabilities.label(level,this.options.language()==="en"));button.type="button";button.dataset.reasoningLevel=level;button.setAttribute("aria-pressed",String(employee.thinking_level===level));button.disabled=this.busy;button.addEventListener("click",()=>this.saveModel(employee,employee.provider_id,model,level));group.appendChild(button);}
      body.append(group,node("p","composer-popover-note",this.text("只保存当前成员的推理档位，不改变角色指令、压缩设置或正在运行的任务。","Changes only this member's reasoning level; role instructions, compaction and running tasks stay unchanged.")));
    }
    renderFast() {
      const employee=this.employee(),body=this.el("composer-popover-body"),tier=window.BotsTeamServiceTier;body.replaceChildren();if(!employee)return;
      const model=this.options.model(employee) || {id:employee.model_id},api=this.options.providers().find(p=>p.id===employee.provider_id)?.api;
      const cap=tier.capability(model,api);
      body.appendChild(node("p","field-hint",tier.stateLabel(cap,this.options.language()==="en")));
      if(!cap.eligible) body.appendChild(node("p","composer-popover-note",this.text(`当前模型「${model.id||"未选模型"}」或协议不能请求 Fast，关闭即可使用普通请求。`,`Current model "${model.id||"No model"}" or protocol cannot request Fast. Turn it off to use standard requests.`)));
      for(const[value,zh,en]of[["default","关闭 · 普通","Off · Standard"],["fast","开启 · Fast 请求","On · request Fast"]]){
        const button=this.row(this.text(zh,en),value==="fast"?this.text("请求加速，可能额外收费","Request Fast; may cost extra"):this.text("普通请求","Standard requests"),value===(employee.service_tier==="fast"&&cap.supported?"fast":"default"),()=>this.saveTier(employee,value));
        button.disabled=this.busy||(value==="fast"&&!cap.supported);button.dataset.serviceTier=value;body.appendChild(button);
      }
      if(cap.state==="standard-only") {
        const settings=node("button","text-btn",this.text("修改服务商的 Fast 限制…","Change Provider Fast override…"));settings.type="button";
        settings.addEventListener("click",()=>{this.close(false);this.options.openSettings?.("providers");});body.appendChild(settings);
      }
      body.appendChild(node("p","composer-popover-note",tier.warning(this.options.language()==="en")));
      body.appendChild(node("p","composer-popover-note",this.text("这是此 Bot 的长期设置：保存一次，后续所有会话沿用，直到你关闭。", "This is a saved Bot preference: set it once and future conversations keep it until you turn it off.")));
    }
    async saveTier(employee,value) {
      if(this.busy||this.options.serviceTierBusy?.(employee.id))return;this.busy=true;this.refresh();
      try { await this.options.saveServiceTier(employee,value);this.close(); }
      catch(error){this.options.notice(error.message,true);}
      finally{this.busy=false;this.refresh();if(this.kind==="fast")this.renderFast();}
    }
    async saveModel(employee,provider,model,thinking) {
      if(this.busy)return;this.busy=true;this.refresh();
      this.el("composer-popover-body").querySelectorAll("button").forEach(button=>button.disabled=true);
      try{await this.options.saveModel(employee,provider,model,thinking);this.close();}
      catch(error){this.options.notice(error.message,true);}
      finally{this.busy=false;this.refresh();if(this.kind==="model")this.renderModels();if(this.kind==="reasoning")this.renderReasoning();}
    }
  }
  window.BotsTeamComposer=Composer;
})();
