// Approval cards above the composer: polling, countdown, one decision per request and the
// link to approvals waiting in other chats. Single-use leases: the server alone expires or
// grants a request, and an unconfirmed decision is read again, never resent.
(function () {
  "use strict";
  // Pause before a single key counts again: a second quick press never decides an unread card.
  const KEY_PAUSE_MS = 600;
  const modalOpen = () => !!document.querySelector?.("dialog[open], .grok-modal-overlay.active");
  class Approvals {
    // options: api(url, init), language(), translate(key), project(), tasks(), task(id), inView(task),
    // employees(), employeeName(employee), rail(), questionInbox(), questionDialog(),
    // permissionsManager(), scheduleTimeline()
    constructor(options) {
      this.o = options;
      this.cards = new Map(); this.resolving = new Set(); this.snapshot = []; this.sequence = 0; this.ticker = null;
      this.capabilities = new Map(); // task_id -> label of its pending permission, shown in that member's team-block row
      this.clock = window.BotsTeamPrompts ? new window.BotsTeamPrompts.ClockSkew() : null;
      this.heldKey = ""; this.pausedAt = -Infinity;
      // Release tracking only; decisions listen on the cards. macOS drops the keyup of a key
      // released while ⌘ is down, and a blurred window gets none, so both count as released.
      document.addEventListener?.("keyup", event => { if (event.key === "Meta" || (event.code || event.key) === this.heldKey) this.heldKey = ""; }, true);
      window.addEventListener?.("blur", () => { this.heldKey = ""; });
    }

    // Project switch: forget the old project's requests and drop any read still in flight.
    reset() { this.cards.clear(); this.snapshot = []; this.sequence++; }

    async poll() {
      if (!this.o.project()) return;
      const projectID = this.o.project().id, sequence = ++this.sequence;
      try {
        const sent = Date.now(), res = await this.o.api(`/api/permissions?project_id=${encodeURIComponent(projectID)}`), received = Date.now();
        this.clock?.sample(res.headers?.get?.("Date"), sent, received); // expires_at is server time
        const reqs = await res.json();
        if (res.ok && sequence === this.sequence && projectID === this.o.project()?.id) this.render(reqs, true);
      } catch (e) {}
    }

    capabilityLabel(capability) {
      const labels={file_read:["读取文件","Read files"],file_write:["写入项目文件","Write project files"],shell:["运行终端命令","Run a shell command"],sudo:["SSH sudo 提权（root）","SSH sudo elevation (root)"],plugin_execute:["执行插件","Run a plugin"],network:["访问网络","Access network"],browser_read:["读取浏览器","Observe browser"],browser_control:["操作浏览器","Control browser"],computer_observe:["观察桌面","Observe desktop"],computer_control:["操作桌面","Control desktop"]};
      labels.mcp_execute=["连接 / 调用 MCP","Connect / call MCP"];
      labels.browser_observe=["观察浏览器","Observe browser"];
      return (labels[capability] || ["使用扩展能力","Use an extended capability"])[this.o.language()==="en"?1:0];
    }

    // Approvals waiting in other chats: one link that navigates there, never a decision here.
    renderElsewhere() {
      const banner=document.getElementById("approval-banner"),P=window.BotsTeamPrompts;if(!banner||!P)return;
      const snapshot=this.o.rail()?.snapshot(),others=this.o.project()?P.otherApprovals({requests:this.snapshot,projectID:this.o.project().id,shown:new Set(this.cards.keys()),task:id=>this.o.task(id),inView:task=>this.o.inView(task),rows:snapshot?.known?snapshot.rows:[],selected:r=>!!this.o.rail()?.current(r)}):{count:0,target:null};
      let link=banner.querySelector(".approval-elsewhere");
      if(!link){link=document.createElement("button");link.type="button";link.className="approval-elsewhere";link.addEventListener("click",()=>{const target=link._target;if(target&&this.o.rail())this.o.rail().open(target);});banner.appendChild(link);}
      link._target=others.target;link.hidden=!others.count;
      if(others.count){const label=P.otherApprovalsLabel(others.count,this.o.language()==="en");if(link.textContent!==label)link.textContent=label;link.disabled=!others.target||!this.o.rail();}
      banner.classList.toggle("active",this.cards.size>0||others.count>0);
      banner.classList.toggle("is-elsewhere-only",!this.cards.size&&others.count>0);
    }

    inScope(req) { return req.project_id===this.o.project()?.id&&this.o.tasks().some(task=>task.id===req.task_id&&this.o.inView(task)); }
    focused(ref) { return !!ref&&ref.card.contains(document.activeElement); }
    // Nobody took the focus a removed card left behind.
    unclaimed() { const active=document.activeElement;return !modalOpen()&&(!active||active===document.body); }

    // Y / N press the card's own enabled button, so every lock, the expiry check and the single
    // write path still decide. Only the card holding the focus listens; there is no page-level key.
    key(event, ref) {
      const action=window.BotsTeamPrompts.approvalKey(event);if(!action)return;
      if(this.cards.get(ref.request.id)!==ref||!this.inScope(ref.request)||!this.focused(ref)||modalOpen()||document.visibilityState==="hidden"||document.hasFocus?.()===false)return;
      event.preventDefault();event.stopPropagation(); // Esc must not also close a drawer
      if(action==="leave"){this.focusComposer();return;}
      const button=ref.buttons[ref.choices.indexOf(action==="allow")],now=Date.now(),since=now-this.pausedAt,wait=!!this.heldKey||(since>=0&&since<KEY_PAUSE_MS);
      this.heldKey=event.code||event.key;
      // Presses on a locked button restart the pause, so mashing never decides at the moment it unlocks.
      if(!button||button.disabled){this.pausedAt=now;return;}
      if(wait)return;
      this.pausedAt=now;button.click();
    }
    focusComposer() {
      const input=document.getElementById("chat-input-text");input?.focus({preventScroll:true});
      if(document.activeElement!==input)document.getElementById("chat-timeline")?.focus({preventScroll:true});
    }
    // The card that held the focus is gone: back to the composer, unless that would pop up a touch keyboard.
    returnFocus() { if(this.unclaimed()&&!window.matchMedia?.("(hover: none)").matches)this.focusComposer(); }
    // A decision made on a focused card continues on the next undecided one, after a fresh key press.
    advance(ids) {
      const next=ids.map(id=>this.cards.get(id)).find(ref=>ref&&!this.resolving.has(ref.request.id)&&!ref.uncertain);
      if(!next){this.returnFocus();return;}
      if(!this.unclaimed())return;
      this.pausedAt=Date.now();next.card.scrollIntoView?.({block:"nearest"});next.card.focus({preventScroll:true});
    }

    // Title row: how to reach a card from the keyboard (hidden on touch, and while a card has the focus).
    renderHint(banner, english) {
      const row=banner.querySelector(".approval-title-box");if(!row)return;
      let hint=row.querySelector(".approval-locate-hint");
      if(!hint){hint=document.createElement("span");hint.className="approval-locate-hint";row.appendChild(hint);}
      const keys=(window.BotsTeamLocalize?.shortcut||(text=>text))("⌘⇧K"),label=`${keys.startsWith("⌘")?keys:keys.replace("⇧","Shift+")} ${english?"to locate":"定位"}`;
      if(hint.textContent!==label)hint.textContent=label;
    }

    // Countdown from the server's expires_at. At zero only the allow buttons lock and the
    // list is read again; the server alone expires a request (never approved or faked here).
    tick() {
      const P=window.BotsTeamPrompts,english=this.o.language()==="en";let refresh=false;
      if(!this.cards.size||!P){if(this.ticker){clearInterval(this.ticker);this.ticker=null;}return;}
      for(const [id,ref]of this.cards){
        const {expired}=P.paintCountdown(ref,ref.request,{offset:this.clock?.offset()||0,english}),busy=this.resolving.has(id)||!!ref.uncertain;
        // Disabling a focused button would drop the focus; its card keeps it.
        if(ref.choices.some((choice,index)=>ref.buttons[index]===document.activeElement&&(busy||(choice!==false&&expired))))ref.card.focus({preventScroll:true});
        ref.choices.forEach((choice,index)=>{ref.buttons[index].disabled=busy||(choice!==false&&expired);});
        ref.card.setAttribute("aria-busy",String(this.resolving.has(id)));
        if(expired&&!ref.expiryChecked){ref.expiryChecked=true;refresh=true;}
      }
      if(refresh)this.poll();
      if(!this.ticker&&typeof setInterval==="function")this.ticker=setInterval(()=>this.tick(),1000);
    }

    // From a team row: bring this member's approval card into view without deciding it.
    locate(taskID) {
      const ref=[...this.cards.values()].find(item=>item.request?.task_id===taskID);if(!ref)return false;
      ref.card.scrollIntoView?.({block:"nearest"});ref.card.focus?.({preventScroll:true});
      ref.card.classList.add("is-located");clearTimeout(ref.locateTimer);ref.locateTimer=setTimeout(()=>ref.card.classList.remove("is-located"),1800);
      return true;
    }

    render(reqs = this.snapshot, fresh = false) {
      this.snapshot = Array.isArray(reqs) ? reqs : [];
      this.o.questionInbox()?.render();
      const banner=document.getElementById("approval-banner"),inbox=document.getElementById("approval-inbox"),hadCards=this.cards.size>0,english=this.o.language()==="en";
      const pending=this.snapshot.filter(req=>req.status==="pending" && this.inScope(req)),keep=new Set(pending.map(req=>req.id));let stranded=false;
      for(const [id,ref]of this.cards)if(!keep.has(id)){stranded||=this.focused(ref);clearTimeout(ref.locateTimer);ref.card.remove();this.cards.delete(id);}
      const capabilities=new Map(pending.filter(req=>req.task_id).map(req=>[req.task_id,this.capabilityLabel(req.capability)]));
      if([...capabilities].join("\n")!==[...this.capabilities].join("\n")){this.capabilities=capabilities;this.o.scheduleTimeline();}
      // Remote projects execute as the SSH account on that host, not this computer's account.
      const tip=banner.querySelector(".approval-tip");
      if(tip)tip.textContent=window.BotsTeamWorkspace?.isRemote(this.o.project())?(english?"Runs as your SSH account on the remote host, not inside a sandbox.":"操作以远端主机上的 SSH 账号执行，不在沙箱中。"):this.o.translate("approvalTip");
      this.renderHint(banner,english);
      for(const req of pending){
        let ref=this.cards.get(req.id);
        if(!ref){
          ref=window.BotsTeamPrompts.createApproval(req,choice=>{
            if(req.project_id!==this.o.project()?.id || this.resolving.has(req.id) || ref.uncertain)return;
            if(choice!==false&&window.BotsTeamPrompts.secondsLeft(ref.request,this.clock?.offset()||0)===0)return;
            if(choice==="project"&&!confirm(this.o.language()==="en"?`Allow ${this.capabilityLabel(req.capability)} for this project until revoked? Shell/plugins run as your OS account, not in a sandbox.`:`持续允许此项目${this.capabilityLabel(req.capability)}，直到撤销？终端/插件使用你的系统账号执行，并非沙箱。`))return;
            this.resolve(req.id,choice!==false,typeof choice==="string"?choice:"once",req.project_id);
          });
          const created=ref;ref.card.addEventListener("keydown",event=>this.key(event,created));
          inbox.appendChild(ref.card);this.cards.set(req.id,ref);
        }
        ref.request=req;
        // A fresh read that still lists the request settles an unconfirmed decision: choose again.
        if(fresh&&ref.uncertain&&!this.resolving.has(req.id)){ref.uncertain=false;ref.error.textContent=english?"Still waiting for approval. Nothing was resent; you can choose again.":"仍在等待授权，未自动重发，可以重新选择。";}
        const employee=this.o.employees().find(member=>member.id===req.employee_id),task=this.o.task(req.task_id);
        window.BotsTeamPrompts.describeApproval(ref,req,{capability:this.capabilityLabel(req.capability),name:employee?this.o.employeeName(employee):req.employee_id,taskTitle:task?.title,root:window.BotsTeamWorkspace.root(this.o.project()),english});
      }
      this.renderElsewhere();
      this.tick();
      // Questions dock beside approvals (non-modal) so an approval stays one click away.
      if(hadCards!==this.cards.size>0)this.o.questionDialog()?.refresh();
      // Expired or decided elsewhere: never slide to another card the user did not choose.
      if(stranded)this.returnFocus();
    }

    async resolve(id, allow, scope = "once", projectID = this.o.project()?.id) {
      if(this.resolving.has(id)||projectID!==this.o.project()?.id)return;
      const english=this.o.language()==="en";let reread=false;
      this.resolving.add(id);const ref=this.cards.get(id);if(ref){ref.error.textContent="";if(this.focused(ref))ref.card.focus({preventScroll:true});for(const button of ref.buttons)button.disabled=true;ref.card.setAttribute("aria-busy","true");}
      try {
        const response=await this.o.api(`/api/permissions/${encodeURIComponent(id)}/resolve`,{method:"POST",body:{allow,scope}});
        if(!response.ok){const data=await response.json().then(value=>value||{},()=>({}));const error=new Error(data.error||`HTTP ${response.status}`);error.status=response.status;throw error;}
        if(projectID!==this.o.project()?.id)return;
        const follow=this.focused(ref),ids=[...this.cards.keys()],at=ids.indexOf(id); // the user may have moved on while waiting
        this.sequence++;this.snapshot=this.snapshot.filter(req=>req.id!==id);ref?.card.remove();this.cards.delete(id);this.render();
        if(follow)this.advance([...ids.slice(at+1),...ids.slice(0,at)]);
        if(allow&&scope==="project")await this.o.permissionsManager()?.refreshSaved();
        await this.poll();window.BotsTeamNotifications?.sync()?.poll(); // the handled L1 leaves the inbox now, not on the next 5 s round
      } catch(error){
        if(projectID===this.o.project()?.id&&ref){
          // 409 (expired, already decided or not allowed) or an unknown outcome: read the
          // list again and keep the decision locked until it confirms; never resend it.
          const conflict=error.status===409,unknown=!error.status||error.status>=500;
          reread=conflict||unknown;if(reread)ref.uncertain=true;
          ref.error.textContent=conflict?(english?"This request expired or was already handled. Nothing was resent; checking again…":"此授权已过期或已被处理，未自动重发；正在重新读取…"):unknown?(english?"Could not confirm the decision. Nothing was resent; checking again before you retry.":"未能确认授权结果，未自动重发；正在重新读取，确认后再试。"):error.message;
        }
      }
      finally{
        this.resolving.delete(id);
        if(projectID===this.o.project()?.id&&this.cards.get(id)===ref)this.tick();
        if(reread&&projectID===this.o.project()?.id)await this.poll();
      }
    }
  }
  window.BotsTeamApprovals = Approvals;
})();
