// Global native Pi setting; no browser persistence, warming timer or model call.
(function () {
  "use strict";
  const modes = ["off", "streaming", "idle"];
  class CacheWarming {
    constructor(options) { this.options=options; this.config=null; this.busy=false; this.epoch=0; this.feedback=""; }
    text(zh,en) { return this.options.language()==="en"?en:zh; }
    mount(container) { this.container=container; this.render(); }
    hide() { this.epoch++; }
    async request(options) {
      const response=await this.options.api("/api/pi/cache-warming",options), data=await response.json();
      if(!response.ok) throw new Error(response.status===409?this.text("设置已变化，请重新读取后再保存。","Settings changed. Reload before saving."):(data.error||`HTTP ${response.status}`));
      if(!modes.includes(data.cache_warming)||typeof data.revision!=="string"||!data.revision) throw new Error(this.text("未收到有效的保存状态。","No valid settings acknowledgement received."));
      return data;
    }
    async load() {
      if(this.busy)return;
      const epoch=++this.epoch; this.config=null; this.feedback=""; this.render();
      try { const data=await this.request(); if(epoch===this.epoch)this.config=data; }
      catch(error) { if(epoch===this.epoch)this.feedback=error.message; }
      if(epoch===this.epoch)this.render();
    }
    async save(mode) {
      if(this.busy||!this.config||!modes.includes(mode)||mode===this.config.cache_warming)return;
      const epoch=++this.epoch; this.busy=true; this.feedback=""; this.render();
      try {
        const data=await this.request({method:"POST",body:{cache_warming:mode,revision:this.config.revision}});
        if(data.cache_warming!==mode)throw new Error(this.text("保存回执与所选模式不符，请重新读取。","Saved mode differs from the selection. Reload settings."));
        if(epoch===this.epoch){this.config=data;this.feedback="saved";}
      } catch(error) { if(epoch===this.epoch){this.config=null;this.feedback=error.message;} }
      finally { this.busy=false; if(epoch===this.epoch)this.render(); }
    }
    render() {
      if(!this.container)return;
      const node=(tag,cls,text)=>{const el=document.createElement(tag);el.className=cls;if(text!==undefined)el.textContent=text;return el;};
      const group=node("div","grok-form-group"), title=node("strong","",this.text("Prompt 缓存保活","Prompt cache warming"));
      const choices=node("div","choice-group"); choices.setAttribute("role","group"); choices.setAttribute("aria-label",title.textContent);
      const labels=[this.text("关闭（默认）","Off (default)"),this.text("仅运行中","While running"),this.text("运行中＋空闲时","Running + idle")];
      modes.forEach((mode,i)=>{const button=node("button","choice-button",labels[i]);button.type="button";button.disabled=this.busy||!this.config;button.setAttribute("aria-pressed",String(this.config?.cache_warming===mode));button.addEventListener("click",()=>this.save(mode));choices.appendChild(button);});
      const hint=node("p","field-hint",this.text("全局设置，适用于本地及 SSH 项目的本机 Pi。开启可能产生额外付费请求、消耗额度；空闲保活最长 30 分钟，仅满足 Pi 条件时执行，不保证命中或省钱。关闭不影响普通缓存。新 Run 生效；Pi 随 Run 结束退出，不会为保活常驻。","Global setting for local Pi, including SSH projects. Enabling may send extra paid requests and consume quota. Eligible idle warming lasts up to 30 minutes; hits or savings are not guaranteed. Off preserves normal caching. New Runs only. Pi still exits when its Run ends; warming does not keep it resident."));
      const status=node("p","field-hint",this.busy?this.text("保存中…","Saving…"):this.feedback==="saved"?this.text("已保存，下次启动 Run 时生效。","Saved. Applies to newly started Runs."):this.feedback||(!this.config?this.text("正在读取…","Loading…"):"")); status.setAttribute("role","status");
      const reload=node("button","text-btn",this.text("重新读取","Reload"));reload.type="button";reload.disabled=this.busy;reload.addEventListener("click",()=>this.load());
      group.append(title,choices,hint,status,reload); this.container.replaceChildren(group);
    }
  }
  window.BotsTeamCacheWarming=CacheWarming;
})();
