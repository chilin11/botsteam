// Compact composer controls backed by existing model, project and permission APIs.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el=document.createElement(tag); el.className=cls||""; if(text!==undefined)el.textContent=text; return el; };
  class Composer {
    // The "Persistent" switch only edits the draft's own /persistent prefix; refreshed with the send button.
    static persistToggle(button, state) {
      const goal = window.BotsTeamContext?.persistentGoal; if (!button || !goal) return;
      button.hidden = state.hidden; button.disabled = state.disabled;
      button.setAttribute("aria-checked", String(goal(state.input.value) !== null));
      button.title = state.text("持续执行 · 自动核对目标并继续，最多 12 轮，可能增加用量。全程自动，不请求授权。仅本条消息生效。", "Persistent · Check the goal and continue for up to 12 rounds. May use more tokens. Runs automatically without asking for approval. This message only.");
      button.setAttribute("aria-label", button.title);
      const bound = !!button._persist; button._persist = state; if (bound) return;
      let shown = 0;
      button.addEventListener("click", () => {
        const {input, notice, dismiss, focus} = button._persist, current = goal(input.value);
        input.value = current === null ? "/persistent " + input.value : current;
        input.dispatchEvent(new Event("input", {bubbles: true}));
        if (current === null) { const version = shown = notice(button.title); setTimeout(() => dismiss(version), 6000); }
        else dismiss(shown);
        focus();
      });
    }
    // A one-off action in the send menu: it takes part in the menu's keyboard order but is never the send mode.
    // Returns its refresh, to call after each menu.sync(). blocked() may read the server, so only an open menu asks.
    static sendAction(menu, item, {label, blocked, run}) {
      const text = item.querySelector("[data-label]"), refresh = () => {
        const reason = menu.menu.hidden ? "" : blocked(), focused = document.activeElement === item, copy = label(reason);
        item.removeAttribute("aria-checked"); item.disabled = !!reason; if (text.textContent !== copy) text.textContent = copy;
        if (reason && focused) menu.enabled().at(-1)?.focus();
      };
      menu.items.push(item); item.tabIndex = -1;
      for (const event of ["click", "keydown"]) menu.toggle.addEventListener(event, refresh);
      item.addEventListener("click", () => { if (menu.menu.hidden || item.disabled) return; menu.close(); run(); });
      refresh(); return refresh;
    }
    constructor(options) { this.options=options; this.kind=""; this.scope=""; this.busy=false; }
    el(id) { return document.getElementById(id); }
    text(zh,en) { return this.options.language()==="en"?en:zh; }
    init() {
      for(const kind of ["target","model","reasoning","permission","workspace"])this.el(`btn-composer-${kind}`).addEventListener("click",()=>this.toggle(kind));
      this.el("btn-close-composer-popover").addEventListener("click",()=>this.close());
      document.addEventListener("click",event=>{if(this.kind&&!event.composedPath().includes(this.el("composer-popover"))&&!event.target.closest?.("[data-composer-control]"))this.close(false);});
      this.el("composer-popover").addEventListener("keydown",event=>{
        if(event.isComposing || event.keyCode===229 || event.defaultPrevented)return;
        if(event.repeat && event.key==="Enter"){event.preventDefault();return;}
        if(event.key==="Escape"){event.preventDefault();event.stopPropagation();this.close();return;}
        if(event.ctrlKey || event.altKey || event.metaKey || event.shiftKey)return;
        const body = this.el("composer-popover-body"), search = body.querySelector(".composer-search");
        const row = event.target.closest?.(".composer-model-row");
        if (row && ["ArrowRight","ArrowLeft"].includes(event.key)) {
          const next = row.querySelector(event.key === "ArrowRight" ? ".composer-level-pick" : ".composer-option");
          if (next && !next.disabled) { event.preventDefault(); next.focus(); }
          return;
        }
        if (search && (event.target === search || event.target.closest?.(".composer-option-list"))) {
          if (!["ArrowUp","ArrowDown","Enter"].includes(event.key) || this.busy) return;
          const options = [...body.querySelectorAll(".composer-option-list .composer-option:not(:disabled)")];
          if (event.key === "Enter") {
            if (event.target !== search) return;
            event.preventDefault();
            if (search.value.trim() && options.length === 1) options[0].click();
            else options[0]?.focus();
            return;
          }
          event.preventDefault();
          const index = options.indexOf(row?.querySelector(".composer-option") || event.target);
          const next = event.key === "ArrowDown" ? options[index+1] : index < 0 ? options.at(-1) : options[index-1];
          (next || search).focus(); return;
        }
        if(!["ArrowDown","ArrowUp"].includes(event.key)||event.target.tagName==="INPUT")return;
        const buttons=Array.from(this.el("composer-popover").querySelectorAll("button:not(:disabled)")).filter(el=>!el.hidden);
        const index=buttons.indexOf(document.activeElement),delta=event.key==="ArrowDown"?1:-1;
        event.preventDefault();buttons[(index+delta+buttons.length)%buttons.length]?.focus();
      });
      window.addEventListener("resize",()=>this.positionPopover());
      new ResizeObserver(()=>this.positionPopover()).observe(this.el("attachment-drop-zone"));
      this.refresh();
    }
    employee() { const employee=this.options.employee();return this.options.conversations?.()?.modelEmployee(employee)||employee; }
    positionPopover() {
      if(!this.kind)return;
      const anchor=this.el("attachment-drop-zone").getBoundingClientRect(),top=document.querySelector(".app-titlebar")?.getBoundingClientRect().bottom||0;
      this.el("composer-popover").style.maxHeight=`${Math.max(80,Math.floor(Math.min(380,anchor.top-top-16)))}px`;
    }
    refresh() {
      const project=this.options.project(),view=this.options.view(),target=this.options.target(),employee=this.employee(),member=this.options.employee(),ready=window.BotsTeamTargets.available(member);
      const conversation=this.options.conversations?.(),scope=`${project?.id||""}:${view.type}:${view.id||""}:${conversation?.selected||""}:${conversation?.navigation||0}:${this.options.navigation?.()||0}:${employee?.id||""}:${ready}`,modelReadOnly=!!conversation?.current()?.loop_id||!!conversation?.current()?.archived;
      if(scope!==this.scope){this.close(false);this.scope=scope;}
      if(modelReadOnly && ["model","reasoning"].includes(this.kind))this.close(false);
      const workspaceBusy = !!this.options.workspaceBusy?.(), hasWorkspace = !!window.BotsTeamWorkspace.root(project), team = view.type!=="bot"&&target==="team";
      const reason = window.BotsTeamModelGate?.sync({employee:member,project:modelReadOnly||!target?null:project,english:this.options.language()==="en",team,openSettings:this.options.openSettings,needsProvider:!this.options.providers().length,rosterStatus:this.options.rosterStatus?.(),retryRoster:this.options.retryRoster,chooseTarget:view.type==="project"?()=>{if(!this.el("btn-composer-target").disabled&&this.kind!=="target")this.toggle("target");}:null});
      const loading = !target || reason === "loading", label = loading ? this.text("正在读取对话对象…","Loading conversation target…") : this.text("不可用","Unavailable");
      this.el("composer-target-label").textContent=loading ? label : (team?this.text("团队协作","Team"):this.options.employeeName(employee)||target)+(project&&!ready?` · ${label}`:"");
      this.el("btn-composer-target").disabled=!project||view.type==="bot"||this.busy||workspaceBusy;
      this.el("composer-model-label").textContent=project&&!member?label:!ready&&project?this.text("成员设置","Member settings"):employee?.model_id||this.text("选择模型","Choose model");
      this.el("btn-composer-model").disabled=!project||!member||this.busy||workspaceBusy||modelReadOnly;
      this.el("btn-composer-model").title=!member&&project?label:!ready?this.text("配置并启用成员","Configure and enable member"):employee?.model_id?`${employee.provider_id||""} / ${employee.model_id} · ${employee.thinking_level||"off"}`:this.text("选择模型","Choose model");
      const model=employee&&this.options.model(employee),levels=model?window.BotsTeamModelCapabilities.supported(model):[];
      const available=levels.some(level=>level!=="off"),level=employee?.thinking_level||window.BotsTeamModelCapabilities.defaultThinking(model);
      this.el("composer-reasoning-label").textContent=`${this.text("推理","Reasoning")} · ${model?(available?window.BotsTeamModelCapabilities.label(level,this.options.language()==="en"):this.text("不支持","Unavailable")):this.text("未确认","Unconfirmed")}`;
      this.el("btn-composer-reasoning").disabled=!ready||!model||!available||this.busy||workspaceBusy||modelReadOnly;
      this.el("btn-composer-reasoning").title=conversation?this.text("仅当前会话的后续任务推理强度，不修改全局 Bot 配置","Reasoning for this conversation's next tasks only; global Bot settings stay unchanged"):this.text("当前成员的后续任务推理强度；实际以 Pi 回读为准","Reasoning for this member's next tasks; native Pi readback is authoritative");
      const manager=this.options.permissions(),mode=manager?.mode()||"unknown";
      const labels={ask:this.text("每次询问","Ask"),files:this.text("允许编辑","Allow edits"),trusted:this.text("信任项目","Trusted"),custom:this.text("自定义权限","Custom"),unknown:this.text(manager?.busy?"读取权限…":"权限未载入",manager?.busy?"Loading…":"Permissions unavailable")};
      const missing=hasWorkspace&&!!project?.root_missing;
      this.el("composer-permission-label").textContent=missing?this.text("目录不存在","Folder missing"):hasWorkspace?labels[mode]:this.text("无工作目录","No workspace");
      this.el("btn-composer-permission").dataset.mode=mode;
      this.el("btn-composer-permission").disabled=!hasWorkspace||workspaceBusy||missing;
      this.el("btn-composer-permission").setAttribute("aria-busy",String(!!manager?.busy));
      this.el("btn-composer-permission").hidden=!hasWorkspace;
      this.el("btn-pull-request").hidden=!hasWorkspace||missing||window.BotsTeamWorkspace.isRemote(project);
      const root=window.BotsTeamWorkspace.root(project)||"",leaf=root.split(/[\\/]/).filter(Boolean).at(-1)||root,name=root?(window.BotsTeamWorkspace.isRemote(project)?`SSH · ${leaf}`:leaf):this.text("添加工作目录","Add workspace");
      const session=this.sessionWorkspace(),sessionLabel=!missing&&session?.applies()?session.composerLabel():"";
      this.el("composer-workspace-label").textContent=missing?`${name} · ${this.text("不存在","missing")}`:sessionLabel?`${name} · ${sessionLabel}`:name;
      this.el("btn-composer-workspace").classList.toggle("is-missing",missing);
      this.el("btn-composer-workspace").classList.toggle("is-isolated",!!sessionLabel);
      this.el("btn-composer-workspace").title=missing?this.text(`工作目录不存在：${root}`,`Folder not found: ${root}`):(root||this.text("选择工作目录","Choose a workspace"))+(sessionLabel?` · ${sessionLabel}`:"");
      this.el("btn-composer-workspace").disabled=this.busy||workspaceBusy;
      this.el("btn-bot-workspace-folder").disabled=this.busy||workspaceBusy;
      if(this.kind==="permission")this.renderModes();
      if(this.kind==="workspace"&&this.sessionSection&&this.sessionSection.dataset.stamp!==session?.stamp())this.renderSessionChoices();
      this.refreshSwitchChoice();
      this.positionPopover();
    }
    sessionWorkspace() { return this.options.sessionWorkspace?.()||null; }
    // 主目录 / 独立工作区（新）/ 继续原独立工作区, above the original folder list.
    renderSessionChoices() {
      const session=this.sessionWorkspace(),body=this.el("composer-popover-body");
      if(!session?.applies()||this.kind!=="workspace"){this.sessionSection?.remove();this.sessionSection=null;return;}
      const next=session.renderChoices();
      const old=this.sessionSection;if(old?.parentNode===body){body.insertBefore(next,old);old.remove();}else body.prepend(next);
      this.sessionSection=next;
    }
    close(focus=true) {
      const previous=this.kind;this.kind="";this.el("composer-popover").hidden=true;this.sessionSection=null;
      this.switchChoice=null;
      for(const kind of ["target","model","reasoning","permission","workspace"])this.el(`btn-composer-${kind}`).setAttribute("aria-expanded","false");
      if(focus&&previous)this.el(`btn-composer-${previous}`).focus();
    }
    toggle(kind) {
      if (kind === "model" && !window.BotsTeamTargets.available(this.options.employee())) { this.close(false); this.options.openSettings("bots", this.options.employee()?.id || ""); return; }
      if(this.kind===kind){this.close();return;}
      this.close(false);this.kind=kind;
      this.el("composer-popover").hidden=false;
      this.el(`btn-composer-${kind}`).setAttribute("aria-expanded","true");
      this.el("composer-popover-title").textContent={target:this.text("对话对象","Conversation"),model:this.text("选择模型","Choose model"),reasoning:this.text("推理强度","Reasoning level"),permission:this.text("项目权限模式","Project permissions"),workspace:this.text("工作目录","Workspace")}[kind];
      if(kind==="permission")this.renderModes();
      if(kind==="workspace")this.renderWorkspaces();
      if(kind==="target")this.renderTargets();
      if(kind==="model")this.renderModels();
      if(kind==="reasoning")this.renderReasoning();
      this.positionPopover();
      const body = this.el("composer-popover-body");
      (body.querySelector("input") || body.querySelector('button[aria-pressed="true"]:not(:disabled)') || this.el("composer-popover")).focus();
    }
    row(title,detail,selected,action) {
      const button=node("button","composer-option"+(selected?" is-selected":""));button.type="button";
      button.setAttribute("aria-pressed",String(!!selected));button.append(node("strong","",title),node("small","",detail||""));
      button.disabled=this.busy;button.addEventListener("click",action);return button;
    }
    searchable(placeholder,render) {
      const body=this.el("composer-popover-body");body.replaceChildren();
      const input=node("input","grok-input composer-search"),list=node("div","composer-option-list");input.type="search";input.placeholder=placeholder;input.setAttribute("aria-label",placeholder);
      input.addEventListener("input",()=>{body.scrollTop=0;render(input.value.toLowerCase().trim(),list);});body.append(input,list);render("",list);return body;
    }
    renderWorkspaces() {
      const current=this.options.project();
      const body=this.searchable(this.text("搜索名称或绝对路径","Search name or absolute path"),(query,list)=>{
        list.replaceChildren();const projects=this.options.projects().filter(p=>`${p.name} ${window.BotsTeamWorkspace.root(p)}`.toLowerCase().includes(query));
        for(const project of projects)list.appendChild(this.row(this.options.projectName?.(project)||project.name,project.root_missing?`${window.BotsTeamWorkspace.root(project)} · ${this.text("目录不存在","folder missing")}`:window.BotsTeamWorkspace.root(project),project.id===current?.id,async()=>{if(await this.options.changeWorkspace(project.id))this.close();}));
        if(!projects.length)list.appendChild(node("p","field-hint",this.text("没有匹配的目录","No matching workspace")));
      });
      const add=node("button","composer-add-workspace",this.text("＋ 添加本地文件夹…","＋ Add local folder…"));add.type="button";
      add.addEventListener("click",()=>{this.close(false);this.options.addWorkspace();});
      const ssh=node("button","composer-add-workspace",this.text("＋ 打开远程工程…","＋ Open remote project…"));ssh.type="button";ssh.hidden=!this.options.addRemoteWorkspace;
      ssh.addEventListener("click",()=>{this.close(false);this.options.addRemoteWorkspace?.();});
      this.sessionSection=null;this.renderSessionChoices();
      body.append(add,ssh,node("p","composer-popover-note",this.options.view().type==="bot"?this.text("添加目录后，当前单聊会归入该项目并继续与此 Bot 对话；文件不会移动。","Adding a folder moves this chat into the project and keeps the same Bot. Files stay in place."):this.text("文件留在原目录；切换不会移动文件或停止任务。","Files stay in place. Switching does not move files or stop work.")));
    }
    renderTargets() {
      const body=this.searchable(this.text("搜索团队成员","Search team members"),(query,list)=>{
        list.replaceChildren();
        if(this.options.teamReady()&&(!query||"team 团队 coordinator 协调员".includes(query)))list.appendChild(this.row(this.text("团队协作","Team collaboration"),this.text("协调员按需邀请成员分工","The coordinator brings in other members when needed"),this.options.target()==="team",()=>{this.options.setTarget("team");this.close();this.refresh();}));
        for(const employee of this.options.employees().filter(e=>`${this.options.employeeName(e)} ${e.model_id}`.toLowerCase().includes(query)))list.appendChild(this.row(this.options.employeeName(employee),employee.model_id,this.options.target()===employee.id,()=>{this.options.setTarget(employee.id);this.close();this.refresh();}));
        if(!list.childElementCount)list.appendChild(node("p","field-hint",this.text("没有匹配的可用成员。","No available members match.")));
      });
      body.appendChild(node("p","composer-popover-note",this.text("选择成员直接执行；点击侧栏 Bot 可进入独立单聊。","Choose a member for direct execution; use the sidebar for a separate Bot chat.")));
      const settings=node("button","text-btn",this.text("管理成员启停…","Manage member availability…")); settings.type="button"; settings.addEventListener("click",()=>{this.close(false);this.options.openSettings("bots");}); body.appendChild(settings);
    }
    renderModes() {
      const body=this.el("composer-popover-body"),manager=this.options.permissions();
      const stamp = JSON.stringify([this.scope, this.options.language(), window.BotsTeamWorkspace.root(this.options.project()), manager?.loaded, manager?.busy, manager?.mode()]);
      if (body.firstChild && this.modeManager===manager && this.modeStamp===stamp && body.firstChild===this.modeHead) return;
      this.modeManager=manager;
      this.modeStamp=stamp; body.replaceChildren();
      body.appendChild(node("p","composer-scope-path",window.BotsTeamWorkspace.root(this.options.project())||""));
      this.modeHead=body.firstChild;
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
    renderModels(queryText = "", returnTo = null) {
      const employee=this.employee();if(!employee)return;
      const caps = window.BotsTeamModelCapabilities, scope = this.scope;
      const scoped = !!this.options.conversationScoped?.();
      this.el("composer-popover-title").textContent = scoped ? this.text("选择模型 · 仅当前会话", "Choose model · This chat only") : this.text("选择模型 · Bot 默认设置", "Choose model · Bot defaults");
      const body=this.searchable(this.text("搜索模型或服务商 · ↑↓ 选择，回车确认","Model or provider · ↑↓ select, Enter confirm"),(query,list)=>{
        list.replaceChildren();
        const terms = query.split(/\s+/);
        for(const provider of this.options.providers())for(const model of provider.models||[]){
          // ACP can be a role default, never a conversation override.
          if(scoped && (provider.kind==="acp" || provider.id==="antigravity-acp"))continue;
          const label = `${provider.id} ${model.id} ${model.name||""}`.toLowerCase();
          if(!terms.every(term=>label.includes(term)))continue;
          const effective=caps.effective(model),selected=provider.id===employee.provider_id&&model.id===employee.model_id;
          const levels=caps.supported(model), level=selected && levels.includes(employee.thinking_level) ? employee.thinking_level : caps.geminiSelection(model.id,levels) ?? caps.defaultThinking(model);
          const mode=level ? caps.label(level,this.options.language()==="en") : this.text("待选择","Choose");
          const row=node("div","composer-model-row"), detail = `${provider.id} · ${effective.contextWindow.toLocaleString()} ctx`;
          const button=this.row(model.id,detail,selected,()=>{
            if (scope===this.scope) this.chooseModel(employee,provider.id,model);
          });
          button.dataset.modelId=model.id; row.appendChild(button);
          if (levels.length>1) {
            const pick=node("button","composer-level-pick",`${this.text("推理","Reasoning")} · ${mode} ›`);
            pick.type="button"; pick.disabled=this.busy;
            pick.setAttribute("aria-label",this.text(`为 ${provider.id} / ${model.id} 选择推理强度后切换`,`Choose reasoning and switch to ${provider.id} / ${model.id}`));
            pick.addEventListener("click",()=>{
              if (scope!==this.scope || this.busy || this.kind!=="model") return;
              const search=body.querySelector("input").value;
              this.chooseReasoning(employee,provider.id,model,levels,search);
            });
            row.appendChild(pick);
            if (returnTo?.provider===provider.id && returnTo.id===model.id) returnTo.focus=pick;
          } else button.lastChild.textContent += ` · ${this.text("推理","Reasoning")} ${mode}`;
          list.appendChild(row);
        }
        if(!list.childElementCount)list.appendChild(node("p","field-hint",this.text("没有已启用的匹配模型；请先在设置中添加。","No enabled matching model. Add models in Settings first.")));
      });
      if (returnTo) {
        const input=body.querySelector("input");
        if (queryText) { input.value=queryText; input.dispatchEvent(new Event("input")); }
        (returnTo.focus || input).focus();
      }
      const settings=node("button","text-btn",this.text("设置模型参数与角色…","Model parameters & role settings…"));settings.addEventListener("click",()=>{this.close(false);this.options.openSettings("bots",employee.id);});
      if(this.options.conversations?.()?.modelSelection(employee.id)){
        const inherit=node("button","text-btn",this.text("恢复 Bot 默认模型与推理强度","Use Bot default model & reasoning"));inherit.type="button";inherit.disabled=this.busy;inherit.addEventListener("click",()=>this.chooseModel(employee,"",null));body.appendChild(inherit);
      }
      body.append(settings,node("p","composer-popover-note",scoped?this.text("仅更改当前会话的后续任务；不修改全局 Bot、其他会话或正在运行的任务。","Applies only to this conversation's next tasks; global Bots, other chats and running work stay unchanged."):this.text("更改只用于此 Bot 的后续任务，不改变正在运行的任务。","Changes apply to this Bot's next tasks, not running work.")));
    }
    chooseModel(employee, provider, model, thinking) {
      if (this.kind !== "model" || this.busy || this.switchChoice) return;
      const member = this.options.employee(), dest = model || this.options.model(member), destProvider = model ? provider : member?.provider_id;
      const isPi = id => id !== "antigravity-acp" && this.options.providers().some(p => p.id === id && p.kind !== "acp");
      const changed = dest && (dest.id !== employee.model_id || destProvider !== employee.provider_id);
      if (changed && model && thinking === undefined) {
        const caps = window.BotsTeamModelCapabilities, levels = caps.supported(model);
        thinking = caps.geminiSelection?.(model.id, levels);
        if (thinking === "") return this.chooseReasoning(employee, provider, model, levels);
      }
      const offer = changed && isPi(employee.provider_id) && isPi(destProvider) && this.options.context?.()?.switchOffer(dest.contextWindow);
      if (!offer) return this.saveModel(employee, provider, model, thinking);
      const targetValid = () => {
        const current = this.options.employee();
        return current?.id === employee.id && window.BotsTeamTargets.available(current) && (model ? this.options.providers().some(p => p.id === provider && p.models?.some(m => m.id === dest.id)) : current.provider_id === destProvider && current.model_id === dest.id);
      };
      const choice = this.switchChoice = { ...offer, window: dest.contextWindow, targetValid };
      const submit = compact => {
        if (this.switchChoice !== choice || this.busy) return;
        if (!this.refreshSwitchChoice()) return;
        this.switchChoice = null;
        return this.saveModel(employee, provider, model, thinking, compact ? choice : null);
      };
      const body = this.el("composer-popover-body"), used = offer.used.toLocaleString();
      const keep = this.row(this.text("保留完整历史并切换", "Keep full history and switch"), `${destProvider} / ${dest.id}`, true, () => submit(false));
      const compact = this.row(this.text("先压缩，再切换", "Compact then switch"), this.text("用当前模型生成摘要；会消耗用量，也可能遗漏原文中的约束。", "The current model summarizes first. This uses tokens and may omit constraints from the original chat."), false, () => submit(true));
      const scope = this.options.conversationScoped?.() ? this.text("只更改当前会话的模型。", "Only this conversation’s model will change.") : this.text("更改此 Bot 的默认模型；仅压缩当前单聊。", "Changes this Bot’s default model; only this direct chat would be compacted.");
      body.replaceChildren(node("p", "composer-popover-note", this.text(`上次实测上下文：${used} tokens。`, `Last measured context: ${used} tokens. `) + scope), keep, compact);
      keep.focus();
    }
    chooseReasoning(employee, provider, model, levels, search) {
      const body = this.el("composer-popover-body"), scope = this.scope, caps = window.BotsTeamModelCapabilities;
      const note = search === undefined ? this.text("此 Gemini 模型不支持关闭推理，请选择档位后再保存。", "This Gemini model cannot turn reasoning off. Choose a level before saving.") : this.options.conversationScoped?.()
        ? this.text("选定档位后，模型与推理一起应用到当前会话的后续任务。", "Choose a level to apply the model and reasoning to future turns in this chat.")
        : this.text("选定档位后，一起更改此 Bot 的默认模型与推理强度。", "Choose a level to update this Bot’s default model and reasoning together.");
      body.replaceChildren(node("p", "composer-popover-note", `${provider} / ${model.id} · ${note}`));
      const selected = employee.provider_id===provider && employee.model_id===model.id ? employee.thinking_level : null;
      for (const level of levels) body.appendChild(this.row(caps.label(level, this.options.language() === "en"), "", level===selected, () => {
        if (this.scope !== scope || this.kind!=="model" || this.busy) return;
        const current = this.options.providers().find(p=>p.id===provider)?.models?.find(m=>m.id===model.id);
        if (search !== undefined && (!current || !caps.supported(current).includes(level))) { this.close(); return; }
        return this.chooseModel(employee, provider, current || model, level);
      }));
      const back = this.row(this.text("返回模型列表", "Back to models"), "", false, () => this.renderModels(search, {provider,id:model.id}));
      body.appendChild(back); body.children[1]?.focus();
    }
    refreshSwitchChoice() {
      const choice = this.switchChoice;
      if (!choice) return false;
      const offer = this.options.context()?.switchOffer(choice.window);
      if (choice.targetValid() && offer?.key === choice.key && offer.used === choice.used) return true;
      this.close(); // Measurement, chat, model, or idle state changed. Never submit a stale choice.
      return false;
    }
    renderReasoning() {
      const employee=this.employee(),model=employee&&this.options.model(employee),body=this.el("composer-popover-body");body.replaceChildren();
      if(!employee||!model){body.appendChild(node("p","field-hint",this.text("先选择已配置的模型。","Select a configured model first.")));return;}
      if(this.options.conversationScoped?.() && employee.provider_id==="antigravity-acp"){body.appendChild(node("p","field-hint",this.text("请在 Bot 默认设置中调整 ACP 模型。","Change ACP model settings in Bot defaults.")));return;}
      const levels=window.BotsTeamModelCapabilities.supported(model),group=node("div","choice-group composer-reasoning-levels");group.setAttribute("role","group");group.setAttribute("aria-label",this.text("推理强度","Reasoning level"));
      for(const level of levels){const button=node("button","choice-button",window.BotsTeamModelCapabilities.label(level,this.options.language()==="en"));button.type="button";button.dataset.reasoningLevel=level;button.setAttribute("aria-pressed",String(employee.thinking_level===level));button.disabled=this.busy;button.addEventListener("click",()=>this.saveModel(employee,employee.provider_id,model,level));group.appendChild(button);}
      body.append(group,node("p","composer-popover-note",this.options.conversations?.()?this.text("仅保存当前会话的推理档位；全局角色、其他会话和正在运行的任务不变。","Saves reasoning for this conversation only; global roles, other chats and running tasks stay unchanged."):this.text("只保存当前成员的推理档位，不改变角色指令、压缩设置或正在运行的任务。","Changes only this member's reasoning level; role instructions, compaction and running tasks stay unchanged.")));
    }
    async saveModel(employee,provider,model,thinking,compactChoice=null) {
      if(model && this.options.conversationScoped?.() && provider==="antigravity-acp")return;
      if(this.busy||!window.BotsTeamTargets.available(this.options.employee())||this.options.employee()?.id!==employee.id)return;const scope=this.scope,kind=this.kind;this.busy=true;this.refresh();
      this.el("composer-popover-body").querySelectorAll("button").forEach(button=>button.disabled=true);
      let compacted=false, saved=false;
      try{
        let preferred;
        if(model){
          const supported=window.BotsTeamModelCapabilities.supported(model),same=employee.provider_id===provider&&employee.model_id===model.id;
          preferred=thinking||(same&&supported.includes(employee.thinking_level)?employee.thinking_level:window.BotsTeamModelCapabilities.defaultThinking(model));
          if(!supported.includes(preferred))throw new Error(this.text("此模型不支持该推理等级。","This reasoning level is not supported by the model."));
        }
        if (compactChoice) {
          const ctx = this.options.context();
          if (ctx.switchOffer(compactChoice.window)?.key !== compactChoice.key) return;
          this.el("composer-popover-body").replaceChildren(node("p", "composer-popover-note", this.text("正在压缩；成功后才切换模型…", "Compacting; the model will switch only after success…")));
          if (!await ctx.compact("", compactChoice.key)) return;
          compacted=true;
          if (this.scope !== scope) return;
          if (ctx.switchKey() !== compactChoice.key || !compactChoice.targetValid()) {
            if (this.kind === kind) this.options.notice(this.text("上下文已压缩，但会话或模型状态已变，未切换模型。", "Context was compacted, but the chat or model changed. No model switch was sent."));
            return;
          }
        }
        if(model) await this.options.saveModel(employee,provider,model,preferred);
        else await this.options.resetModel(employee);
        saved=true;
      }catch(error){if(this.scope===scope)this.options.notice((compacted?this.text("上下文已压缩，但模型切换未确认：", "Context was compacted, but the model switch was not confirmed: "):"")+error.message,true);}
      finally {
        this.busy=false;this.refresh();
        if(this.scope===scope && this.kind===kind) {
          if(saved) this.close();
          else if(kind==="model") this.renderModels();
          else if(kind==="reasoning") this.renderReasoning();
        }
      }
    }
  }
  window.BotsTeamComposer=Composer;
})();
