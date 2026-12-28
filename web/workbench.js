// Real project files and sandboxed web previews. Never render model HTML in the app origin.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  const windowsRoot = root => /^(?:[A-Za-z]:[\\/]|\\\\)/.test(root);
  function localPath(value, root = "") { // Windows roots (C:\…, \\server\…): native "\" paths, case-insensitive root; POSIX rules unchanged.
    let path, win = windowsRoot(root);
    try { path = decodeURIComponent(value); } catch { return null; }
    path = path.split("#")[0];
    // Bots often link host files as file:///abs/path (or file:///C:/…); only the local-host form, still root-confined below.
    if (/^file:\/\/(?:localhost)?\//i.test(path)) { path = path.replace(/^file:\/\/(?:localhost)?/i, ""); if (win && /^\/[A-Za-z]:\//.test(path)) path = path.slice(1); }
    const base = (win ? root.replace(/\\/g, "/") : root || "").replace(win ? /\/+$/ : /\/$/, "");
    if (win) path = path.replace(/\\/g, "/"); if (root && (win ? path.toLowerCase().startsWith(base.toLowerCase() + "/") : path.startsWith(base + "/"))) path = path.slice(base.length + 1);
    path = path.replace(/^(\.\/)+/, "");
    if (!path || path.startsWith("/") || /[\\?\x00-\x1f]/.test(path) || (win && path.includes(":")) || /^[a-z][a-z\d+.-]*:/i.test(path) || path.split("/").some(part => part === "..")) return null;
    return path;
  }
  function sanitizeUrl(raw) {
    if (!raw || typeof raw !== "string") return null;
    let url = raw.replace(/[.,;:)>\]"']+$/, "");
    if (url.includes("0.0.0.0")) url = url.replace("0.0.0.0", "localhost");
    return url;
  }
  function extractWebUrl(text) {
    if (!text || typeof text !== "string") return null;
    const md = text.match(/\[[^\]\n]+\]\((https?:\/\/(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\d+\.\d+\.\d+\.\d+)[^\s)<>"']*)\)/i);
    if (md) return sanitizeUrl(md[1]);
    const bare = text.match(/https?:\/\/(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\d+\.\d+\.\d+\.\d+)(?::\d+)?(?:\/[^\s)\]>"'*,]*)?/i);
    if (bare) return sanitizeUrl(bare[0]);
    const anyWeb = text.match(/\[[^\]\n]+\]\((https?:\/\/[^\s)<>"']+)\)/i);
    if (anyWeb) return sanitizeUrl(anyWeb[1]);
    return null;
  }
  function isWebUrl(value) {
    if (!value || typeof value !== "string") return false;
    const v = value.trim();
    return /^https?:\/\/[^\s<>'\"]+$/i.test(v);
  }
  // In a remote SSH project localhost means the SSH host, not this computer.
  function isLoopbackUrl(value) {
    try {
      const url = new URL(value);
      return (url.protocol === "http:" || url.protocol === "https:") && (url.hostname === "localhost" || /^127\./.test(url.hostname) || url.hostname === "[::1]");
    } catch { return false; }
  }
  // Markdown → DOM. The vendored marked lexer (web/vendor/marked.umd.js) only
  // tokenizes; every node is built with createElement/textContent, raw HTML stays
  // literal text. Web links keep native link semantics; left-click stays in-app.
  // Raw HTML rules are disabled at the lexer, so "<tag>" stays inline text and
  // cannot swallow the following lines as a CommonMark HTML block.
  let markedLexer = () => {
    const lib = (typeof window !== "undefined" && window.marked) || globalThis.marked;
    if (typeof lib?.Lexer !== "function" || typeof lib?.Tokenizer !== "function") return null;
    class NoHTML extends lib.Tokenizer { html() { return undefined; } tag() { return undefined; } }
    const lex = text => new lib.Lexer({gfm: true, breaks: true, tokenizer: new NoHTML()}).lex(text);
    markedLexer = () => lex; return lex;
  };
  const ENTITIES = {amp:"&",lt:"<",gt:">",quot:"\"","#39":"'","#x27":"'",nbsp:"\u00a0"};
  const decode = value => String(value || "").replace(/&(amp|lt|gt|quot|#39|#x27|nbsp);/g, (_, name) => ENTITIES[name]);
  const downloadableArtifact = path => /\.(?:apk|aab|ipa|dmg|exe|msi|zip|7z|jar|deb|rpm|tgz|tar(?:\.gz|\.xz)?)$/i.test(path || "");
  const {mode:artifactMode, manager:fileManager} = window.BotsTeamFileActions;
  // Recognize one explicit remote-to-local copy hint, never parse or execute shell.
  function scpSource(value) {
    const match = /^scp[ \t]+(?:-P[ \t]+([0-9]{1,5})[ \t]+)?([a-zA-Z0-9_][a-zA-Z0-9_.-]*)@(\[[a-fA-F0-9:.]+\]|[a-zA-Z0-9][a-zA-Z0-9.-]*):(\/[^\s`"'<>|;&$(){}*?\[\]\\#%]+)[ \t]+\.\/?$/.exec(value);
    const port = Number(match?.[1] || 22);
    if (!match || value.length > 4096 || port < 1 || port > 65535) return null;
    return {user: match[2], host: match[3].replace(/^\[|\]$/g, "").toLowerCase(), port, path: match[4]};
  }
  function matchesSSHSource(source, connection) {
    const label = /^([^@]+)@(.+):([0-9]+)$/.exec(connection?.profile_label || "");
    return !!label && label[1] === source?.user && label[2].toLowerCase() === source?.host?.toLowerCase() && Number(label[3]) === source?.port;
  }
  // Link exact indexed project files only, optionally with :line[:column].
  function fileReference(raw, options) {
    if (!options.files?.size || typeof raw !== "string" || !raw || raw.length > 4096 ||
        (!/[./]/.test(raw) && !(raw.includes("\\") && windowsRoot(options.root)))) return null;
    const value = raw.trim(), stripped = value.match(/^(.+?):\d+(?::\d+)?$/)?.[1];
    for (const candidate of stripped ? [value, stripped] : [value]) {
      const path = localPath(candidate, options.root);
      if (path && options.files.has(path)) return path;
    }
    return null;
  }
  // Right-click opens the desktop file menu (preview / Finder / default app / copy path).
  function attachFileMenu(button, path, options) {
    const owner = window.workbench, ownerProject = owner?.options?.project?.()?.id, ownerScope = JSON.stringify(owner?.options?.browserContext?.() || {});
    button.addEventListener("contextmenu", event => {
      const openMenu = options.fileMenu || (window.webkit?.messageHandlers?.fileLinkMenu && owner?.openFileMenu ? value => owner.openFileMenu(value) : null);
      if (!openMenu) return;
      event.preventDefault();
      if (button.isConnected === false || (owner && !options.fileMenu && (ownerProject !== owner.options.project()?.id || ownerScope !== JSON.stringify(owner.options.browserContext?.() || {})))) return;
      openMenu(path);
    });
  }
  function fileButton(parent, label, path, options, code = false) {
    const exists = !options.files || options.files.has(path);
    const button = node("button", "message-file-link" + (exists ? "" : " is-missing"));
    if (code) button.appendChild(node("code", "", label)); else button.textContent = label;
    button.type = "button"; button.dataset.artifactPath = path;
    button.title = exists ? path : (options.english ? `File not found: ${path}` : `文件未找到：${path}`);
    button.addEventListener("click", () => options.open?.(path));
    if (exists) attachFileMenu(button, path, options);
    parent.appendChild(button);
  }
  function fileText(parent, text, options) {
    if (!options.files?.size) { parent.appendChild(node("span", "", text)); return; }
    const pattern = /[^\s`<>"'()[\]{}，。；：、！？（）《》“”‘’「」]+/g;
    let match, offset = 0;
    while ((match = pattern.exec(text))) {
      const token = match[0].replace(/[.,;:!?]+$/, ""), path = fileReference(token, options);
      if (!path) continue;
      if (match.index > offset) parent.appendChild(node("span", "", text.slice(offset, match.index)));
      fileButton(parent, token, path, options);
      offset = match.index + token.length;
    }
    if (offset < text.length) parent.appendChild(node("span", "", text.slice(offset)));
  }
  function codeSpan(parent, text, options) {
    if (artifactButton(parent, text, text, options, true)) return;
    const path = fileReference(text, options);
    if (path) fileButton(parent, text, path, options, true); else parent.appendChild(node("code", "", text));
  }
  function artifactButton(parent, label, href, options, code = false, source = null) {
    const path = localPath(href, options.root);
    if (!path || !downloadableArtifact(path) || !options.download) return false;
    // One download control per artifact per message; later mentions stay plain links.
    if (options.artifactsSeen?.has(path)) return false;
    options.artifactsSeen?.add(path);
    const button = node("button", "message-file-link message-download-link" + (label ? " has-label" : ""));
    button.type = "button"; button.dataset.artifactPath = path;
    const mode = options.artifactMode || "ssh", reveal = mode === "reveal";
    const action = reveal ? (options.english ? `Show in ${fileManager(true)}` : `在 ${fileManager(false)} 中显示`) : (options.english ? "Download" : "下载");
    button.title = reveal ? `${action}: ${path}` : mode === "ssh" ? (options.english ? `Download from SSH to this device: ${path}` : `从 SSH 主机下载到本机：${path}`) : (options.english ? `Download to this device: ${path}` : `下载到此设备：${path}`);
    if (label) button.appendChild(node(code ? "code" : "span", "", label));
    // A labelled link already says what it is ("Download the APK"); add only the icon.
    const caption = node("span", "message-download-label", label ? (reveal ? "↗" : "↓") : `${reveal ? "↗" : "↓"} ${action}`);
    if (label) caption.setAttribute("aria-hidden", "true"), button.setAttribute("aria-label", `${label} · ${action}`);
    const status = node("span", "message-download-status"); status.hidden = true; status.setAttribute("role", "status");
    button.appendChild(caption);
    button.addEventListener("click", async () => {
      if (button.isConnected === false || button.disabled) return;
      button.disabled = true; button.setAttribute("aria-busy", "true"); status.hidden = true;
      const idle = caption.textContent; caption.textContent = label ? "…" : options.english ? "Checking…" : "检查中…";
      try {
        const result = await options.download(path, source);
        if (result?.error) { status.textContent = result.error; status.hidden = false; }
      } catch (error) { status.textContent = error.message || String(error); status.hidden = false; }
      finally { button.disabled = false; button.setAttribute("aria-busy", "false"); caption.textContent = idle; }
    });
    attachFileMenu(button, path, options);
    parent.append(button, status); return true;
  }
  function artifactText(parent, text, options) {
    if (!options.download) { fileText(parent, text, options); return; }
    const pattern = /[^\s`<>"'()[\]，。；：]+?\.(?:apk|aab|ipa|dmg|exe|msi|zip|7z|jar|deb|rpm|tgz|tar(?:\.gz|\.xz)?)(?=$|[\s，。；,.;:!?）)\]])/gi;
    let match, offset = 0;
    while ((match = pattern.exec(text))) {
      if (match.index > offset) fileText(parent, text.slice(offset, match.index), options);
      if (!artifactButton(parent, match[0], match[0], options)) fileText(parent, match[0], options);
      offset = pattern.lastIndex;
    }
    if (offset < text.length) fileText(parent, text.slice(offset), options);
  }
  function codeDownloads(parent, text, options) {
    if (!options.download) return;
    const seen = new Set();
    // Standalone paths or the narrow scp hint above. Its host is verified on click.
    // Keep pre/code untouched so copying still gives the original, not a new command.
    for (const line of text.split("\n")) {
      const command = options.sshAuthority ? scpSource(line.trim()) : null, value = command?.path || line.trim(), path = localPath(value, options.root);
      const key = command ? JSON.stringify([path, command.user, command.host, command.port]) : path;
      if (!path || /[\s`"'<>|;&$(){}]/.test(value) || seen.has(key)) continue;
      const actions = node("p"), source = command ? {user: command.user, host: command.host, port: command.port} : null;
      if (artifactButton(actions, "", value, options, false, source)) { parent.appendChild(actions); seen.add(key); }
    }
  }
  function linkButton(parent, label, href, options) {
    if (artifactButton(parent, label, href, options)) return;
    const path = localPath(href, options.root);
    if (path) { fileButton(parent, label, path, options); return; }
    if (isWebUrl(href)) {
      const url = href.trim(), button = node("a", "message-file-link message-web-link", label);
      button.href = url; button.rel = "noopener noreferrer"; button.dataset.webUrl = url; button.title = label === url ? url : `${label} · ${url}`;
      const owner=window.workbench, ownerProject=owner?.options?.project?.()?.id, ownerScope=JSON.stringify(owner?.options?.browserContext?.()||{});
      button.addEventListener("click", event => { event?.preventDefault?.(); if (options.openUrl) options.openUrl(url); else if (options.open) options.open(url); });
      button.addEventListener("contextmenu", event => {
        const openMenu = options.openUrlMenu || (window.webkit?.messageHandlers?.webLinkMenu && owner?.openLinkMenu ? value => owner.openLinkMenu(value) : null);
        if (openMenu) {
          event.preventDefault();
          if (button.isConnected === false || (owner && (ownerProject !== owner.options.project()?.id || ownerScope !== JSON.stringify(owner.options.browserContext?.()||{})))) return;
          openMenu(url);
        }
      });
      parent.appendChild(button); return;
    }
    parent.appendChild(node("span", "", label === href ? label : `${label} (${href})`));
  }
  function renderInline(parent, tokens, options) {
    for (const token of tokens || []) {
      switch (token.type) {
        case "strong": case "em": case "del": { const el = node(token.type === "del" ? "del" : token.type === "em" ? "em" : "strong"); renderInline(el, token.tokens, options); parent.appendChild(el); break; }
        case "codespan": codeSpan(parent, decode(token.text), options); break;
        case "br": parent.appendChild(node("br")); break;
        case "link": {
          const label = decode(token.text), href = String(token.href || "");
          // Autolinked bare URLs stop at the first non-ASCII character, so a URL
          // followed by Chinese punctuation/text does not swallow it.
          const bare = label === href && /[^\x00-\x7f]/.test(href) ? href.search(/[^\x00-\x7f]/) : -1;
          if (bare > 0) { linkButton(parent, href.slice(0, bare), href.slice(0, bare), options); parent.appendChild(node("span", "", href.slice(bare))); }
          else linkButton(parent, label || href, href, options);
          break;
        }
        case "image": { const alt = decode(token.text) || String(token.href || ""); linkButton(parent, alt, String(token.href || ""), options); break; }
        case "checkbox": parent.appendChild(node("span", "message-task-box" + (token.checked ? " is-checked" : ""), token.checked ? "☑" : "☐")); break;
        case "text": if (token.tokens?.length) renderInline(parent, token.tokens, options); else artifactText(parent, decode(token.text), options); break;
        case "escape": parent.appendChild(node("span", "", decode(token.text))); break;
        default: parent.appendChild(node("span", "", decode(token.raw ?? token.text ?? ""))); // html and unknown: literal text
      }
    }
  }
  function codeCopy(parent, code, options) {
    const bar = node("div", "message-code-toolbar"), button = node("button", "message-code-copy", options.english ? "Copy code" : "复制代码");
    button.type = "button"; button.setAttribute("aria-live", "polite");
    button.addEventListener("click", async () => {
      if (button.disabled || button.isConnected === false) return;
      button.disabled = true;
      try {
        if (!navigator.clipboard?.writeText) throw new Error("Clipboard unavailable");
        await navigator.clipboard.writeText(code.textContent);
        button.textContent = options.english ? "Copied" : "已复制";
      } catch { button.textContent = options.english ? "Copy failed · retry" : "复制失败 · 重试"; }
      finally { button.disabled = false; }
    });
    bar.appendChild(button); parent.appendChild(bar);
  }
  function renderBlocks(parent, tokens, options) {
    for (const token of tokens || []) {
      switch (token.type) {
        case "space": case "def": break;
        case "paragraph": { const p = node("p"); renderInline(p, token.tokens, options); parent.appendChild(p); break; }
        case "heading": { const h = node(token.depth <= 1 ? "h3" : token.depth === 2 ? "h4" : "h5"); renderInline(h, token.tokens, options); parent.appendChild(h); break; }
        case "code": {
          const text = String(token.text || ""), pre = node("pre", "message-code"), code = node("code", "", text);
          if (token.lang) pre.dataset.lang = String(token.lang).split(/\s/)[0];
          codeCopy(parent, code, options); pre.appendChild(code); parent.appendChild(pre); codeDownloads(parent, text, options); break;
        }
        case "blockquote": { const quote = node("blockquote"); renderBlocks(quote, token.tokens, options); parent.appendChild(quote); break; }
        case "hr": parent.appendChild(node("hr")); break;
        case "list": {
          const list = node(token.ordered ? "ol" : "ul");
          if (token.ordered && Number(token.start) > 1) list.setAttribute("start", String(token.start));
          if (token.items?.some(item => item.task)) list.className = "message-task-list";
          for (const item of token.items || []) {
            const li = node("li");
            // Tight items hold inline text tokens; loose items hold paragraphs/blocks.
            for (const child of item.tokens || []) {
              if (child.type === "text" || child.type === "checkbox") renderInline(li, [child], options);
              else renderBlocks(li, [child], options);
            }
            list.appendChild(li);
          }
          parent.appendChild(list); break;
        }
        case "table": {
          const wrap = node("div", "message-table-wrap"), table = node("table"), head = node("thead"), body = node("tbody"), headRow = node("tr");
          const cell = (tag, value, index) => { const el = node(tag); const align = token.align?.[index]; if (align) el.dataset.align = align; renderInline(el, value.tokens, options); return el; };
          (token.header || []).forEach((value, index) => headRow.appendChild(cell("th", value, index)));
          head.appendChild(headRow);
          for (const row of token.rows || []) { const tr = node("tr"); row.forEach((value, index) => tr.appendChild(cell("td", value, index))); body.appendChild(tr); }
          table.append(head, body); wrap.appendChild(table); parent.appendChild(wrap); break;
        }
        case "text": { const p = node("p"); if (token.tokens?.length) renderInline(p, token.tokens, options); else p.textContent = decode(token.text); parent.appendChild(p); break; }
        default: if (String(token.raw || "").trim()) parent.appendChild(node("p", "", String(token.raw).trim())); // html blocks: literal text
      }
    }
  }
  function renderMessage(container, text, options = {}) {
    const next = node("div"), lex = markedLexer();
    options = {...options, artifactsSeen: new Set()};
    let tokens = null;
    if (lex) { try { tokens = lex(String(text || "")); } catch { /* literal fallback */ } }
    if (tokens && window.BotsTeamMarkdownDOM?.render) { window.BotsTeamMarkdownDOM.render(container, next, tokens, options, (parent, token) => renderBlocks(parent, [token], options)); return; }
    if (tokens) renderBlocks(next, tokens, options); else renderLines(next, text, options);
    if (window.BotsTeamMarkdownDOM) window.BotsTeamMarkdownDOM.commit(container, next, options);
    else container.replaceChildren(...next.children);
  }
  // Fallback when the vendored lexer is unavailable: the previous line renderer.
  function renderLines(container, text, options = {}) {
    const inline = (parent, value) => {
      const pattern = /\[([^\]\n]+)\]\(([^)\n]+)\)|(https?:\/\/[^\s<>()"']+)|`([^`\n]+)`|\*\*([^*\n]+)\*\*/g;
      let match, offset = 0;
      while ((match = pattern.exec(value))) {
        if (match.index > offset) artifactText(parent, value.slice(offset, match.index), options);
        if (match[1]) linkButton(parent, match[1], match[2], options);
        else if (match[3]) linkButton(parent, match[3].trim(), match[3].trim(), options);
        else if (match[4]) codeSpan(parent, match[4], options);
        else parent.appendChild(node("strong", "", match[5]));
        offset = pattern.lastIndex;
      }
      if (offset < value.length) artifactText(parent, value.slice(offset), options);
    };
    const lines = String(text || "").split("\n"); let code = null, list = null;
    for (const line of lines) {
      if (/^\s*```/.test(line)) {
        list = null;
        if (code) { codeDownloads(container, code.textContent, options); code = null; } else { const pre = node("pre", "message-code"); code = node("code"); codeCopy(container, code, options); pre.appendChild(code); container.appendChild(pre); }
        continue;
      }
      if (code) { code.textContent += line + "\n"; continue; }
      if (!line.trim()) { list = null; continue; }
      const bullet = line.match(/^\s*(?:[-*]|\d+\.)\s+(.+)/);
      if (bullet) { if (!list) { list = node("ul"); container.appendChild(list); } const item = node("li"); inline(item, bullet[1]); list.appendChild(item); continue; }
      list = null;
      const heading = line.match(/^#{1,6}\s+(.+)/), paragraph = node(heading ? "h4" : "p");
      inline(paragraph, heading ? heading[1] : line); container.appendChild(paragraph);
    }
    if (code) codeDownloads(container, code.textContent, options);
  }
  const TABS = ["preview", "files", "member"];
  class Workbench {
    constructor(options) { this.options = options; this.sequence = 0; this.projectID = ""; this.files = new Set(); this.filesLoaded = false; this.previewPath = ""; this.tab = "preview"; this.inspectedTaskID = null; this.activity = options.activity ? null : (window.BotsTeamActivity ? new window.BotsTeamActivity.Projection() : null); }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    messageOptions(english=this.options.language()==="en") {
      const projectID=this.options.project()?.id;
      const project=this.options.project(), scope=JSON.stringify(this.options.browserContext?.()||{}), current=()=>projectID===this.options.project()?.id&&scope===JSON.stringify(this.options.browserContext?.()||{});
      return {english,root:window.BotsTeamWorkspace.root(project),artifactMode:artifactMode(project),sshAuthority:window.BotsTeamWorkspace.isRemote(project)?project.workspace.authority_id:"",files:this.filesLoaded?this.files:null,version:`${projectID}:${scope}:${this.filesVersion||0}`,open:path=>{if(current())this.openArtifact(path);},openWrittenFile:window.BotsTeamWorkspace.has(project)?path=>{if(current())this.options.openFile(path);}:null,download:window.BotsTeamWorkspace.has(project)&&this.options.download?(path,source)=>{if(current())return this.options.download(path,source);}:null,openUrl:url=>{if(current())this.navigate(url);},revealBrowser:this.nativeBrowser?()=>{if(current())this.revealBrowser();}:null};
    }
    init() {
      if (window.BotsTeamNativeBrowser?.supported()) {
        this.nativeBrowser = new window.BotsTeamNativeBrowser({ api: this.options.api, context: () => this.options.browserContext?.() || { project_id: this.options.project()?.id || "" }, slot: () => this.el("preview-native-slot"), text: (zh,en) => this.text(zh,en), visible: () => this.el("files-drawer").classList.contains("open") && this.tab === "preview", onState: state => this.nativeState(state),
          pickContext: this.options.pickContext || null, onElementPicked: this.options.elementPicked || null });
        this.nativeBrowser.init();
      }
      for (const tab of TABS) this.el(`workbench-tab-${tab}`)?.addEventListener("click", () => this.select(tab));
      this.el("btn-refresh-files")?.addEventListener("click", this.options.refreshFiles);
      this.el("btn-preview-reload")?.addEventListener("click", () => this.reload());
      this.el("btn-browser-reload")?.addEventListener("click", () => this.reload());
      this.el("btn-browser-back")?.addEventListener("click", () => this.history("back"));
      this.el("btn-browser-forward")?.addEventListener("click", () => this.history("forward"));
      this.el("btn-browser-home")?.addEventListener("click", () => this.home());
      this.el("browser-address-form")?.addEventListener("submit", (e) => {
        e.preventDefault();
        const input = this.el("browser-url-input");
        if (input) this.navigate(input.value);
      });
      this.el("btn-preview-source")?.addEventListener("click", () => { if (this.previewPath) { this.select("files"); this.options.openFile(this.previewPath); } });
      if (window.BotsTeamPreviewServices && this.el("preview-services")) {
        this.services = new window.BotsTeamPreviewServices({ api: this.options.api, project: () => this.options.project(), workspace: () => this.options.workspace?.() || null, isRemote: project => !!window.BotsTeamWorkspace?.isRemote(project), text: (zh, en) => this.text(zh, en), files: () => this.filesLoaded ? this.files : null, navigate: url => this.navigate(url), notice: (message, error) => this.options.notice(message, error), onLayout: () => this.nativeBrowser?.schedule?.() });
        this.services.mount(this.el("preview-services"), this.el("btn-preview-services"));
      }
      this.localize();
    }
    history(action) {
      if (this.nativeBrowser) return this.nativeBrowser.action(action).catch(error => this.options.notice(error.message, true));
      try { this.el("preview-frame")?.contentWindow?.history[action](); } catch { /* Cross-origin web fallback. */ }
    }
    syncBrowserContext() {
      if (!this.nativeBrowser) return;
      const key = JSON.stringify(this.options.browserContext?.() || { project_id: this.options.project()?.id || "" });
      if (key === this.nativeContextKey) return this.nativeBrowser.pending;
      this.nativeContextKey = key; this.nativeReady = false; this.sequence++;
      return this.nativeBrowser.sync().then(() => { if (key !== this.nativeContextKey) return; this.nativeReady = true; if (this.filesLoaded) this.setFiles([...this.files]); });
    }
    nativeState(state) {
      const hasPage = !!state?.url && state.url !== "about:blank";
      if (!state) this.previewPath = "";
      else if (hasPage && state.url !== this.nativeFileURL) { this.previewPath = state.url; this.nativeFileURL = ""; }
      this.el("preview-frame").hidden = true;
      this.el("preview-native-slot").hidden = !hasPage;
      this.el("preview-empty").hidden = hasPage;
      this.el("preview-path").textContent = this.previewPath;
      if (document.activeElement !== this.el("browser-url-input")) this.el("browser-url-input").value = this.previewPath;
      this.el("btn-browser-back").disabled = !state?.can_go_back;
      this.el("btn-browser-forward").disabled = !state?.can_go_forward;
      this.el("btn-preview-source").disabled = !this.previewPath || isWebUrl(this.previewPath);
    }
    localize() {
      for (const [tab, zh, en] of [["preview", "浏览器", "Browser"], ["files", "文件", "Files"], ["member", "成员详情", "Member"], ["side", "旁问", "Side chat"]]) { const b = this.el(`workbench-tab-${tab}`); if (b) b.textContent = this.text(zh, en); }
      const urlInput = this.el("browser-url-input"); if (urlInput) urlInput.placeholder = this.text("输入 http://localhost:3000 或文件路径", "Enter http://localhost:3000 or file path");
      const btnBack = this.el("btn-browser-back"); if (btnBack) btnBack.title = this.text("后退", "Back");
      const btnFwd = this.el("btn-browser-forward"); if (btnFwd) btnFwd.title = this.text("前进", "Forward");
      const btnRel = this.el("btn-browser-reload"); if (btnRel) btnRel.title = this.text("刷新", "Reload");
      const btnHome = this.el("btn-browser-home"); if (btnHome) btnHome.title = this.text("主页", "Home");
      const btnGo = this.el("btn-browser-go"); if (btnGo) btnGo.title = this.text("前往", "Go");
      const memberEmpty = this.el("workbench-member-empty"); if (memberEmpty) memberEmpty.textContent = this.text("点击流水线、成员栏或主对话中的 Bot，即可在此查看子任务目标、验收、执行工具和交付成果。", "Click a Bot in the pipeline, member rail or conversation to inspect its brief, tools, and deliverables here.");
      const jump = this.el("btn-member-latest"); if (jump) jump.textContent = this.text("最新步骤 ↓", "Latest steps ↓");
      this.el("preview-security-note").textContent = this.text("浏览器环境 · 支持本地服务调试、实时页面浏览与隔离脚本运行", "Browser environment · supports local dev servers, live web browsing, and sandboxed scripts");
      this.el("preview-empty").textContent = this.text("在地址栏输入网址或端口（如 localhost:3000），在文件列表打开 HTML/SVG/图片/PDF，或用右上角「服务」启动并打开开发服务器。SSH 项目的 localhost 指远端主机。", "Enter a URL or port (e.g. localhost:3000), open an HTML/SVG/image/PDF from Files, or start a dev server from Service (top right). In SSH projects localhost means the remote host.");
      this.el("btn-preview-source").textContent = this.text("源码", "Source");
      const services = this.el("btn-preview-services"); if (services) { services.title = this.text("预览服务与端口", "Preview service & ports"); services.setAttribute("aria-label", services.title); }
      this.services?.render();
    }
    open() { if (this.options.layout) this.options.layout.setOpen(true); else { this.el("files-drawer").classList.add("open"); this.el("btn-context-files").setAttribute("aria-expanded", "true"); } } revealBrowser() { if (this.nativeBrowser) { this.open(); this.select("preview"); this.nativeBrowser.schedule?.(); } } // shows this chat's page; never navigates
    // Element picker hooks for the app: context() -> { draftKey, canSend, navigation, reason? };
    // handler(sample, { draftKey, navigation, scope }) -> ReviewComments.addElement() result.
    setPickContext(fn) { this.nativeBrowser?.setPickContext(fn); }
    onElementPicked(fn) { this.nativeBrowser?.onElementPicked(fn); }
    cancelPick() { this.nativeBrowser?.cancelPick(); }
    // A draft element chip was clicked: show this chat's page; say so if it moved on.
    revealElement(item) {
      if (!this.nativeBrowser) return false;
      this.revealBrowser();
      let current = "";
      try { const url = new URL(this.nativeBrowser.state?.url || ""); current = url.origin + url.pathname; } catch { /* no page */ }
      const same = !!item?.sample?.page_url && current === item.sample.page_url;
      if (!same) this.options.notice(this.text("页面已变化，无法定位；发送内容按采样时为准。", "The page has changed and the element can't be located; the message uses the sampled data."));
      return same;
    }
    // The side-chat tab exists only while this chat has one and is never saved in the layout.
    // content: its element, or null to remove the tab. Removing returns whether the reader had
    // it selected; pass that back as `selected` when the chat is shown again.
    setSidePane(content, selected = false) {
      if (!content) {
        const side = this.side; if (!side) return false;
        this.side = null; if (this.tab === "side") this.select(this.beforeSide, false);
        side.button.remove(); side.pane.remove(); return side.selected;
      }
      if (!this.side) {
        const button = node("button"), pane = node("section", "workbench-pane"); button.type = "button";
        button.id = "workbench-tab-side"; pane.id = "workbench-pane-side"; pane.hidden = true;
        for (const [key, value] of [["role", "tab"], ["aria-selected", "false"], ["aria-controls", pane.id]]) button.setAttribute(key, value);
        pane.setAttribute("role", "tabpanel"); pane.setAttribute("aria-labelledby", button.id);
        button.addEventListener("click", () => this.select("side"));
        this.el("workbench-tab-member").after(button); this.el("workbench-pane-member").after(pane);
        this.side = {button, pane, selected: false}; this.localize();
      }
      if (this.side.pane.children[0] !== content) this.side.pane.replaceChildren(content);
      if (selected) this.select("side");
      return true;
    }
    select(tab, persist = true) {
      if (![...TABS, this.side && "side"].includes(tab)) tab = "preview";
      if (tab !== "preview") this.nativeBrowser?.cancelPick();
      if (tab === "side" && this.tab !== "side") this.beforeSide = this.tab;
      if (this.side && persist) this.side.selected = tab === "side";
      this.tab = tab; this.options.syncMemberStream?.();
      if (persist && tab !== "side") this.options.layout?.selectTab(tab);
      for (const key of [...TABS, "side"]) { const b = this.el(`workbench-tab-${key}`); if (b) b.setAttribute("aria-selected", String(key === tab)); const p = this.el(`workbench-pane-${key}`); if (p) p.hidden = key !== tab; }
      const latest = this.el("member-latest-anchor"); if (latest) latest.hidden = tab !== "member";
      if (tab === "member" && this.inspectedTaskID) this.renderMember(this.inspectedTaskID);
    }
    reset(project) {
      this.sequence++; this.projectID = project?.id || ""; this.previewPath = ""; this.files = new Set(); this.filesLoaded = false; this.activity?.clear(); this.memberView = null;
      this.memberScroll?.destroy(); this.memberScroll = null;
      if (this.el("btn-member-latest")) this.el("btn-member-latest").hidden = true;
      this.el("preview-frame").src = "about:blank"; this.el("preview-frame").hidden = true; this.el("preview-empty").hidden = false; this.el("preview-path").textContent = "";
      if (this.el("browser-url-input")) this.el("browser-url-input").value = "";
      this.inspectedTaskID = null; this.el("workbench-member-container")?.replaceChildren(); if (this.el("workbench-member-empty")) this.el("workbench-member-empty").hidden = false;
      this.select(this.options.layout?.tab || "preview", false);
      this.services?.reset();
      if (this.options.layout) this.options.layout.setOpen(!!project && this.options.layout.opened, false);
      else if (project) this.open();
      this.syncBrowserContext();
    }
    // The conversation's workspace selection changed: a local preview from the
    // old workspace must not stay on screen as if it were the new one's.
    workspaceChanged() {
      this.sequence++; this.files = new Set(); this.filesLoaded = false; this.filesVersion = (this.filesVersion || 0) + 1;
      if (this.previewPath && !isWebUrl(this.previewPath)) {
        this.previewPath = ""; this.el("preview-path").textContent = "";
        if (this.el("browser-url-input")) this.el("browser-url-input").value = "";
        this.el("preview-frame").src = "about:blank"; this.el("preview-frame").hidden = true; this.el("preview-empty").hidden = false;
        if (this.nativeBrowser && this.nativeFileURL) { this.nativeFileURL = ""; this.nativeBrowser.action("navigate", { url: "about:blank" })?.catch?.(() => {}); }
      }
      this.services?.reset();
    }
    // Host file actions (Finder/open/download) only name project + path; they
    // cannot carry a workspace selection, so they are refused for a separate workspace.
    hostFileBlocked() {
      const ws = this.options.workspace?.(), view = ws?.viewState();
      if (!view || !view.selector && !view.blocked && !view.pending) return false;
      this.options.notice(view.blocked ? ws.blockedText(view) : ws.reason(view.selector ? "desktop_selector_unavailable" : "status_pending"), true);
      return true;
    }
    getProjectDevUrl() {
      if (!this.projectID) return "";
      try { return localStorage.getItem(`botsteam_dev_url_${this.projectID}`) || ""; } catch { return ""; }
    }
    setFiles(files) {
      this.filesVersion=(this.filesVersion||0)+1;
      this.files = new Set(files.filter(item => typeof item === "string")); this.filesLoaded = true;
      if (this.nativeBrowser) return; // Never turn background events/file refreshes into current-scope navigation.
      const isWeb = isWebUrl(this.previewPath);
      if (this.previewPath && !isWeb && !this.files.has(this.previewPath)) {
        this.sequence++; this.previewPath = ""; this.el("preview-path").textContent = "";
        this.el("preview-frame").src = "about:blank"; this.el("preview-frame").hidden = true; this.el("preview-empty").hidden = false;
      }
    }
    async openArtifact(rawPath) {
      if (typeof rawPath === "string" && isWebUrl(rawPath)) {
        return this.navigate(rawPath);
      }
      const path = localPath(rawPath, window.BotsTeamWorkspace.root(this.options.project()));
      if (!path) return;
      if (downloadableArtifact(path) && window.BotsTeamWorkspace.has(this.options.project()) && this.options.download) return this.options.download(path);
      if (this.filesLoaded && !this.files.has(path)) { this.options.notice(this.text(`项目中找不到文件：${path}`, `File not found in this project: ${path}`), true); return; }
      this.open();
      const kit = window.BotsTeamPreviewKit;
      if (kit?.previewKind(path) === "markdown") { this.select("files"); await this.options.openFile(path, "preview"); }
      else if (kit ? kit.browserPreviewable(path) : /\.(html?|svg|png|jpe?g|gif|webp)$/i.test(path)) await this.previewFile(path);
      else { this.select("files"); await this.options.openFile(path); }
    }
    // File list: images/PDFs open in the Browser preview (not editable text);
    // Markdown opens rendered with a Source toggle; the rest opens as code.
    openProjectFile(path) {
      if (downloadableArtifact(path) && this.options.download) return this.options.download(path);
      const kind = window.BotsTeamPreviewKit?.previewKind(path) || "";
      if (kind === "image" || kind === "pdf") return this.previewFile(path);
      return this.options.openFile(path, kind === "markdown" ? "preview" : "source");
    }
    previewEditorFile(path, setMode) {
      const kit = window.BotsTeamPreviewKit;
      if (kit?.previewKind(path) === "markdown") setMode("preview");
      else if (path && kit?.browserPreviewable(path)) this.previewFile(path);
    }
    // Renders the editor's current text (including unsaved edits) with the safe DOM renderer.
    syncEditorPreview(previewable, active, text, options) {
      const button = this.el("btn-editor-mode-preview"), target = this.el("markdown-preview");
      if (button) { button.hidden = !previewable; button.classList.toggle("active", !!active); }
      if (!target) return;
      target.style.display = active ? "block" : "none";
      if (active) renderMessage(target, text, options); else target.replaceChildren();
    }
    async openLinkMenu(url) {
      const bridge = window.webkit?.messageHandlers;
      if (!bridge?.webLinkMenu || !bridge?.openWebExternal || !isWebUrl(url)) return;
      const sequence = this.sequence, project = this.options.project(), context = JSON.stringify(this.options.browserContext?.() || {});
      const current = () => sequence === this.sequence && project?.id === this.options.project()?.id && context === JSON.stringify(this.options.browserContext?.() || {});
      try {
        const choice = await bridge.webLinkMenu.postMessage({ url, language: this.options.language() });
        if (choice?.action !== "open" || !current()) return;
        const target = window.BotsTeamWorkspace.isRemote(project) && isLoopbackUrl(url) ? await this.forwardRemote(url) : url;
        if (current()) await bridge.openWebExternal.postMessage({ url: target });
      } catch (error) { if (current()) this.options.notice(error.message, true); }
    }
    revealFile(rawPath) {
      if (this.hostFileBlocked()) return { error: this.options.workspace().reason("desktop_selector_unavailable") };
      return window.BotsTeamFileActions.reveal(this, localPath(rawPath, window.BotsTeamWorkspace.root(this.options.project())));
    }
    async openFileMenu(rawPath) {
      const bridge = window.webkit?.messageHandlers, project = this.options.project();
      const root = window.BotsTeamWorkspace.root(project) || "", path = localPath(rawPath, root);
      if (!bridge?.fileLinkMenu || !bridge?.fileAction || !project?.id || !path) return;
      const remote = !!window.BotsTeamWorkspace.isRemote(project), context = JSON.stringify(this.options.browserContext?.() || {});
      const current = () => project.id === this.options.project()?.id && context === JSON.stringify(this.options.browserContext?.() || {});
      try {
        const choice = await bridge.fileLinkMenu.postMessage({ remote, language: this.options.language() });
        const action = choice?.action;
        if (!current()) return;
        if (action === "preview") return await this.openArtifact(path);
        if (action === "copy-full" && this.hostFileBlocked()) return;
        if (action === "copy-full" || action === "copy-relative") {
          const text = action !== "copy-full" || !root ? path : /^(?:[A-Za-z]:[\\/]|\\\\)/.test(root) ? `${root.replace(/\//g, "\\").replace(/\\+$/, "")}\\${path.replace(/\//g, "\\")}` : `${root.replace(/\/$/, "")}/${path}`;
          if (!navigator.clipboard?.writeText) throw new Error(this.text("无法访问剪贴板", "Clipboard unavailable"));
          await navigator.clipboard.writeText(text);
          if (current()) this.options.notice(this.text(`已复制路径：${text}`, `Copied path: ${text}`));
          return;
        }
        if (action !== "reveal" && action !== "open") return;
        if (this.hostFileBlocked()) return;
        if (remote) this.options.notice(this.text(`正在从 SSH 主机下载 ${path} 到本机…`, `Downloading ${path} from the SSH host to this computer…`));
        const result = await bridge.fileAction.postMessage({ project_id: project.id, path, action, remote });
        if (remote && current()) this.options.notice(this.text(`已下载到本机缓存：${result?.name || path}`, `Downloaded to this computer: ${result?.name || path}`));
      } catch (error) { if (current()) this.options.notice(this.fileActionError(error), true); }
    }
    fileActionError(error) {
      const message = String(error?.message || error || "").replace(/^Error invoking remote method '[^']+': (?:Error: )?/, "");
      if (/can only be shown in /.test(message)) { const os = document.documentElement?.dataset?.desktopPlatform, manager = os === "darwin" ? "Finder" : os === "win32" ? this.text("资源管理器", "File Explorer") : this.text("文件管理器", "the file manager"); return this.text(`可执行文件或脚本只能在${manager}中显示，不能直接打开。`, `Executables and scripts can only be shown in ${manager}, not opened.`); }
      if (/changed during the copy/.test(message)) return this.text("远端文件在下载过程中发生了变化，请重试。", "The remote file changed while downloading. Try again.");
      if (/exceeds the 2 GiB/.test(message)) return this.text("文件超过 2 GiB，无法下载到本机。", "The file exceeds the 2 GiB local copy limit.");
      if (/project file not found|File not found/.test(message)) return this.text("项目中找不到这个文件。", "File not found in this project.");
      return this.text("文件操作失败：", "File action failed: ") + message;
    }
    async previewFile(path, select = true) {
      const project = this.options.project(); if (!project || !localPath(path)) return;
      let sequence = ++this.sequence;
      const ws = this.options.workspace?.(), view = ws ? await ws.ready() : null;
      if (ws) {
        if (sequence !== this.sequence || project.id !== this.options.project()?.id || view.stale || view.projectID !== project.id) return;
        const unusable = ws.unusable(view);
        if (unusable) { this.options.notice(ws.reason(unusable), true); return; }
        sequence = ++this.sequence;
      }
      const token = ws ? ws.token() : "", scoped = view?.selector ? window.BotsTeamSessionWorkspace.query(view.selector) : "";
      try {
        const response = await this.options.api(`/api/preview?project_id=${encodeURIComponent(project.id)}&path=${encodeURIComponent(path)}${scoped}`), data = await response.json();
        if (sequence !== this.sequence || project.id !== this.options.project()?.id || ws && token !== ws.token()) return;
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (!data.url?.startsWith("/preview/")) throw new Error("Invalid preview URL");
        this.previewPath = path; this.el("preview-path").textContent = path;
        if (this.el("browser-url-input")) this.el("browser-url-input").value = path;
        if (this.nativeBrowser) {
          this.nativeFileURL = new URL(data.url + `?rev=${sequence}`, window.location.href).href;
          await this.nativeBrowser.action("navigate", { url: this.nativeFileURL });
        } else { this.el("preview-frame").src = data.url + `?rev=${sequence}`; this.el("preview-frame").hidden = false; this.el("preview-empty").hidden = true; }
        if (select) { this.open(); this.select("preview"); }
      } catch (error) { if (sequence === this.sequence) this.options.notice(error.message, true); }
    }
    reload() {
      if (this.nativeBrowser) return this.history("reload");
      if (this.previewPath) {
        if (/^(https?:\/\/)/i.test(this.previewPath)) {
          const frame = this.el("preview-frame");
          if (frame) frame.src = frame.src;
        } else {
          this.previewFile(this.previewPath, false);
        }
      }
    }
    home() {
      const devUrl = this.getProjectDevUrl();
      if (devUrl) {
        this.navigate(devUrl);
        return;
      }
      const preferred = this.files.has("index.html") ? "index.html" : [...this.files].find(path => /\.(html?|svg)$/i.test(path));
      if (preferred) this.previewFile(preferred);
      else if (this.options.project()) this.navigate("http://localhost:3000");
    }
    async forwardRemote(target) {
      const context = this.options.browserContext?.() || { project_id: this.options.project()?.id || "" };
      const response = await this.options.api("/api/browser/forward", { method: "POST", body: { ...context, url: target } });
      let data = null;
      try { data = await response.json(); } catch { data = null; }
      if (!response.ok || typeof data?.url !== "string" || !isLoopbackUrl(data.url)) throw new Error(this.text("远端端口转发失败：", "Remote port forward failed: ") + (data?.error || `HTTP ${response.status}`));
      return data.url;
    }
    async navigate(rawUrl, reveal = true) {
      if (!rawUrl || typeof rawUrl !== "string") return;
      const val = rawUrl.trim();
      if (!val) return;
      if (this.nativeBrowser && !window.BotsTeamWorkspace.root(this.options.project())) { if (reveal) this.options.notice(this.text("请先添加工作目录，再使用浏览器。", "Add a workspace directory before using Browser."), true); return; }
      if (reveal) { this.open(); this.select("preview"); }
      if (/^(https?:\/\/)/i.test(val) || val === "about:blank" || /^localhost(:\d+)?(\/.*)?$/i.test(val) || /^127\.0\.0\.1(:\d+)?(\/.*)?$/i.test(val)) {
        let target = val;
        if (/^(localhost|127\.0\.0\.1)/i.test(target)) target = "http://" + target;
        this.sequence++;
        this.previewPath = target;
        if (isWebUrl(target) && this.projectID) {
          try { localStorage.setItem(`botsteam_dev_url_${this.projectID}`, target); } catch {}
        }
        if (this.el("preview-path")) this.el("preview-path").textContent = target;
        if (this.el("browser-url-input")) this.el("browser-url-input").value = target;
        if (this.nativeBrowser) {
          const sequence = this.sequence;
          try {
            // Fail closed: a remote project's localhost is never served by this machine.
            if (window.BotsTeamWorkspace?.isRemote(this.options.project()) && isLoopbackUrl(target)) {
              target = await this.forwardRemote(target);
              if (sequence !== this.sequence) return;
            }
            await this.nativeBrowser.action("navigate", { url: target });
          }
          catch (error) { if (sequence === this.sequence) this.options.notice(error.message, true); }
          return;
        }
        const frame = this.el("preview-frame");
        if (frame) {
          frame.src = target;
          frame.hidden = false;
        }
        if (this.el("preview-empty")) this.el("preview-empty").hidden = true;
        return;
      }
      const path = localPath(val, window.BotsTeamWorkspace.root(this.options.project()));
      if (path) {
        await this.previewFile(path);
      } else {
        this.options.notice?.(this.text(`无法解析的项目路径：${val}`, `Unrecognized project path: ${val}`), true);
      }
    }
    focusTask(taskID) { this.inspectMember(taskID); }
    statusText(status, english, phase = "") {
      if (phase === "cleanup_unknown") return english ? "Interrupted · cleanup unconfirmed" : "已中断 · 清理待核验";
      if (phase === "waiting_cleanup") return english ? "Waiting for remote cleanup" : "等待远端清理";
      if (status === "running" && phase === "waiting_quota_reset") return english ? "Waiting for quota reset" : "等待额度重置";
      const zhMap = { running: "执行中", completed: "已完成", failed: "失败", cancelled: "已停止", interrupted: "已中断", pending: "排队中" };
      const enMap = { running: "Working", completed: "Done", failed: "Failed", cancelled: "Stopped", interrupted: "Interrupted", pending: "Queued" };
      return (english ? enMap[status] : zhMap[status]) || status;
    }
    async inspectMember(taskID) {
      if (!taskID) return;
      clearTimeout(this._memberUpdateTimer);this._memberUpdateTimer=null;
      this.inspectedTaskID = taskID; this.memberPin = undefined; // follow or pin is decided by this explicit click
      this.open();
      if (this.tab !== "member") this.select("member");
      else await this.renderMember(taskID);
    }
    mainScope(task) {
      if(!task || task.parent_id || task.kind || !task.project_id)return "";
      const channel=task.channel||"project",chat=channel==="direct"?task.assigned_employee_id:task.conversation_id;
      return chat?JSON.stringify(["main",task.project_id,channel,chat,task.assigned_employee_id]):""; // one Bot's main chat
    }
    mainTasks(task) {
      const scope=this.mainScope(task);
      if(!scope)return [task];
      const tasks=new Map([...(this.options.tasks?.()||[]),task].filter(item=>this.mainScope(item)===scope).map(item=>[item.id,item]));
      return [...tasks.values()].sort((a,b)=>String(a.created_at||"").localeCompare(String(b.created_at||""))||a.id.localeCompare(b.id));
    }
    renderTrace(task) {
      const view=this.memberView;if(!view||view.taskID!==task.id)return;
      const scroller=this.el("workbench-member-container")?.parentElement;
      if(scroller && window.BotsTeamChatScroll){
        this.memberScroll ||= new window.BotsTeamChatScroll.FollowController(scroller, {jump:this.el("btn-member-latest")});
        if(view.fresh)this.memberScroll.leave();this.memberScroll.begin(view.scope);
      }
      const activity=this.options.activity?.()||this.activity,options=this.messageOptions();options.focus=this.memberPin;options.history=window.BotsTeamMemberHistory?.forTrace(view.trace,activity,this.mainScope(task)?this.mainTasks(task):[task],options);
      if(this.mainScope(task))activity?.renderConversation(view.trace,this.mainTasks(task),options);
      else activity?.renderTask(view.trace,task.id,{...options,status:["cleanup_unknown","waiting_cleanup"].includes(task.phase)?"interrupted":task.status,phase:task.phase});
      const english=this.options.language()==="en";
      window.BotsTeamMemberHistory?.updateFailures(view,this.memberScroll,english);
      if(view.traceTitle) {
        const runs=activity?.tasks?.get(task.id)?.runs, steps=runs?[...runs.values()].reduce((sum,run)=>sum+run.calls.size,0):0;
        view.traceTitle.textContent=window.BotsTeamMemberDetail.traceLabel(steps,english);
      }
      this.memberScroll?.end(true);if(view.fresh&&this.memberPin)window.BotsTeamMemberHistory?.reveal(this.memberScroll,view.trace,this.memberPin);
      view.fresh=false;
    }
    async renderMember(taskID) {
      const container = this.el("workbench-member-container"), empty = this.el("workbench-member-empty");
      if (!container) return;
      const projectID=this.projectID;
      let task = this.options.task?.(taskID);
      if (!task && this.options.api) {
        try {
          const res = await this.options.api(`/api/tasks/${encodeURIComponent(taskID)}`);
          if (res.ok) task = await res.json();
        } catch { /* network error */ }
      }
      if (this.inspectedTaskID !== taskID || this.projectID !== projectID) return;
      if(task?.project_id&&task.project_id!==this.options.project()?.id)return;
      if (!task) {
        if (empty) { empty.textContent = this.text("找不到该子任务记录。", "Task not found."); empty.hidden = false; }
        container.replaceChildren();
        return;
      }
      task=window.BotsTeamMemberHistory?.continuations(task,this.options.task)||task;this.inspectedTaskID=taskID=task.id;const mainScope=this.mainScope(task);
      this.options.syncMemberStream?.(task);
      if(mainScope){const pick=window.BotsTeamMemberHistory.mainFocus(this.mainTasks(task),task,this.memberPin);this.memberPin=pick.pin;task=pick.task;this.inspectedTaskID=taskID=task.id;}
      const scope=(mainScope||task.id)+(mainScope&&this.memberPin?"\u0000"+this.memberPin:"");
      if (empty) empty.hidden = true;
      const english = this.options.language() === "en";
      const emp = this.options.employee?.(task.assigned_employee_id);
      const name = emp ? (this.options.employeeDisplayName?.(emp) || emp.name) : task.assigned_employee_id;
      const role = emp?.role || (task.kind === "review" ? "reviewer" : "backend");
      const planWork = this.options.planWork?.(taskID);
      const reply=this.options.reply?.(task.id),todos=this.options.todos?.(task.id)||null;
      const sources=window.BotsTeamMemberDetail?.briefSources(task,this.options.task,id=>{const member=this.options.employee?.(id);return member && (this.options.employeeDisplayName?.(member)||member.name);});
      const canContinue = window.BotsTeamTargets?.available(emp) !== false, parentTask=task.parent_id?this.options.task?.(task.parent_id):null;
      const timing=!mainScope&&task.parent_id?this.options.phaseTimings?.(task,parentTask)||null:null; // plan-first members only
      const stamp=JSON.stringify([projectID,task.id,task.status,task.phase,task.control,task.title,task.description,task.acceptance,task.result_summary,reply,todos,english,name,emp?.role,canContinue,planWork,parentTask?.title,parentTask?.project_id,parentTask?.conversation_id,sources,timing]);
      if(this.memberView?.stamp===stamp){this.renderTrace(task);return;}
      const previous = this.memberView?.scope === scope ? this.memberView : null;
      if (previous) this.memberScroll?.begin(scope);
      const root = node("div", "member-inspector-view");

      // Header / Hero
      const hero = node("div", "member-inspector-hero");
      const avatarWrap = node("div", "member-inspector-avatar");
      if (this.options.avatar) this.options.avatar(avatarWrap, emp || { id: task.assigned_employee_id, role }, 32);
      const meta = node("div", "member-inspector-meta");
      const nameRow = node("div", "member-inspector-name-row");
      nameRow.append(node("strong", "member-inspector-name", name), node("span", `chat-author-role ${role}`, this.options.roleLabel?.(role) || role));
      const cleanup=["cleanup_unknown","waiting_cleanup"].includes(task.phase);
      const statusBadge = node("span", `card-status-badge badge-${cleanup?"interrupted":task.status}`, this.statusText(task.status, english, task.phase));
      nameRow.appendChild(statusBadge);
      const failureSlot = node("span", "member-failure-slot"); failureSlot.hidden = true; nameRow.appendChild(failureSlot);
      const took = ["running","pending"].includes(task.status) ? "" : window.BotsTeamTeamBlock?.duration((Date.parse(task.updated_at)||0)-(Date.parse(task.created_at)||NaN), english);
      if (took) nameRow.appendChild(node("span", "member-inspector-duration", took));
      const title = node("h3", "member-inspector-title", task.title || (mainScope ? this.text("主会话", "Main chat") : this.text("任务", "Task")));title.title=title.textContent;
      meta.append(nameRow, title);window.BotsTeamMemberHistory?.identity(meta,{task,planWork,parentTask,english,main:!!mainScope});
      hero.append(avatarWrap, meta);
      root.appendChild(hero);
      // Section: Brief & Acceptance
      const briefCard = node("div", "member-inspector-card");
      briefCard.dataset.memberKey = "brief";
      briefCard.appendChild(node("h4", "member-inspector-card-title", this.text("任务目标与验收标准", "Task Brief & Acceptance")));
      const briefBody = node("div", "member-inspector-body message-markdown");
      const marker="\n\nAcceptance criteria:\n",at=task.description?.lastIndexOf(marker)??-1;
      const acceptance = task.acceptance || planWork?.acceptance || (at>=0?task.description.slice(at+marker.length).trim():"");
      const brief=at>=0&&acceptance?task.description.slice(0,at):task.description||(task.parent_id?task.title:"");
      if (brief) {
        renderMessage(briefBody, brief, this.messageOptions(english));
      } else {
        briefBody.textContent = this.text("暂无任务描述", "No brief provided");
      }
      window.BotsTeamMemberDetail?.appendBriefSources(briefBody,sources,english,id=>{if(this.inspectedTaskID===task.id && this.projectID===projectID && task.project_id===this.options.project()?.id)return this.inspectMember(id);});
      if (planWork?.assessment) {
        const assessment=planWork.assessment, classes={routine:this.text("常规任务","Routine work"),standard:this.text("标准任务","Standard work"),complex:this.text("复杂任务","Complex work")};
        const level=planWork.member_level||emp?.task_level||"", levelKey={junior:"levelJunior",mid:"levelMid",senior:"levelSenior",principal:"levelPrincipal"}[level];
        const assignmentBox=node("div","member-inspector-acceptance member-assignment");
        assignmentBox.append(node("strong","",this.text("协调员的分工依据：","Coordinator’s assignment rationale: ")),node("span","",`${classes[assessment.work_class]||assessment.work_class} · ${this.text("任务级别：","Task level: ")}${window.BotsTeamI18n?.[english?"en":"zh"]?.[levelKey]||level||"—"}\n${assessment.selection_reason||""}`));
        if(assessment.escalates_task_id) assignmentBox.append(node("span","",this.text(" · 接续一次能力升级"," · One capability escalation continuation")));
        briefBody.appendChild(assignmentBox);
      }
      if (acceptance) {
        const acceptBox = node("div", "member-inspector-acceptance");
        const acceptBody=node("div","message-markdown");renderMessage(acceptBody,acceptance,this.messageOptions(english));
        acceptBox.append(node("strong", "", this.text("验收标准：", "Acceptance: ")),acceptBody);
        briefBody.appendChild(acceptBox);
      }
      briefCard.appendChild(briefBody);
      const detail = !mainScope && task.parent_id ? window.BotsTeamMemberDetail : null, showBrief = acceptance || planWork?.assessment || (!mainScope && (task.parent_id || brief?.trim() !== title.textContent.trim()));
      if (showBrief && !detail) root.appendChild(briefCard);

      // One native stream; only its initial old history may gain disclosures.
      const traceCard=node("section","member-inspector-card member-transcript-card"),trace=node("div","member-transcript");
      traceCard.append(node("h4","member-inspector-card-title",this.text("执行现场","Execution stream")),trace);
      if (!detail) root.appendChild(traceCard);
      // Section: Delivery & Result summary
      const deliveryCard = node("div", "member-inspector-card");
      deliveryCard.dataset.memberKey = "delivery";
      deliveryCard.appendChild(node("h4", "member-inspector-card-title", this.text("交付物与改动", "Deliverables & Output")));
      const deliveryContainer = node("div", "member-inspector-delivery");
      deliveryCard.appendChild(deliveryContainer);
      const deliveryUI = typeof this.options.delivery === "function" ? this.options.delivery() : this.options.delivery;
      const deliveries = [];
      if (deliveryUI && !detail) deliveries.push([deliveryContainer, task, true]);
      if (task.result_summary) {
        const outputBox = node("div", "member-inspector-output");
        outputBox.appendChild(node("h5", "member-inspector-subheading", this.text("执行总结 / 成果汇报", "Summary & Report")));
        const outputBody = node("div", "member-inspector-body message-markdown");
        renderMessage(outputBody, task.result_summary, this.messageOptions(english));
        outputBox.appendChild(outputBody);
        deliveryCard.appendChild(outputBox);
      }
      if (!detail && (task.result_summary || !["running","pending"].includes(task.status))) root.appendChild(deliveryCard);
      const open = this.memberView?.scope === scope ? this.memberView.open : {};
      const phases = timing ? window.BotsTeamPhaseTimings?.render(timing, english) : null;
      const detailRefs = detail?.render(root, {task, reply, todos, english, phases, brief: showBrief ? briefBody : null, trace, delivery: deliveryUI ? {show:(...args)=>deliveries.push(args)} : null, open, localPath,
        renderMessage: (el, markdown) => renderMessage(el, markdown, this.messageOptions(english)), openDiff: path => this.options.openTurn?.(path, task.id, task.project_id), reviewAll: this.options.reviewTurn ? () => this.options.reviewTurn(task.id, task.project_id) : null});

      // Recovery actions only; live Bot/round stop belongs to the chat/composer.
      const stopped = ["cancelled", "interrupted", "failed"].includes(task.status);
      if (stopped || cleanup) {
        const actions = node("div", "member-inspector-actions");
        actions.dataset.memberKey = `actions:${taskID}`;
        if (cleanup && this.options.recoverRemote) {
          const recover = node("button", "grok-btn grok-btn-subtle", this.text("核验远端清理…", "Check remote cleanup…")); recover.type="button";
          recover.addEventListener("click", () => { if(projectID===this.options.project()?.id)this.options.recoverRemote(); }); actions.appendChild(recover);
        }
        if (stopped && !cleanup && this.options.continue) {
          const contBtn = node("button", "grok-btn grok-btn-primary", task.parent_id ? this.text("让它继续", "Let it continue") : this.text("继续任务", "Continue task"));
          contBtn.type = "button"; contBtn.disabled = !canContinue;
          contBtn.addEventListener("click", () => this.options.continue(taskID));
          actions.appendChild(contBtn);
        }
        if (stopped && !cleanup && this.options.retry) {
          const retryBtn = node("button", "grok-btn grok-btn-subtle", task.parent_id ? this.text("改派…", "Reassign…") : this.text("调整重试", "Adjust & retry"));
          retryBtn.type = "button";
          retryBtn.addEventListener("click", () => this.options.retry(taskID));
          actions.appendChild(retryBtn);
        }
        // A member's decisions sit right under its header; main chats keep them last.
        if (actions.children.length) root.insertBefore(actions, detail ? root.children[1] || null : null);
      }
      const refs = new Map();
      const liveRoot = previous ? window.BotsTeamChatScroll.updateReadingNode(previous.root, root, refs, new Set(["member-transcript", "member-handoff", "member-inspector-delivery", "member-failure-slot"])) : root;
      if (!previous) container.replaceChildren(liveRoot);
      this.memberView={stamp,taskID,scope,root:liveRoot,trace:refs.get(trace)||trace,failureSlot:refs.get(failureSlot)||failureSlot,open,traceTitle:refs.get(detailRefs?.traceTitle)||detailRefs?.traceTitle,fresh:!previous};
      for (const [box, ...args] of deliveries) deliveryUI.show(refs.get(box)||box, ...args);
      this.renderTrace(task);
    }
    // Main roots share one inspected chat; members remain strictly task-scoped.
    refreshMember(taskID) {
      if (this.tab !== "member" || !this.inspectedTaskID) return;
      const scope=this.memberView?.scope,task=this.options.task?.(taskID);
      if(taskID!==this.inspectedTaskID && (!task || !this.mainScope(task) || this.mainScope(task)!==scope))return;
      if(this._memberUpdateTimer)return;
      this._memberUpdateTimer = setTimeout(() => { this._memberUpdateTimer=null;if (this.tab === "member" && this.memberView?.scope===scope && this.inspectedTaskID) this.renderMember(this.inspectedTaskID); }, 50);
    }
    event(event, employeeName, replay = false) {
      // The App ingests its shared projection once. Only standalone Workbenches
      // own a fallback projection; never keep a competing tools/status map here.
      this.activity?.ingest(event);
      if (["text_delta","thinking_delta","assistant_message_start","assistant_message_end","run_ready","run_starting","task_phase","session_warning","tool_execution_start","tool_execution_end","task_completed","task_cancelled","task_failed","task_interrupted","remote_execution","remote_cleanup_confirmed","remote_cleanup_external"].includes(event.type)||event.type.startsWith("question_")) this.refreshMember(event.task_id);
      // Durable background/replay events update content only. Navigation belongs
      // to an explicit user click, never a model URL or workspace_preview event.
    }
  }
  window.BotsTeamWorkbench = Workbench;
  window.BotsTeamMessages = Object.freeze({render: renderMessage, localPath, scpSource, matchesSSHSource, artifactMode});
})();
