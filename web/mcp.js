// Explicit MCP settings: global servers (all projects) with per-project on/off,
// plus project servers. Credentials stay in private server storage, never localStorage.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const copy=value=>JSON.parse(JSON.stringify(value));
  const empty=()=>({revision:0,servers:[],signed_in:[]});
  const runSelection=data=>{
    const ids=value=>Array.isArray(value)?value.filter(id=>typeof id==="string"&&id).slice(0,256):[];
    const skipped=(Array.isArray(data?.skipped)?data.skipped:[]).filter(item=>item&&typeof item.id==="string"&&item.id).slice(0,256).map(item=>({id:item.id,reason:typeof item.reason==="string"?item.reason:""}));
    return {selected:ids(data?.selected_ids),skipped,limit:32};
  };
  const oauthCapable=server=>server.type==="http"&&!Object.keys(server.headers||{}).some(key=>key.toLowerCase()==="authorization");
  class MCP {
    constructor(options){this.options=options;this.sequence=0;this.projectID="";this.config={...empty(),global_enabled:{}};this.global=empty();this.scope="project";this.loaded=false;this.busy=false;this.dirty=false;this.selected="";}
    text(zh,en){return this.options.language()==="en"?en:zh;}
    current(){return this.options.project()?.id||"";}
    async json(url,options){const response=await this.options.api(url,options),data=await response.json();if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);return data;}
    init(){this.root=document.getElementById("mcp-settings-root");this.render();}
    canLeave(){return !this.dirty||confirm(this.text("放弃未保存的 MCP 配置？","Discard unsaved MCP changes?"));}
    feedback(message=""){if(this.message)this.message.textContent=message;}
    list(scope=this.scope){return scope==="global"?this.global:this.config;}
    apply(data,scope){
      const norm=value=>({revision:value?.revision||0,servers:value?.servers||[],signed_in:value?.signed_in||[]});
      if(scope==="global"){this.global=norm(data);return;}
      this.config={...norm(data),global_enabled:data?.global_enabled||{}};if(data?.global)this.global=norm(data.global);
      this.selection=runSelection(data);
    }
    // Go selects at most 32 servers per Run (project first, then global; ID order). Skipped ones are never started.
    skippedNotice(selection=this.selection){
      if(!selection?.skipped.length)return null;
      const box=node("div","mcp-run-limit");box.setAttribute("role","note");
      box.append(node("strong","",this.text(`已超出单次任务 ${selection.limit} 个服务的上限，以下 ${selection.skipped.length} 个服务不会在任务中启动：`,`Over the ${selection.limit}-server limit per task. These ${selection.skipped.length} servers are skipped in tasks:`)),node("code","",selection.skipped.map(item=>item.id).join(", ")));
      box.append(node("p","field-hint",this.text("按“项目服务优先、再全局服务，组内按标识排序”选取。停用不需要的服务即可让被跳过的服务生效。","Selection is project servers first, then global servers, each in ID order. Disable servers you don't need so skipped ones can run.")));
      return box;
    }
    async load(){
      const id=this.current();
      if(id===this.projectID&&this.loaded){this.localize();return;}
      const sequence=++this.sequence;this.projectID=id;this.loaded=false;this.busy=true;this.dirty=false;this.selected="";this.scope=id?"project":"global";this.config={...empty(),global_enabled:{}};this.render();
      try{
        let data,scope=id?"project":"global";
        try{data=await this.json(id?`/api/mcp?project_id=${encodeURIComponent(id)}`:"/api/mcp?scope=global");}
        catch(error){if(!id)throw error;this.lastError=error.message;scope="global";this.projectID="";data=await this.json("/api/mcp?scope=global");}
        if(sequence!==this.sequence||id!==this.current())return;this.apply(data,scope);this.loaded=true;
      }catch(error){if(sequence===this.sequence)this.lastError=error.message;}
      finally{if(sequence===this.sequence){this.busy=false;this.render();this.feedback(this.lastError||"");this.lastError="";}}
    }
    localize(){if(this.dirty){this.renderList();return;}this.render();}
    button(text,fn,cls="grok-btn grok-btn-subtle"){const b=node("button",cls,text);b.type="button";b.disabled=this.busy||!this.loaded;b.addEventListener("click",fn);return b;}
    field(id,label,value="",type="text"){
      const wrap=node("div","grok-form-group"),heading=node("label","",label),input=node(type==="textarea"?"textarea":"input","grok-input");input.id=id;heading.htmlFor=id;
      if(type!=="textarea")input.type=type;else input.rows=3;input.value=value;input.autocomplete="off";input.spellcheck=false;input.disabled=this.busy||!this.loaded;input.addEventListener("input",()=>{this.dirty=true;});wrap.append(heading,input);return {wrap,input};
    }
    render(){
      this.root.replaceChildren();
      const heading=node("p","permission-project-root",this.projectID?window.BotsTeamWorkspace.root(this.options.project())||"":this.text("未选择项目：仅可管理全局服务","No project selected: global servers only"));
      this.lists={project:node("div","mcp-server-list"),inherited:node("div","mcp-server-list"),global:node("div","mcp-server-list")};
      this.form=node("div","mcp-detail");this.message=node("p","settings-feedback");this.message.setAttribute("role","status");this.root.append(heading);
      if(this.projectID){
        const bar=node("div","mcp-toolbar");
        bar.append(this.button(this.text("添加服务","Add server"),()=>{if(!this.canLeave())return;this.selected="";this.edit({id:"",type:"stdio",enabled:false},"project");}),this.button(this.text("重新加载","Reload"),()=>{if(!this.canLeave())return;this.loaded=false;this.load();}));
        bar.append(this.button(this.text("导入配置","Import config"),()=>this.interchange(false,"project")),this.button(this.text("导出配置（无密钥）","Export config (no secrets)"),()=>this.interchange(true,"project")));
        this.root.append(node("h4","",this.text("项目服务","Project servers")),bar,this.lists.project);
        this.root.append(node("p","field-hint",this.text("Pi 的 gopls、Serena、ast-grep 代码查询默认用于本地和 Remote SSH 项目，无需添加 MCP 服务。工具在项目所在主机按需启动。","Pi code queries (gopls, Serena, ast-grep) are built in for local and Remote SSH projects. No MCP setup is needed; tools start on the project host when used.")));
        this.root.append(node("h4","",this.text("此项目中的全局服务","Global servers in this project")),this.lists.inherited);
      }
      const gbar=node("div","mcp-toolbar");
      gbar.append(this.button(this.text("添加全局服务","Add global server"),()=>{if(!this.canLeave())return;this.selected="";this.edit({id:"",type:"stdio",enabled:false},"global");}),this.button(this.text("导入到全局","Import to global"),()=>this.interchange(false,"global")),this.button(this.text("导出全局（无密钥）","Export global (no secrets)"),()=>this.interchange(true,"global")));
      this.root.append(node("h4","",this.text("全局服务（所有项目可用）","Global servers (available to all projects)")),gbar,this.lists.global,this.form,this.message);this.renderList();
      const selected=this.list().servers.find(server=>server.id===this.selected);if(selected)this.edit(copy(selected),this.scope);
    }
    card(server,scope){
      const signed=this.list(scope).signed_in.includes(server.id)?` · ${this.text("已登录","Signed in")}`:"";
      const state=scope==="global"?(server.enabled?this.text("默认启用","On by default"):this.text("默认停用","Off by default")):(server.enabled?this.text("已启用","Enabled"):this.text("已停用","Disabled"));
      const b=this.button(`${server.id} · ${server.type.toUpperCase()} · ${state}${signed}`,()=>{if(!this.canLeave())return;this.selected=server.id;this.edit(copy(server),scope);},"mcp-server-card");b.setAttribute("aria-pressed",String(this.selected===server.id&&this.scope===scope));return b;
    }
    renderList(){
      if(!this.lists?.global)return;for(const el of Object.values(this.lists))el.replaceChildren();
      if(!this.loaded){this.lists.global.append(node("p","field-hint",this.busy?this.text("正在读取…","Loading…"):this.text("尚未加载配置","Configuration not loaded")));return;}
      if(!this.config.servers.length)this.lists.project.append(node("p","settings-empty",this.text("暂无项目服务。手动添加；保存不会连接。","No project servers. Add one explicitly; saving does not connect.")));
      for(const server of this.config.servers)this.lists.project.append(this.card(server,"project"));
      if(!this.global.servers.length)this.lists.global.append(node("p","settings-empty",this.text("暂无全局服务。","No global servers.")));
      for(const server of this.global.servers)this.lists.global.append(this.card(server,"global"));
      if(!this.projectID)return;
      const limit=this.skippedNotice();if(limit)this.lists.project.prepend(limit);
      if(!this.global.servers.length)this.lists.inherited.append(node("p","field-hint",this.text("全局服务会显示在这里，可按项目开关。","Global servers appear here with a per-project switch.")));
      for(const server of this.global.servers){
        const label=node("label","model-reasoning-toggle"),box=node("input"),override=this.config.global_enabled?.[server.id],shadowed=this.config.servers.some(item=>item.id===server.id),on=override??server.enabled;
        box.type="checkbox";box.checked=!shadowed&&on;box.disabled=this.busy||shadowed;box.addEventListener("change",()=>this.setInherited(server,box.checked));
        const note=shadowed?this.text("被同名项目服务覆盖","overridden by the project server with this ID"):override===undefined?this.text("跟随全局默认","follows global default"):this.text("此项目单独设置","set for this project");
        label.append(box,node("span","",`${server.id} · ${server.type.toUpperCase()} · ${note}`));this.lists.inherited.append(label);
      }
    }
    async setInherited(server,on){
      if(this.busy||!this.canLeave()){this.renderList();return;}
      if(on&&!confirm(this.text("为此项目启用该全局 MCP？程序使用你的系统账号，HTTP 会联网，不是沙箱。连接/调用仍受项目授权控制。","Enable this global MCP for this project? Programs use your OS account; HTTP uses the network, not a sandbox. Connection/calls still require project permission."))){this.renderList();return;}
      const overrides={...(this.config.global_enabled||{})};if(on===!!server.enabled)delete overrides[server.id];else overrides[server.id]=on;
      await this.persist(this.config.servers,"project",overrides);
    }
    secrets(title,values){
      const group=node("fieldset","mcp-secret-group"),legend=node("legend","",title),list=node("div","mcp-secret-list");group.append(legend,list);
      const add=(key="",value="")=>{
        const row=node("div","mcp-secret-row"),name=node("input","grok-input"),secret=node("input","grok-input"),remove=this.button("×",()=>{row.remove();this.dirty=true;});
        name.value=key;name.placeholder=this.text("字段名","Name");name.setAttribute("aria-label",title+" name");secret.type="password";secret.autocomplete="new-password";secret.value=value;secret.placeholder=key?this.text("留空保留原值","Blank keeps saved value"):this.text("私密值","Private value");secret.setAttribute("aria-label",title+" value");
        for(const input of [name,secret]){input.disabled=this.busy||!this.loaded;input.addEventListener("input",()=>{this.dirty=true;});}row.append(name,secret,remove);list.append(row);
      };
      for(const [key,value]of Object.entries(values||{}))add(key,value);
      group.append(this.button(this.text("添加字段","Add field"),()=>{add();this.dirty=true;}));
      return {group,values:()=>{const result={};for(const row of list.children){const inputs=row.querySelectorAll("input"),key=inputs[0].value.trim();if(!key)continue;if(Object.hasOwn(result,key))throw new Error(this.text("字段名重复","Duplicate secret field"));result[key]=inputs[1].value;}return result;}};
    }
    choices(label,values,current,onPick){
      const group=node("div","choice-group"),buttons=[];group.setAttribute("aria-label",label);
      const set=value=>{for(const b of buttons)b.setAttribute("aria-pressed",String(b.dataset.value===value));};
      for(const [value,text] of values){const b=this.button(text,()=>{set(value);onPick(value);this.dirty=true;},"choice-button");b.dataset.value=value;buttons.push(b);group.append(b);}
      set(current);return group;
    }
    edit(server,scope){
      this.scope=scope;this.form.replaceChildren();this.dirty=false;this.feedback();this.draft=server;
      const id=this.field("mcp-server-id",this.text("服务标识（小写、数字、下划线）","Server ID (lowercase, digits, underscores)"),server.id);id.input.readOnly=!!this.selected;
      const sections={stdio:node("div","mcp-transport-fields"),http:node("div","mcp-transport-fields")};
      let type=server.type,exposure=server.exposure==="deferred"?"deferred":"direct";
      const setType=value=>{type=value;for(const [key,section]of Object.entries(sections))section.hidden=key!==value;};
      const transports=this.choices(this.text("传输方式","Transport"),[["stdio","stdio"],["http","HTTP"]],type,setType);
      const command=this.field("mcp-command",this.text("已安装程序的命令 / 路径（可用 ~/）","Installed command / path (~/ allowed)"),server.command),args=this.field("mcp-args",this.text("参数（JSON 字符串数组，可用 ${workspaceFolder}）","Arguments (JSON string array; ${workspaceFolder} allowed)"),JSON.stringify(server.args||[]),"textarea"),cwd=this.field("mcp-cwd",this.text("工作目录（留空=项目目录；相对路径基于项目目录）","Working directory (blank = project root; relative paths use it)"),server.cwd),env=this.secrets("Environment",server.env);
      sections.stdio.append(command.wrap,args.wrap,cwd.wrap,env.group);
      const url=this.field("mcp-url","Streamable HTTP URL",server.url,"url"),headers=this.secrets("HTTP headers",server.headers),query=this.secrets(this.text("URL 查询参数（私密，如 apiKey）","URL query parameters (private, e.g. apiKey)"),server.query);sections.http.append(url.wrap,headers.group,query.group);
      const timeout=this.field("mcp-timeout",this.text("单次请求超时（秒，1–600，留空=60）","Request timeout (seconds, 1–600, blank = 60)"),server.timeout?String(server.timeout):"","number");
      const exposures=this.choices(this.text("工具暴露方式","Tool exposure"),[["direct",this.text("直接声明","Direct")],["deferred",this.text("按需搜索（tool_search）","Deferred (tool_search)")]],exposure,value=>{exposure=value;});
      const tools=this.field("mcp-allowed-tools",this.text("允许的工具（每行一个原始工具名；留空允许全部工具）","Allowed tools (one original tool name per line; blank allows all tools)"),(server.allowed_tools||[]).join("\n"),"textarea");
      const enabled=node("label","model-reasoning-toggle"),checkbox=node("input");checkbox.id="mcp-enabled";checkbox.type="checkbox";checkbox.checked=!!server.enabled;checkbox.disabled=this.busy||!this.loaded;checkbox.addEventListener("change",()=>{this.dirty=true;});enabled.append(checkbox,node("span","",scope==="global"?this.text("默认在所有项目启用（各项目可单独关闭）","On by default in every project (each project can switch it off)"):this.text("为后续任务启用","Enable for future tasks")));
      const actions=node("div","mcp-actions");
      this.readDraft=()=>{
        const result={id:id.input.value.trim(),type,enabled:checkbox.checked};
        const seconds=timeout.input.value.trim();if(seconds){const n=Number(seconds);if(!Number.isInteger(n)||n<1||n>600)throw new Error(this.text("超时须为 1–600 的整数秒","Timeout must be a whole number of seconds, 1–600"));result.timeout=n;}
        if(exposure==="deferred")result.exposure="deferred";
        const names=tools.input.value.split(/\r?\n/).map(s=>s.trim()).filter(Boolean);
        if(names.length||server.allowed_tools)result.allowed_tools=names;
        if(type==="stdio"){let parsed;try{parsed=JSON.parse(args.input.value);}catch{throw new Error(this.text("参数必须是 JSON 字符串数组","Arguments must be a JSON string array"));}if(!Array.isArray(parsed)||parsed.some(value=>typeof value!=="string"))throw new Error(this.text("参数必须是字符串数组","Arguments must be a string array"));Object.assign(result,{command:command.input.value.trim(),args:parsed,cwd:cwd.input.value.trim(),env:env.values()});}
        else{const q=query.values();Object.assign(result,{url:url.input.value.trim(),headers:headers.values(),...(Object.keys(q).length?{query:q}:{})});}
        return result;
      };
      const save=this.button(this.text("保存服务","Save server"),()=>this.save(),"grok-btn grok-btn-primary");save.id="btn-mcp-save";
      const test=this.button(this.text("测试已保存连接","Test saved connection"),()=>this.test());test.id="btn-mcp-test";test.disabled=this.busy||!this.selected;
      actions.append(save,test);
      if(this.selected&&oauthCapable(server)){
        const signed=this.list(scope).signed_in.includes(server.id);
        actions.append(this.button(signed?this.text("重新登录","Sign in again"):this.text("登录（OAuth）","Sign in (OAuth)"),()=>this.signIn(true)));
        if(signed)actions.append(this.button(this.text("退出登录","Sign out"),()=>this.signIn(false)));
      }
      if(this.selected)actions.append(this.button(this.text("删除","Delete"),()=>this.remove(),"grok-btn grok-btn-danger"));
      const hints=node("p","field-hint",this.text("仅支持字面量配置：不执行 !command，也不展开 ${变量}（仅 ${workspaceFolder} 与 ~/ 会替换）。密钥请放私密字段（env、headers、URL 查询参数），勿放参数。移除字段可删除密钥；留空保留。HTTP 服务若没有 Authorization 头，可用 OAuth 登录；任务从不自行打开浏览器。工具多时可选“按需搜索”：模型先用 tool_search 加载，每次调用仍需授权。","Literal configuration only: no !command or ${variables} (only ${workspaceFolder} and ~/ are replaced). Keep credentials in private fields (env, headers, URL query), not arguments. Remove a field to delete its secret; blank keeps it. HTTP servers without an Authorization header can use OAuth Sign in; tasks never open a browser. For servers with many tools choose Deferred: the model loads them with tool_search; every call is still authorized."));
      this.form.append(node("h4","",scope==="global"?this.text("全局服务","Global server"):this.text("项目服务","Project server")),id.wrap,transports,sections.stdio,sections.http,timeout.wrap,exposures,tools.wrap,enabled,hints,actions);setType(type);this.renderList();
    }
    interchange(exporting,scope){
      if(this.busy||!this.loaded||!this.canLeave())return;
      const interop=window.BotsTeamMCPInterop;if(!interop){this.feedback(this.text("配置转换模块未加载","Configuration converter is unavailable"));return;}
      this.scope=scope;this.selected="";this.dirty=false;this.form.replaceChildren();this.readDraft=null;
      const servers=()=>this.list(scope).servers;
      const hint=node("p","field-hint",exporting?this.text("导出全部服务，不含启用状态；env/headers/查询参数值全部清空，须在目标工具重新填写。参数和 URL 是原值，分享前仍应检查。","Exports all servers without enable state; env/header/query values are empty. Re-enter them in the target client. Arguments and URLs are unchanged: inspect before sharing."):this.text("支持 Claude/Cursor mcpServers、VS Code servers、OpenCode mcp 的 JSON。${变量}/${input:…}/{env:…} 不会导入：对应私密字段留空，保存后填写。不会读取其他应用配置、安装或连接服务；不要分享含密钥的 JSON。","Accepts Claude/Cursor mcpServers, VS Code servers and OpenCode mcp JSON. ${VAR}/${input:…}/{env:…} values are never imported: the private field stays empty for you to fill after saving. No other app files are read; no install or connection. Never share secret-bearing JSON."));
      if(exporting&&servers().some(s=>s.allowed_tools?.length))hint.append(node("span","",this.text(" 工具白名单是 BotsTeam 字段，其他客户端可能忽略；启用前请在目标端重新确认。"," Tool allowlists are BotsTeam-specific. Other clients may ignore them; check before enabling.")));
      const input=this.field("mcp-interchange-json",this.text("MCP 配置 JSON","MCP configuration JSON"),exporting?interop.exportConfig(servers()):"","textarea");input.input.rows=9;input.input.readOnly=exporting;
      const summary=node("pre","field-hint"),actions=node("div","mcp-actions");
      if(exporting){
        actions.append(this.button("Claude / Cursor",()=>{input.input.value=interop.exportConfig(servers());}),this.button("VS Code",()=>{input.input.value=interop.exportConfig(servers(),"servers");}));
      }else{
        let preview=null;const save=this.button(this.text("保存导入项（全部禁用）","Save imported servers (all disabled)"),async()=>{
          if(!preview||this.busy||this.projectID!==this.current()&&scope==="project")return;
          if(!confirm(this.text("仅新增预览中的服务且全部禁用，不覆盖已有服务，不会连接。命令以宿主账号执行而非沙箱，启用前请核对来源。保存？","Add only previewed servers, all disabled, without overwriting or connecting? Commands run as your OS account, not a sandbox; inspect their source before enabling.")))return;
          await this.persist([...servers(),...preview.servers],scope);
        },"grok-btn grok-btn-primary");save.disabled=true;
        actions.append(this.button(this.text("预览导入","Preview import"),()=>{
          try{preview=interop.parse(input.input.value,servers());summary.textContent=`${preview.format}\n${this.text("可新增","Can add")}: ${preview.servers.length}\n${preview.servers.map(server=>`${server.id} · ${server.type} · ${this.text("禁用","disabled")}`).join("\n")}\n${preview.warnings.join("\n")}`;save.disabled=!preview.servers.length;}
          catch(error){preview=null;save.disabled=true;summary.textContent=error.message;}
        }),save);
        input.input.addEventListener("input",()=>{preview=null;save.disabled=true;summary.textContent="";});
      }
      this.form.append(node("h4","",scope==="global"?this.text("全局服务","Global servers"):this.text("项目服务","Project servers")),hint,input.wrap,summary,actions);this.renderList();
    }
    lock(on){this.busy=on;this.root.querySelectorAll("input,textarea,button").forEach(el=>{el.disabled=on;});}
    async persist(servers,scope=this.scope,globalEnabled){
      const id=this.projectID,sequence=++this.sequence;this.lock(true);
      try{
        const body=scope==="global"?{scope:"global",revision:this.global.revision,servers}:{project_id:id,revision:this.config.revision,servers,...(globalEnabled?{global_enabled:globalEnabled}:{})};
        const data=await this.json("/api/mcp",{method:"POST",body});
        if(sequence!==this.sequence||id!==this.current()&&scope==="project")return false;
        this.apply(data,scope);this.dirty=false;this.busy=false;this.render();this.feedback(this.text("已保存，只对后续任务生效。尚未建立连接。","Saved for future tasks. No connection started."));return true;
      }catch(error){if(sequence===this.sequence)this.feedback(error.message);return false;}
      finally{if(sequence===this.sequence)this.lock(false);}
    }
    async save(){
      if(this.busy||!this.loaded||this.scope==="project"&&this.projectID!==this.current())return;
      try{const server=this.readDraft();if(!server)return;if(server.enabled&&!confirm(this.text("启用后，任务可请求连接该 MCP。程序使用你的系统账号，HTTP 会联网，不是沙箱。连接/调用仍受项目授权控制。继续？","Enable this MCP for task connection requests? Programs use your OS account; HTTP uses the network, not a sandbox. Connection/calls still require project permission. Continue?")))return;
        const previous=this.selected;this.selected=server.id;const ok=await this.persist([...this.list().servers.filter(item=>item.id!==previous),server]);if(!ok)this.selected=previous;
      }catch(error){this.feedback(error.message);}
    }
    async remove(){if(this.busy||!this.selected||!confirm(this.text("删除此 MCP 服务？正在运行的任务仍使用其启动快照。","Delete this MCP server? Active tasks keep their startup snapshot.")))return;const id=this.selected;this.selected="";if(!await this.persist(this.list().servers.filter(item=>item.id!==id)))this.selected=id;}
    target(extra){return {...(this.scope==="global"?{scope:"global"}:{}),...(this.projectID?{project_id:this.projectID}:{}),server_id:this.selected,revision:this.list().revision,confirm:true,...extra};}
    async action(message,body,done){
      const id=this.projectID,sequence=this.sequence;this.lock(true);this.feedback(message);
      try{const data=await this.json("/api/mcp/test",{method:"POST",body});if(sequence!==this.sequence||id!==this.projectID)return;await done(data);}
      catch(error){if(sequence===this.sequence)this.feedback(error.message);}
      finally{if(sequence===this.sequence)this.lock(false);}
    }
    async test(){
      if(this.busy||!this.selected||this.scope==="project"&&this.projectID!==this.current())return;
      if(this.dirty){this.feedback(this.text("先保存修改，再测试已保存配置。","Save changes before testing the saved configuration."));return;}
      if(!confirm(this.text("测试将启动此程序或连接此 HTTP 服务，仅发现工具，不调用模型或执行工具。以你的系统账号运行，并非沙箱。继续？","This test starts the program or connects to HTTP and discovers tools only: no model request or tool execution. Runs as your OS account, not a sandbox. Continue?")))return;
      const serverID=this.selected;
      await this.action(this.text("正在进行原生 MCP 握手与工具发现…","Native MCP handshake and tool discovery…"),this.target(),data=>{
        const server=data.servers?.find(item=>item.id===serverID),ready=server?.state==="connected",skipped=runSelection(data.run_selection).skipped.some(item=>item.id===serverID);
        const note=skipped?this.text(" 注意：此服务当前超出单次任务 32 个服务的上限，实际任务中会被跳过。"," Note: this server is over the 32-server task limit and is skipped in actual tasks."):"";
        if(data.run_selection){this.selection=runSelection(data.run_selection);this.renderList();}
        this.feedback(ready?this.text(`已发现 ${server.tools.length} 个可调用工具：${server.tools.join(", ")}。未执行工具。`,`Discovered ${server.tools.length} callable tools: ${server.tools.join(", ")}. No tool executed.`):`${this.text("未连接","Not connected")}: ${server?.reason||this.text("未发现可调用工具；检查程序、地址和认证。","No callable tools discovered; check command, URL and authentication.")}`);
        if(note&&this.message)this.message.textContent+=note;
      });
    }
    async signIn(signingIn){
      if(this.busy||!this.selected||this.dirty&&!this.canLeave())return;
      if(!confirm(signingIn?this.text("将在系统浏览器中打开该服务的 OAuth 登录页（最多等待 5 分钟）。令牌只保存在 BotsTeam 私有存储中，后续任务使用；任务不会自行打开浏览器。继续？","Open this server's OAuth sign-in page in your system browser (waits up to 5 minutes)? Tokens are stored only in BotsTeam's private storage for later tasks; tasks never open a browser themselves."):this.text("删除该服务已保存的 OAuth 令牌？","Delete this server's stored OAuth tokens?")))return;
      const scope=this.scope;
      await this.action(signingIn?this.text("等待浏览器完成登录…","Waiting for the browser sign-in…"):this.text("正在退出登录…","Signing out…"),this.target({action:signingIn?"signin":"signout"}),async()=>{
        const data=await this.json(scope==="global"||!this.projectID?"/api/mcp?scope=global":`/api/mcp?project_id=${encodeURIComponent(this.projectID)}`);
        this.apply(data,scope==="global"||!this.projectID?"global":"project");this.busy=false;this.render();
        this.feedback(signingIn?this.text("已登录。后续任务会使用该令牌。","Signed in. Later tasks use these credentials."):this.text("已退出登录。","Signed out."));
      });
    }
  }
  window.BotsTeamMCP=MCP;
})();
