// Run-bound user questions. Choosing an answer resumes the existing tool call;
// it never submits a new chat message or grants a runtime capability.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const valid=q=>q&&typeof q.id==="string"&&!!q.id&&typeof q.task_id==="string"&&!!q.task_id&&typeof q.run_id==="string"&&!!q.run_id&&typeof q.project_id==="string"&&!!q.project_id&&typeof q.question==="string"&&Array.isArray(q.options)&&q.options.length>=2&&q.options.length<=6&&q.options.every(o=>o&&typeof o.label==="string"&&(!o.description||typeof o.description==="string"));
  const runKey=(task,run)=>JSON.stringify([task,run]);
  const bounded=(set,key)=>{set.add(key);while(set.size>256)set.delete(set.values().next().value);};
  class Inbox {
    constructor(container,options){this.container=container;this.options=options;this.projectID="";this.items=new Map();this.rows=new Map();this.settled=new Set();this.endedRuns=new Set();this.scope=0;this.sequence=0;this.version=0;this.loadFailed=false;this.returns=[];}
    english(){return this.options.language()==="en";}
    syncScope(){
      const id=this.options.project()||"";if(id===this.projectID)return;
      this.projectID=id;this.scope++;this.sequence++;this.version++;this.items.clear();this.rows.clear();this.settled.clear();this.endedRuns.clear();this.loadFailed=false;this.container.replaceChildren();this.container.hidden=true;
      this.options.changed?.();
    }
    reset(){this.projectID=null;this.syncScope();this.render();}
    pending(q){return !this.settled.has(q.id)&&!this.endedRuns.has(runKey(q.task_id,q.run_id));}
    async refresh(){
      this.syncScope();const projectID=this.projectID;if(!projectID)return;
      const sequence=++this.sequence,version=this.version;
      try{
        const res=await this.options.fetch(`/api/questions?project_id=${encodeURIComponent(projectID)}`),data=await res.json();
        if(sequence!==this.sequence||projectID!==(this.options.project()||"")||version!==this.version)return;
        if(!res.ok||!Array.isArray(data)||!data.every(q=>valid(q)&&q.project_id===projectID&&q.status==="pending"))throw new Error("Question snapshot unavailable");
        this.items=new Map(data.filter(q=>this.pending(q)).map(q=>[q.id,q]));this.loadFailed=false;
        for(const [id,ref]of this.rows)if(this.items.has(id)){ref.uncertain=false;if(!ref.busy)ref.submitted=false;this.error(ref);this.busy(ref);}
        this.render();
      }catch{
        if(sequence===this.sequence&&projectID===(this.options.project()||"")&&version===this.version&&!this.loadFailed){this.loadFailed=true;this.options.notice?.(this.english()?"Could not refresh questions. Existing choices were kept.":"提问刷新失败，已保留现有选项。",true);}
      }
    }
    settle(id){this.items.delete(id);this.release(id);bounded(this.settled,id);}
    // A card leaves the screen for good. Text typed into it but not covered by an
    // answer submitted here goes back to the composer as an unsent draft.
    release(id){
      const ref=this.rows.get(id);this.rows.delete(id);
      const text=ref&&!ref.submitted?ref.input.value.trim():"";
      if(text){this.returns.push({question:ref.question,text});this.returnDrafts();}
    }
    // The composer belongs to the chat on screen: text of another chat (or a
    // composer that is locked right now) waits for a later render.
    returnDrafts(){
      if(!this.returns.length)return;
      const input=document.getElementById("chat-input-text");if(!input||input.disabled||input.readOnly)return;
      const ready=this.returns.filter(({question:q})=>q.project_id===this.projectID&&this.options.visible(q));if(!ready.length)return;
      this.returns=this.returns.filter(item=>!ready.includes(item));
      input.value=[input.value.trimEnd(),...ready.map(item=>item.text)].filter(Boolean).join("\n");
      input.dispatchEvent(new Event("input",{bubbles:true}));
    }
    event(event,replay=false){
      this.syncScope();if(!this.projectID)return;
      if(["question_pending","question_answered","question_cancelled"].includes(event.type)){
        let q;try{q=JSON.parse(event.payload);}catch{return;}
        if(!valid(q)||q.project_id!==this.projectID||q.task_id!==event.task_id||q.run_id!==event.run_id)return;
        if(event.type==="question_pending"){
          if(replay||q.status!=="pending"||!this.pending(q))return;
          this.items.set(q.id,q);
        }else this.settle(q.id);
        this.version++;this.render();
      }else if(["task_completed","task_failed","task_cancelled","task_interrupted","run_starting"].includes(event.type)){
        // Historical starts are not the current Run; stream_ready's GET restores
        // pending items. Terminal events only retire their own Run, never a retry.
        if(event.type==="run_starting"){
          if(replay||!event.run_id)return;
        }else if(event.run_id)bounded(this.endedRuns,runKey(event.task_id,event.run_id));
        for(const q of this.items.values())if(q.task_id===event.task_id&&(event.type==="run_starting"?q.run_id!==event.run_id:!event.run_id||q.run_id===event.run_id))this.settle(q.id);
        this.version++;this.render();
      }
    }
    async answer(q,answer){
      this.syncScope();const projectID=this.projectID,scope=this.scope,ref=this.rows.get(q.id);
      if(!ref||ref.busy||ref.uncertain||!this.items.has(q.id)||q.project_id!==projectID||!this.options.visible(q))return;
      ref.busy=true;ref.submitted=!answer.cancelled;ref.failed=false;ref.error.textContent="";this.busy(ref);
      try{
        const res=await this.options.fetch(`/api/questions/${encodeURIComponent(q.id)}/answer`,{method:"POST",body:{task_id:q.task_id,run_id:q.run_id,...answer}}),data=await res.json();
        if(!res.ok)throw new Error("Answer not accepted");
        if(!valid(data)||data.id!==q.id||data.task_id!==q.task_id||data.run_id!==q.run_id||data.project_id!==projectID||data.status!=="answered")throw new Error("Invalid question identity");
        if(scope!==this.scope||projectID!==(this.options.project()||""))return;
        this.version++;this.settle(q.id);this.render();window.BotsTeamNotifications?.sync()?.poll(); // withdraw the answered L1 from the inbox now
        if(this.options.visible(q))this.options.notice?.(this.english()?"Answer sent. Continuing the same task.":"回答已送出，正在继续原任务。",false);
      }catch{
        const current=this.rows.get(q.id);
        if(scope===this.scope&&projectID===(this.options.project()||"")&&current){
          current.failed=true;current.uncertain=true;this.error(current);
          // Never replay a POST. Until GET confirms this item is still pending,
          // only Refresh is enabled: a lost response may already have resumed it.
          await this.refresh();
        }
      }finally{
        ref.busy=false;const current=this.rows.get(q.id);
        if(scope===this.scope&&projectID===(this.options.project()||"")&&current){current.busy=false;if(!current.uncertain)current.submitted=false;this.busy(current);}
      }
    }
    error(ref){ref.error.textContent=!ref.failed?"":ref.uncertain?(this.english()?"Could not confirm the answer. It was not resent; refresh before trying again.":"未能确认回答是否送达，未自动重发；请刷新提问后再试。"):(this.english()?"The question is still pending. Your answer was not resent; you may try again.":"提问仍待回答，未自动重发；你可以重试。");}
    busy(ref){const blocked=ref.busy||ref.uncertain;ref.card.setAttribute("aria-busy",String(ref.busy));for(const button of ref.buttons)button.disabled=blocked;ref.refresh.disabled=ref.busy;ref.input.disabled=blocked;ref.send.disabled=blocked||!ref.input.value.trim();}
    make(q,previous){
      const en=this.english(),card=node("article","question-card"),header=node("div","question-header"),name=this.options.name(q.employee_id)||q.employee_id||"Bot";
      Object.assign(card.dataset,{requestId:q.id,taskId:q.task_id,employeeId:q.employee_id||"",ownerName:name,type:"question"});
      header.append(node("strong","",name),node("span","question-waiting",en?"Waiting for your choice":"等待你的选择"));
      const title=node("h3","question-title",q.question),choices=node("div","question-options");choices.setAttribute("role","group");choices.setAttribute("aria-label",q.question);
      const ref={card,buttons:[],busy:previous?.busy||false,uncertain:previous?.uncertain||false,submitted:previous?.submitted||false,failed:previous?.failed||false,custom:previous?.custom||false,draft:previous?.input?.value||"",question:q,language:en};
      for(const [index,option]of q.options.entries()){
        const button=node("button","question-option");button.type="button";button.append(node("strong","",option.label));if(option.description)button.append(node("span","",option.description));
        button.addEventListener("click",()=>this.answer(q,{choice_index:index}));ref.buttons.push(button);choices.appendChild(button);
      }
      const actions=node("div","question-actions"),other=node("button","grok-btn grok-btn-subtle",en?"Other answer":"其他回答"),cancel=node("button","grok-btn grok-btn-subtle",en?"Cancel this item":"取消本项"),refresh=node("button","grok-btn grok-btn-subtle",en?"Refresh":"刷新提问");
      for(const button of [other,cancel,refresh])button.type="button";ref.refresh=refresh;
      const custom=node("div","question-custom"),input=node("textarea","grok-textarea question-input"),send=node("button","grok-btn grok-btn-primary",en?"Send answer":"发送回答");send.type="button";
      input.rows=2;input.maxLength=2000;input.value=ref.draft;input.placeholder=en?"Write your answer":"输入其他回答";input.setAttribute("aria-label",en?"Other answer":"其他回答");
      ref.input=input;ref.send=send;ref.buttons.push(other,cancel,refresh,send);custom.append(input,send);custom.hidden=!ref.custom;
      other.addEventListener("click",()=>{ref.custom=!ref.custom;custom.hidden=!ref.custom;other.setAttribute("aria-expanded",String(ref.custom));if(ref.custom)input.focus();});other.setAttribute("aria-expanded",String(ref.custom));
      const submit=()=>{if(input.value.trim())this.answer(q,{text:input.value.trim()});};send.addEventListener("click",submit);input.addEventListener("input",()=>this.busy(ref));input.addEventListener("keydown",event=>{if(event.key==="Enter"&&(event.ctrlKey||event.metaKey)&&!event.isComposing){event.preventDefault();event.stopPropagation();submit();}});
      cancel.addEventListener("click",()=>this.answer(q,{cancelled:true}));refresh.addEventListener("click",()=>this.refresh());
      actions.append(other,cancel,refresh);ref.error=node("p","question-error","");ref.error.setAttribute("role","status");
      card.append(header,title,choices,actions,custom,ref.error);this.error(ref);this.busy(ref);return ref;
    }
    locate(taskID, reveal) {
      this.syncScope();
      for(const q of this.items.values()) {
        if(q.task_id!==taskID || !this.options.visible(q)) continue;
        const card=this.rows.get(q.id)?.card;
        if(!card || card.parentNode!==this.container) continue;
        if(!card.getClientRects().length) reveal?.();
        if(!card.getClientRects().length) continue;
        card.tabIndex=-1; card.scrollIntoView({block:"nearest"}); card.focus({preventScroll:true});
        return true;
      }
      return false;
    }
    render(){
      this.syncScope();this.returnDrafts();
      // Nothing pending and nothing shown: skip the scrollTop read/write (a forced layout every timeline frame).
      if(!this.items.size&&!this.rows.size&&!this.container.children.length&&this.container.hidden){this.options.changed?.();return;}
      const desired=[],active=document.activeElement,scrollTop=this.container.scrollTop;let focus=null,selection=null;
      for(const q of this.items.values()){
        if(!this.options.visible(q))continue;
        const previous=this.rows.get(q.id);let ref=previous;
        if(!ref||ref.language!==this.english()){ref=this.make(q,previous);this.rows.set(q.id,ref);}
        if(previous&&active===previous.input){focus=ref.input;selection=[active.selectionStart,active.selectionEnd,active.selectionDirection];ref.input.scrollTop=active.scrollTop;}
        else if(previous){const index=previous.buttons.indexOf(active);if(index>=0)focus=ref.buttons[index];}
        desired.push(ref.card);
      }
      for(let i=0;i<desired.length;i++)if(this.container.children[i]!==desired[i])this.container.insertBefore(desired[i],this.container.children[i]||null);
      for(const child of Array.from(this.container.children))if(!desired.includes(child))child.remove();
      for(const [id]of this.rows)if(!this.items.has(id))this.release(id);
      this.container.hidden=desired.length===0;
      if(focus&&!focus.disabled&&document.activeElement!==focus){focus.focus({preventScroll:true});if(selection)focus.setSelectionRange(...selection);}
      this.container.scrollTop=scrollTop;
      this.options.changed?.();
    }
  }
  window.BotsTeamQuestions=Object.freeze({Inbox,valid});
})();
