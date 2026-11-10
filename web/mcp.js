// Explicit project MCP settings. Credentials stay in private server storage, never localStorage.
(function () {
  "use strict";
  const node=(tag,cls,text)=>{const el=document.createElement(tag);el.className=cls||"";if(text!==undefined)el.textContent=text;return el;};
  const copy=value=>JSON.parse(JSON.stringify(value));
  class MCP {
    constructor(options){this.options=options;this.sequence=0;this.projectID="";this.config={revision:0,servers:[]};this.loaded=false;this.busy=false;this.dirty=false;this.selected="";}
    text(zh,en){return this.options.language()==="en"?en:zh;}
    async json(url,options){const response=await this.options.api(url,options),data=await response.json();if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);return data;}
    init(){this.root=document.getElementById("mcp-settings-root");this.render();}
    canLeave(){return !this.dirty||confirm(this.text("放弃未保存的 MCP 配置？","Discard unsaved MCP changes?"));}
    feedback(message=""){if(this.message)this.message.textContent=message;}
    async load(){
      const id=this.options.project()?.id||"";
      if(id===this.projectID&&this.loaded){this.localize();return;}
      const sequence=++this.sequence;this.projectID=id;this.loaded=false;this.busy=!!id;this.dirty=false;this.selected="";this.config={revision:0,servers:[]};this.render();
      if(!id)return;
      try{const data=await this.json(`/api/mcp?project_id=${encodeURIComponent(id)}`);if(sequence!==this.sequence||id!==this.options.project()?.id)return;this.config=data;this.loaded=true;}
      catch(error){if(sequence===this.sequence)this.lastError=error.message;}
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
      const bar=node("div","mcp-toolbar"),heading=node("p","permission-project-root",window.BotsTeamWorkspace.root(this.options.project())||this.text("先选择项目","Select a project first"));
      bar.append(this.button(this.text("添加服务","Add server"),()=>{if(!this.canLeave())return;this.selected="";this.edit({id:"",type:"stdio",enabled:false});}),this.button(this.text("重新加载","Reload"),()=>{if(!this.canLeave())return;this.loaded=false;this.load();}));
      bar.append(this.button(this.text("导入配置","Import config"),()=>this.interchange(false)),this.button(this.text("导出配置（无密钥）","Export config (no secrets)"),()=>this.interchange(true)));
      this.list=node("div","mcp-server-list");this.form=node("div","mcp-detail");this.message=node("p","settings-feedback");this.message.setAttribute("role","status");this.root.append(heading,bar,this.list,this.form,this.message);this.renderList();
      const selected=this.config.servers.find(server=>server.id===this.selected);if(selected)this.edit(copy(selected));
    }
    renderList(){
      if(!this.list)return;this.list.replaceChildren();
      if(!this.loaded){this.list.append(node("p","field-hint",this.busy?this.text("正在读取…","Loading…"):this.text("尚未加载项目配置","Project configuration not loaded")));return;}
      if(!this.config.servers.length)this.list.append(node("p","settings-empty",this.text("暂无 MCP 服务。手动添加；保存不会连接。","No MCP servers. Add one explicitly; saving does not connect.")));
      for(const server of this.config.servers){const b=this.button(`${server.id} · ${server.type.toUpperCase()} · ${server.enabled?this.text("已启用","Enabled"):this.text("已停用","Disabled")}`,()=>{if(!this.canLeave())return;this.selected=server.id;this.edit(copy(server));},"mcp-server-card");b.setAttribute("aria-pressed",String(this.selected===server.id));this.list.append(b);}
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
    edit(server){
      this.form.replaceChildren();this.dirty=false;this.feedback();this.draft=server;
      const id=this.field("mcp-server-id",this.text("服务标识（小写、数字、下划线）","Server ID (lowercase, digits, underscores)"),server.id);id.input.readOnly=!!this.selected;
      const transports=node("div","choice-group");transports.setAttribute("aria-label",this.text("传输方式","Transport"));
      const sections={stdio:node("div","mcp-transport-fields"),http:node("div","mcp-transport-fields")};
      let type=server.type;
      const buttons=[];
      const setType=value=>{type=value;for(const [key,section]of Object.entries(sections))section.hidden=key!==value;for(const b of buttons)b.setAttribute("aria-pressed",String(b.dataset.transport===value));};
      for(const value of ["stdio","http"]){const b=this.button(value==="stdio"?"stdio":"HTTP",()=>{setType(value);this.dirty=true;},"choice-button");b.dataset.transport=value;buttons.push(b);transports.append(b);}
      const command=this.field("mcp-command",this.text("已安装程序的命令 / 路径","Installed command / path"),server.command),args=this.field("mcp-args",this.text("参数（JSON 字符串数组）","Arguments (JSON string array)"),JSON.stringify(server.args||[]),"textarea"),cwd=this.field("mcp-cwd",this.text("工作目录（留空使用项目目录）","Working directory (blank uses project root)"),server.cwd),env=this.secrets("Environment",server.env);
      sections.stdio.append(command.wrap,args.wrap,cwd.wrap,env.group);
      const url=this.field("mcp-url","Streamable HTTP URL",server.url,"url"),headers=this.secrets("HTTP headers",server.headers);sections.http.append(url.wrap,headers.group);
      const enabled=node("label","model-reasoning-toggle"),checkbox=node("input");checkbox.id="mcp-enabled";checkbox.type="checkbox";checkbox.checked=!!server.enabled;checkbox.disabled=this.busy||!this.loaded;checkbox.addEventListener("change",()=>{this.dirty=true;});enabled.append(checkbox,node("span","",this.text("为后续任务启用","Enable for future tasks")));
      const actions=node("div","mcp-actions");
      this.readDraft=()=>{
        const result={id:id.input.value.trim(),type,enabled:checkbox.checked};
        if(type==="stdio"){let parsed;try{parsed=JSON.parse(args.input.value);}catch{throw new Error(this.text("参数必须是 JSON 字符串数组","Arguments must be a JSON string array"));}if(!Array.isArray(parsed)||parsed.some(value=>typeof value!=="string"))throw new Error(this.text("参数必须是字符串数组","Arguments must be a string array"));Object.assign(result,{command:command.input.value.trim(),args:parsed,cwd:cwd.input.value.trim(),env:env.values()});}
        else Object.assign(result,{url:url.input.value.trim(),headers:headers.values()});
        return result;
      };
      const save=this.button(this.text("保存服务","Save server"),()=>this.save(),"grok-btn grok-btn-primary");save.id="btn-mcp-save";
      const test=this.button(this.text("测试已保存连接","Test saved connection"),()=>this.test());test.id="btn-mcp-test";test.disabled=this.busy||!this.selected;
      actions.append(save,test);
      if(this.selected)actions.append(this.button(this.text("删除","Delete"),()=>this.remove(),"grok-btn grok-btn-danger"));
      this.form.append(id.wrap,transports,sections.stdio,sections.http,enabled,node("p","field-hint",this.text("仅支持字面量配置，不执行 !command / ${变量}。密钥请放私密字段，勿放参数或 URL。移除字段可删除密钥；留空保留。","Literal configuration only: no !command / ${variables}. Keep credentials in private fields, not arguments or URL. Remove a field to delete its secret; blank keeps it.")),actions);setType(type);this.renderList();
    }
    interchange(exporting){
      if(this.busy||!this.loaded||!this.canLeave())return;
      const interop=window.BotsTeamMCPInterop;if(!interop){this.feedback(this.text("配置转换模块未加载","Configuration converter is unavailable"));return;}
      this.selected="";this.dirty=false;this.form.replaceChildren();this.readDraft=null;
      const hint=node("p","field-hint",exporting?this.text("导出全部服务，不含启用状态；env/headers 值全部清空，须在目标工具重新填写。参数和 URL 是原值，分享前仍应检查。","Exports all servers without enable state; env/header values are empty. Re-enter them in the target client. Arguments and URLs are unchanged: inspect before sharing."):this.text("支持 Claude/Cursor mcpServers、VS Code servers、OpenCode mcp 的 JSON。不会读取其他应用配置、安装或连接服务。密钥只在明确保存后进入现有私密配置；不要分享含密钥的 JSON。","Accepts Claude/Cursor mcpServers, VS Code servers and OpenCode mcp JSON. No other app files are read; no install or connection. Secrets enter private storage only after Save; never share secret-bearing JSON."));
      const input=this.field("mcp-interchange-json",this.text("MCP 配置 JSON","MCP configuration JSON"),exporting?interop.exportConfig(this.config.servers):"","textarea");input.input.rows=9;input.input.readOnly=exporting;
      const summary=node("pre","field-hint"),actions=node("div","mcp-actions");
      if(exporting){
        actions.append(this.button("Claude / Cursor",()=>{input.input.value=interop.exportConfig(this.config.servers);}),this.button("VS Code",()=>{input.input.value=interop.exportConfig(this.config.servers,"servers");}));
      }else{
        let preview=null;const save=this.button(this.text("保存导入项（全部禁用）","Save imported servers (all disabled)"),async()=>{
          if(!preview||this.busy||this.projectID!==this.options.project()?.id)return;
          if(!confirm(this.text("仅新增预览中的服务且全部禁用，不覆盖已有服务，不会连接。命令以宿主账号执行而非沙箱，启用前请核对来源。保存？","Add only previewed servers, all disabled, without overwriting or connecting? Commands run as your OS account, not a sandbox; inspect their source before enabling.")))return;
          await this.persist([...this.config.servers,...preview.servers]);
        },"grok-btn grok-btn-primary");save.disabled=true;
        actions.append(this.button(this.text("预览导入","Preview import"),()=>{
          try{preview=interop.parse(input.input.value,this.config.servers);summary.textContent=`${preview.format}\n${this.text("可新增","Can add")}: ${preview.servers.length}\n${preview.servers.map(server=>`${server.id} · ${server.type} · ${this.text("禁用","disabled")}`).join("\n")}\n${preview.warnings.join("\n")}`;save.disabled=!preview.servers.length;}
          catch(error){preview=null;save.disabled=true;summary.textContent=error.message;}
        }),save);
        input.input.addEventListener("input",()=>{preview=null;save.disabled=true;summary.textContent="";});
      }
      this.form.append(hint,input.wrap,summary,actions);this.renderList();
    }
    async persist(servers){
      const id=this.projectID,sequence=++this.sequence;this.busy=true;this.root.querySelectorAll("input,textarea,button").forEach(el=>{el.disabled=true;});
      try{
        const data=await this.json("/api/mcp",{method:"POST",body:{project_id:id,revision:this.config.revision,servers}});
        if(sequence!==this.sequence||id!==this.options.project()?.id)return false;
        this.config=data;this.dirty=false;this.busy=false;this.render();this.feedback(this.text("已保存，只对后续任务生效。尚未建立连接。","Saved for future tasks. No connection started."));return true;
      }catch(error){if(sequence===this.sequence)this.feedback(error.message);return false;}
      finally{if(sequence===this.sequence){this.busy=false;this.root.querySelectorAll("input,textarea,button").forEach(el=>{el.disabled=false;});}}
    }
    async save(){
      if(this.busy||!this.loaded||this.projectID!==this.options.project()?.id)return;
      try{const server=this.readDraft();if(server.enabled&&!confirm(this.text("启用后，任务可请求连接该 MCP。程序使用你的系统账号，HTTP 会联网，不是沙箱。连接/调用仍受项目授权控制。继续？","Enable this MCP for task connection requests? Programs use your OS account; HTTP uses the network, not a sandbox. Connection/calls still require project permission. Continue?")))return;
        const previous=this.selected;this.selected=server.id;const ok=await this.persist([...this.config.servers.filter(item=>item.id!==previous),server]);if(!ok)this.selected=previous;
      }catch(error){this.feedback(error.message);}
    }
    async remove(){if(this.busy||!this.selected||!confirm(this.text("删除此 MCP 服务？正在运行的任务仍使用其启动快照。","Delete this MCP server? Active tasks keep their startup snapshot.")))return;const id=this.selected;this.selected="";if(!await this.persist(this.config.servers.filter(item=>item.id!==id)))this.selected=id;}
    async test(){
      if(this.busy||!this.selected||this.projectID!==this.options.project()?.id)return;
      if(this.dirty){this.feedback(this.text("先保存修改，再测试已保存配置。","Save changes before testing the saved configuration."));return;}
      if(!confirm(this.text("测试将启动此程序或连接此 HTTP 服务，仅发现工具，不调用模型或执行工具。以你的系统账号运行，并非沙箱。继续？","This test starts the program or connects to HTTP and discovers tools only: no model request or tool execution. Runs as your OS account, not a sandbox. Continue?")))return;
      const id=this.projectID,serverID=this.selected,sequence=this.sequence;this.busy=true;this.root.querySelectorAll("input,textarea,button").forEach(b=>{b.disabled=true;});this.feedback(this.text("正在进行原生 MCP 握手与工具发现…","Native MCP handshake and tool discovery…"));
      try{const data=await this.json("/api/mcp/test",{method:"POST",body:{project_id:id,server_id:serverID,revision:this.config.revision,confirm:true}});if(sequence!==this.sequence||id!==this.options.project()?.id)return;const server=data.servers?.find(item=>item.id===serverID),ready=server?.state==="connected";this.feedback(ready?this.text(`已发现 ${server.tools.length} 个可调用工具：${server.tools.join(", ")}。未执行工具。`,`Discovered ${server.tools.length} callable tools: ${server.tools.join(", ")}. No tool executed.`):this.text("未发现可调用工具；检查程序、地址和认证。不是已连接状态。","No callable tools discovered; check command, URL and authentication. Not marked connected."));}
      catch(error){if(sequence===this.sequence)this.feedback(error.message);}
      finally{if(sequence===this.sequence){this.busy=false;this.root.querySelectorAll("input,textarea,button").forEach(b=>{b.disabled=false;});}}
    }
  }
  window.BotsTeamMCP=MCP;
})();
