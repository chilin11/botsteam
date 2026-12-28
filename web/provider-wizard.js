// Provider quick setup (modelled on PI-Desktop): choose a service first, paste
// a key or endpoint, and the model list loads by itself with a few recommended
// models selected. Credentials still go only to the provider API endpoints.
(function () {
  "use strict";
  const node = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const AUTO_DISCOVERY_MS = 700;
  const RECOMMENDED = 3;
  const protocolNames = { "openai-completions": "Chat Completions", "openai-responses": "Responses", "anthropic-messages": "Anthropic", "google-generative-ai": "Gemini" };
  // A pasted full endpoint URL names its protocol; strip it to the base URL.
  const suffixes = [[/\/chat\/completions$/i, "openai-completions"], [/\/responses$/i, "openai-responses"], [/\/messages$/i, "anthropic-messages"], [/\/models$/i, ""]];
  const groups = [["global", "国际服务商", "International"], ["china", "国内服务商", "China"], ["coding", "编程订阅 / Coding Plan", "Coding plans"], ["gateway", "聚合与推理服务", "Gateways & inference"], ["local", "本地服务", "Local services"]];
  // Not chat models: never pre-selected (still selectable by hand).
  const notChat = /(embed|tts|whisper|transcri|speech|audio|realtime|moderation|rerank|dall-e|gpt-image|imagen|image-|sora|veo|ocr|guard)/i;

  function parseURL(raw) {
    try {
      const url = new URL(String(raw || "").trim());
      return ["http:", "https:"].includes(url.protocol) && !url.username && !url.password ? url : null;
    } catch { return null; }
  }
  function presetPrefix(preset) {
    const url = parseURL(preset.baseUrl);
    return url ? `${url.protocol}//${url.host}${url.pathname.replace(/\/+$/, "")}` : "";
  }
  // detectEndpoint(raw, presets) → {baseUrl, api, preset, trimmed} or null.
  // Like PI-Desktop: a bare host ("api.deepseek.com", "localhost:11434/v1") is
  // completed inside the origin the user named — http for loopback, else https.
  function withScheme(raw) {
    const text = String(raw || "").trim();
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(text) || !/^(localhost|\[::1\]|[a-z0-9-]+(\.[a-z0-9-]+)+)(:\d{1,5})?(\/\S*)?$/i.test(text)) return text;
    return (/^(localhost|127\.\d+\.\d+\.\d+|\[::1\])(:|\/|$)/i.test(text) ? "http://" : "https://") + text;
  }
  function detectEndpoint(raw, presets) {
    const schemedText = withScheme(raw), schemed = schemedText !== String(raw || "").trim();
    const url = parseURL(schemedText);
    if (!url || url.search || url.hash) return null;
    let path = url.pathname.replace(/\/+$/, ""), api = "";
    for (const [pattern, kind] of suffixes) if (pattern.test(path)) { path = path.replace(pattern, ""); api = kind; break; }
    // Gemini operation URLs: …/v1beta/models/<model>:generateContent → …/v1beta
    if (url.hostname === "generativelanguage.googleapis.com") path = path.replace(/\/models(\/[^/]*)?$/i, "");
    const baseUrl = `${url.protocol}//${url.host}${path}`;
    let preset = null, best = 0;
    for (const item of presets) {
      const prefix = presetPrefix(item);
      if (prefix && (baseUrl === prefix || baseUrl.startsWith(prefix + "/") || prefix.startsWith(baseUrl + "/")) && prefix.length > best) { preset = item; best = prefix.length; }
    }
    if (!api && url.hostname === "generativelanguage.googleapis.com") api = "google-generative-ai";
    return { baseUrl, api: api || preset?.api || "", preset, trimmed: baseUrl !== schemedText.replace(/\/+$/, ""), ...(schemed ? { schemed: true } : {}) };
  }
  // English UI drops the Chinese half of "中文 / English" names only.
  function displayName(preset, english) { return english && /[\u3400-\u9fff]/.test(preset.name.split(" / ")[0]) ? preset.name.split(" / ").at(-1) : preset.name; }
  function slug(value) { return String(value || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40); }
  function hostName(raw) {
    const url = parseURL(raw);
    if (!url) return "";
    if (["localhost", "127.0.0.1", "::1", "[::1]"].includes(url.hostname)) return `local-${url.port || "server"}`;
    const labels = url.hostname.split(".").filter(label => !["api", "www", "openai", "gateway"].includes(label));
    return labels.length > 1 ? labels.at(-2) : labels[0] || url.hostname;
  }
  function isLocal(raw) {
    const host = parseURL(raw)?.hostname || "";
    return host === "localhost" || host === "127.0.0.1" || host === "::1" || host === "[::1]" || /\.local$/.test(host) || /^(10|192\.168)\./.test(host);
  }
  // recommend(models, hints) → up to 3 IDs: newest tool-calling chat model of
  // each family, families ordered by recency. Unknown models are not guessed.
  function recommend(models, hints, limit = RECOMMENDED) {
    const best = new Map();
    for (const model of models) {
      const hint = hints?.[model.id];
      if (!hint || notChat.test(model.id) || !hint.textOutput || !hint.toolCall || hint.deprecated) continue;
      const family = hint.family || model.id;
      const score = [hint.released || "", /preview|exp|beta|alpha/i.test(model.id) ? 0 : 1, -model.id.length];
      const current = best.get(family);
      const better = !current || score[0] > current.score[0] || (score[0] === current.score[0] && (score[1] > current.score[1] || (score[1] === current.score[1] && score[2] > current.score[2])));
      if (better) best.set(family, { id: model.id, score });
    }
    return [...best.values()].sort((a, b) => b.score[0].localeCompare(a.score[0]) || b.score[1] - a.score[1]).slice(0, limit).map(item => item.id);
  }
  function friendlyError(message, text) {
    const raw = String(message || "");
    if (/HTTP 403\b/.test(raw)) return text("没有读取模型列表的权限（HTTP 403）。请核对账号权限，也可手动添加模型 ID。", "Model listing was denied (HTTP 403). Check account access or add a model ID manually.");
    if (/HTTP 5\d\d\b/.test(raw)) return text("服务商或网关暂时出错，请稍后再获取列表。", "Provider or gateway error. Try fetching the list later.");
    if (/HTTP 3\d\d\b/.test(raw)) return text("该地址要求跳转，未转发密钥。请核对服务商的最终 API 地址。", "Redirect blocked. Check the final API base URL; the key was not forwarded.");
    if (/unsupported response|not a model catalog/i.test(raw)) return text("返回内容不是模型列表。请检查是否填入了网页而非 API 地址。", "Not a model list. Check that the URL points to the API, not a web page.");
    if (/HTTP 401\b/.test(raw)) return text("认证未通过（HTTP 401）。请核对密钥和认证方式。", "The API key is invalid or lacks access (HTTP 401). Check your key and authentication method.");
    if (/HTTP (404|405)/.test(raw)) return text("这个地址没有模型列表接口。检查 Base URL（通常以 /v1 结尾），或直接在下方手动添加模型 ID。", "No model list at this address. Check the Base URL (usually ending in /v1), or add model IDs by hand below.");
    if (/HTTP 429/.test(raw)) return text("请求过于频繁或额度已用完（HTTP 429），稍后再试。", "Rate limited or out of quota (HTTP 429). Try again later.");
    if (/request failed|connection|timeout|deadline/i.test(raw)) return text("连不上这个地址。检查网址和网络；本地服务需要先启动。", "Could not reach this address. Check the URL and network; local services must be running.");
    if (/unavailable for this protocol/i.test(raw)) return text("该协议不支持自动获取模型，请在下方手动添加模型 ID。", "This protocol cannot list models; add model IDs by hand below.");
    return raw;
  }

  function inferenceMessage(result, text) {
    if (result?.ok === true && result.code === "confirmed") return text("已收到 OK，仅验证这次短文本调用，不验证工具或长上下文。", "Received OK for this short text request. Tools and long contexts were not tested.");
    if (result?.code === "http" && Number.isInteger(result.httpStatus) && result.httpStatus >= 100 && result.httpStatus <= 599) {
      const n=result.httpStatus, prefix=`HTTP ${n} · `;
      if(n===401)return prefix+text("认证未通过，请核对密钥和认证方式。", "Authentication failed. Check the key and authentication method.");
      if(n===403)return prefix+text("访问被拒绝，请核对账号和模型权限。", "Access denied. Check account and model permissions.");
      if(n===402||n===429)return prefix+text("请检查账户余额、额度或速率限制。", "Check balance, quota or rate limits.");
      if(n===404||n===405)return prefix+text("请核对模型 ID、接口地址和协议。", "Check the model ID, base URL and protocol.");
      if(n>=300&&n<400)return prefix+text("未跟随跳转，请核对最终 API 地址。", "Redirect blocked. Check the final API URL.");
      if(n>=500)return prefix+text("服务商或网关出错，请稍后再试。", "Provider or gateway error. Try again later.");
      return prefix+text("未确认推理，请核对协议和模型是否支持短文本请求。", "Not confirmed. Check support for this protocol and short text requests.");
    }
    if(result?.code==="network")return text("未连接到服务商，请检查网络、证书和地址。", "Could not connect. Check the network, certificate and URL.");
    if(result?.code==="invalid")return text("未发送。请核对协议、地址和模型 ID。", "Not sent. Check the protocol, URL and model ID.");
    if(result?.code==="timeout")return text("等待超时，结果未确认，可能已计费。", "Timed out. The outcome is unknown and charges may apply.");
    if(result?.code==="unconfirmed")return text("未收到预期的 OK。输出可能被截断或格式不同，不能据此判断模型不可用。", "No expected OK. The output may be truncated or in a different format. This does not establish model failure.");
    return text("未能确认结果，未自动重试。", "Outcome unknown. No automatic retry.");
  }

  const methods = {
    clearInference() {
      this.checkingModel?.controller.abort(); this.checkingModel=null;
      const box=this.el("prov-inference-result");box.hidden=true;box.replaceChildren();
      this.el("prov-models-chips").querySelectorAll(".model-check").forEach(button=>button.disabled=this.busy);
    },
    async checkInference(model) {
      if(this.busy || this.checkingModel || !this.models.some(item=>item.id===model))return;
      const draft=this.draft(), t=this.text.bind(this);
      try { this.validate(draft); } catch(error) { this.feedback(error.message,true);return; }
      const {id,api,apiKey,baseUrl,authHeader}=draft;
      if(/[\x00-\x1f\x7f\u202a-\u202e\u2066-\u2069]/.test(model)) { this.feedback(t("请检查模型 ID 中的控制字符。", "Check the model ID for control characters."),true);return; }
      const question=t("测试一次文本推理？服务商可能计费。只发送固定短句「Reply with OK.」，不发送对话或项目内容，不自动重试。", "Test text inference once? Provider charges may apply. Only the fixed prompt “Reply with OK.” is sent. No chat, project data or automatic retry.");
      if(!confirm(`${question}\n\n${new URL(baseUrl).origin} · ${protocolNames[api]}\n${model}`))return;
      const pending=this.checkingModel={controller:new AbortController()};
      this.feedback();
      const box=this.el("prov-inference-result");box.hidden=false;box.dataset.state="checking";
      box.replaceChildren(node("strong","",model),node("span","",t("正在测试短文本推理…", "Testing short text inference…")));
      this.el("prov-models-chips").querySelectorAll(".model-check").forEach(button=>button.disabled=true);
      box.scrollIntoView?.({block:"nearest"});
      const viewport=box.closest?.(".settings-content"), start=viewport?.scrollTop;
      let result;
      try {
        const response=await this.options.api("/api/providers/test-inference",{method:"POST",signal:pending.controller.signal,body:{id,api,baseUrl,apiKey,authHeader,model,confirmed:true}});
        if(response.ok)result=await response.json();
      } catch { /* A transport failure is not proof the provider did not receive the request. */ }
      if(this.checkingModel!==pending)return;
      this.checkingModel=null;
      box.dataset.state=result?.ok===true && result.code==="confirmed"?"confirmed":"unknown";
      box.children[1].textContent=inferenceMessage(result,t);
      if(viewport && viewport.scrollTop===start && this.tab==="providers")box.scrollIntoView({block:"nearest"});
      this.el("prov-models-chips").querySelectorAll(".model-check").forEach(button=>button.disabled=this.busy);
    },
    bindWizard() {
      const search = this.el("prov-chooser-search");
      search.addEventListener("input", () => this.renderChooser());
      search.addEventListener("keydown", event => {
        if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); this.el("provider-chooser-groups").querySelector?.("button")?.click(); }
        if (event.key === "Escape") { event.preventDefault(); this.closeChooser(true); }
      });
      this.el("btn-prov-duplicate").addEventListener("click", () => this.duplicateProvider());
      const url = this.el("prov-url-input");
      const key = this.el("prov-key-input");
      key.addEventListener("input", () => { this.keyCleared = false; this.keyEndpoint = url.value.trim().replace(/\/+$/, ""); });
      url.addEventListener("input", () => this.guardDraftKey());
      url.addEventListener("paste", () => setTimeout(() => this.applyEndpoint(), 0));
      url.addEventListener("change", () => this.applyEndpoint());
      this.el("prov-id-input").addEventListener("input", () => { this.idAuto = false; });
      for (const id of ["prov-url-input", "prov-key-input"]) this.el(id).addEventListener("input", () => this.scheduleDiscovery());
      for (const id of ["prov-api-select", "prov-auth-select"]) this.el(id).addEventListener("change", () => this.scheduleDiscovery());
      this.el("btn-prov-back").addEventListener("click", () => this.backToProviders());
      this.setProviderView("list");
    },
    // Like PI-Desktop: a plain list with one prominent "Add provider" button;
    // choosing a row or adding opens the editor in place of the list.
    setProviderView(view) {
      const pane = this.el("pane-providers");
      this.providerView = view;
      pane.classList.toggle("is-list", view === "list");
      pane.classList.toggle("is-editing", view !== "list");
      if (this.tab === "providers") pane.parentElement?.scrollTo?.(0, 0);
    },
    openProvider(provider) {
      if (!this.edit(provider)) return false;
      this.setProviderView("editor");
      return true;
    },
    backToProviders(force = false) {
      if (this.busy || (!force && !this.canDiscard())) return false;
      this.closeChooser();
      this.edit(null, true);
      this.setProviderView("list");
      return true;
    },
    openChooser() {
      if (this.busy || !this.edit(null)) return false;
      this.idAuto = true;
      this.el("pane-providers").classList.add("is-choosing");
      this.el("pane-providers").querySelector?.(".provider-detail")?.classList.add("is-choosing");
      this.el("provider-chooser").hidden = false;
      this.el("prov-chooser-search").value = "";
      this.el("provider-editing-label").textContent = this.text("添加服务商", "Add provider");
      this.setProviderView("editor");
      this.renderChooser();
      this.focusChooser();
      return true;
    },
    // The settings dialog takes focus when it opens; land on search after that.
    focusChooser() {
      setTimeout(() => { if (this.el("provider-chooser").hidden === false) this.el("prov-chooser-search").focus?.(); }, 0);
    },
    closeChooser(cancel = false) {
      this.el("pane-providers").classList.remove("is-choosing");
      this.el("pane-providers").querySelector?.(".provider-detail")?.classList.remove("is-choosing");
      this.el("provider-chooser").hidden = true;
      if (cancel) this.backToProviders(true);
    },
    renderChooser() {
      const box = this.el("provider-chooser-groups"), query = this.el("prov-chooser-search").value.toLowerCase().trim(), english = this.options.language() === "en";
      box.replaceChildren();
      const presets = window.BotsTeamProviderPresets || [];
      const matches = preset => !query || `${preset.name} ${preset.id} ${(preset.aliases || []).join(" ")} ${preset.baseUrl}`.toLowerCase().includes(query);
      const tile = (title, detail, onClick, extra = "") => {
        const button = node("button", "provider-chooser-tile" + extra);
        button.type = "button"; button.disabled = this.busy;
        button.append(node("span", "provider-chooser-name", title), node("span", "provider-chooser-detail", detail));
        button.addEventListener("click", onClick);
        return button;
      };
      let shown = this.subscriptionTiles?.(box, query, tile) || 0; // web/provider-subscriptions.js
      shown += this.antigravityTiles?.(box, query, tile) || 0; // web/provider-antigravity.js
      shown += this.workBuddyTiles?.(box, query, tile) || 0;
      for (const [key, zh, en] of groups) {
        const items = presets.filter(preset => preset.group === key && matches(preset));
        if (!items.length) continue;
        const section = node("section", "provider-chooser-group"), grid = node("div", "provider-chooser-grid");
        section.appendChild(node("h5", "", english ? en : zh));
        for (const preset of items) {
          const name = displayName(preset, english);
          grid.appendChild(tile(name, (parseURL(preset.baseUrl)?.host || preset.baseUrl) + " · " + (protocolNames[preset.api] || preset.api), () => this.chooseService(preset)));
          shown++;
        }
        section.appendChild(grid); box.appendChild(section);
      }
      const custom = node("section", "provider-chooser-group"), grid = node("div", "provider-chooser-grid");
      custom.appendChild(node("h5", "", this.text("其他", "Other")));
      grid.appendChild(tile(this.text("自定义地址", "Custom endpoint"), this.text("任意 OpenAI / Anthropic / Gemini 兼容地址；可直接粘贴完整接口 URL", "Any OpenAI-, Anthropic- or Gemini-compatible URL; paste a full endpoint URL"), () => this.chooseService(null), " is-custom"));
      custom.appendChild(grid);
      if (!shown && query) custom.prepend(node("p", "field-hint", this.text("没有匹配的服务商，可以用自定义地址。", "No matching service. Use a custom endpoint.")));
      box.appendChild(custom);
    },
    uniqueProviderID(base) {
      const root = slug(base) || "provider", taken = new Set(this.providers.map(provider => provider.id));
      if (!taken.has(root)) return root;
      for (let n = 2; ; n++) if (!taken.has(`${root}-${n}`)) return `${root}-${n}`;
    },
    chooseService(preset) {
      this.closeChooser();
      if (preset) this.applyPreset(preset.id);
      this.idAuto = true;
      this.el("prov-id-input").value = preset ? this.uniqueProviderID(preset.id) : "";
      this.providerNext();
      this.el("provider-editing-label").textContent = preset ? displayName(preset, this.options.language() === "en") : this.text("自定义服务 · 未保存", "Custom service · unsaved");
      this.dirty = true;
      const needsKey = preset && preset.group !== "local";
      this.feedback(preset ? (needsKey ? this.text("粘贴 API Key，模型会自动获取。", "Paste the API key; models load automatically.") : this.text("正在连接本地服务…", "Connecting to the local service…")) : this.text("粘贴 Base URL 或完整接口地址，再填 API Key。", "Paste the base URL or full endpoint URL, then the API key."));
      (needsKey ? this.el("prov-key-input") : this.el("prov-url-input")).focus?.();
      if (preset && !needsKey) this.autoDiscover();
    },
    guardDraftKey() {
      const key = this.el("prov-key-input"), endpoint = this.el("prov-url-input").value.trim().replace(/\/+$/, "");
      if (!key.value || endpoint === this.keyEndpoint) return;
      key.value = ""; key.type = "password";
      this.el("btn-prov-toggle-key").setAttribute("aria-pressed", "false");
      this.keyCleared = true; this.lastDiscovery = "";
      this.clearInference();
    },
    applyEndpoint() {
      this.guardDraftKey();
      const input = this.el("prov-url-input"), found = detectEndpoint(input.value, window.BotsTeamProviderPresets || []);
      if (!found) return;
      const notes = [];
      if (found.schemed) { input.value = found.baseUrl; notes.push(this.text(`已补全 ${found.baseUrl.split("://")[0]}://`, `added ${found.baseUrl.split("://")[0]}://`)); }
      if (found.trimmed) { input.value = found.baseUrl; notes.push(this.text("已去掉接口路径", "endpoint path removed")); }
      if (found.api && found.api !== this.el("prov-api-select").value) { this.setChoice("prov-api-select", found.api); this.renderProtocolHint(); }
      if (found.api) notes.push(this.text(`已识别协议：${protocolNames[found.api]}`, `Detected protocol: ${protocolNames[found.api]}`));
      if (!this.selected && this.idAuto !== false) {
        this.el("prov-id-input").value = this.uniqueProviderID(found.preset?.id || hostName(found.baseUrl));
        if (found.preset) notes.push(this.text(`识别为 ${found.preset.name}`, `Recognised as ${displayName(found.preset, true)}`));
      }
      if (notes.length) this.el("provider-protocol-hint").textContent = notes.join(" · ");
      this.providerNext();
      this.dirty = true;
      this.scheduleDiscovery();
    },
    discoverySignature() {
      const draft = this.draft();
      return JSON.stringify([draft.api, draft.baseUrl, draft.apiKey, draft.authHeader ?? null, this.selected || ""]);
    },
    scheduleDiscovery() {
      clearTimeout(this.discoveryTimer);
      this.discoveryTimer = setTimeout(() => this.autoDiscover(), AUTO_DISCOVERY_MS);
    },
    // Quiet automatic fetch: never locks the form, never reports half-typed input.
    async autoDiscover() {
      clearTimeout(this.discoveryTimer);
      if (this.busy || this.keyCleared) return;
      const draft = this.draft();
      if (!parseURL(draft.baseUrl) || !draft.id) return;
      const saved = this.selected && this.providers.find(provider => provider.id === this.selected);
      if (!draft.apiKey && !isLocal(draft.baseUrl) && !(saved?.apiKey && saved.baseUrl.replace(/\/+$/, "") === draft.baseUrl.replace(/\/+$/, "") && saved.api === draft.api)) return;
      const signature = this.discoverySignature();
      if (signature === this.lastDiscovery) return;
      try { this.validate(draft); } catch { return; }
      this.lastDiscovery = signature;
      await this.discover({ auto: true, signature });
    },
    duplicateProvider() {
      const source = this.providers.find(provider => provider.id === this.selected);
      if (!source || this.busy || !this.edit(null)) return;
      this.idAuto = false;
      this.el("prov-id-input").value = this.uniqueProviderID(`${source.id}-copy`);
      this.setChoice("prov-api-select", source.api);
      this.el("prov-url-input").value = source.baseUrl;
      if (source.api === "anthropic-messages") this.setChoice("prov-auth-select", source.authHeader === true ? "bearer" : "default");
      this.models = JSON.parse(JSON.stringify(source.models || []));
      this.catalog = JSON.parse(JSON.stringify(this.models));
      this.editingModelId = this.models[0]?.id || "";
      this.el("prov-key-input").placeholder = this.text("填写这个副本要用的 API Key", "API key for this copy");
      this.el("provider-editing-label").textContent = this.text(`${source.id} 的副本 · 未保存`, `Copy of ${source.id} · unsaved`);
      this.renderProtocolHint(); this.renderModels(); this.dirty = true;
      this.feedback(this.text("已复制地址、协议和模型设置（不含密钥）。", "Copied the endpoint, protocol and model settings (not the key)."));
      this.el("prov-key-input").focus?.();
    }
  };

  window.BotsTeamProviderWizard = Object.freeze({ methods, detectEndpoint, recommend, friendlyError, hostName, isLocal });
})();
