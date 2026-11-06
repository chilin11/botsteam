(function () {
  "use strict";
  const form = document.getElementById("remote-login-form"), token = document.getElementById("remote-login-token"), show = document.getElementById("remote-login-show"), submit = document.getElementById("remote-login-submit"), feedback = document.getElementById("remote-login-feedback");
  document.getElementById("remote-origin").textContent = location.origin;
  show.addEventListener("click", () => { token.type = token.type === "password" ? "text" : "password"; show.textContent = token.type === "text" ? "隐藏" : "显示"; show.setAttribute("aria-pressed", String(token.type === "text")); });
  // Direct LAN (http://<private IPv4>) admits only paired devices; the shared Token never crosses cleartext.
  const privateIPv4 = host => { const p = host.split("."); if (p.length !== 4 || !p.every(x => /^(0|[1-9]\d{0,2})$/.test(x) && +x <= 255)) return false; const [a, b] = p.map(Number); return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127); };
  const lan = location.protocol === "http:" && privateIPv4(location.hostname);
  if (lan) { feedback.textContent = "局域网直连只支持扫码配对：请在电脑「设置 → 远程访问 → 连接手机」生成二维码后扫描。"; submit.disabled = true; }
  else if (location.protocol !== "https:") { feedback.textContent = "远程连接必须使用 HTTPS，请检查反代地址。"; submit.disabled = true; }
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (submit.disabled || location.protocol !== "https:") return;
    submit.disabled = true; token.disabled = true; show.disabled = true; feedback.textContent = "正在验证…";
    const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 15000);
    try {
      const result = await fetch("/api/remote-access/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({token: token.value.trim()}), credentials: "same-origin", redirect: "error", signal: controller.signal });
      if (!result.ok) throw new Error(result.status === 401 ? "Token 不正确或已重置，请从电脑端重新复制。" : result.status === 403 ? "远程访问未开启，或反代配置不正确。" : result.status === 429 ? "尝试次数过多，请一分钟后再试。" : `连接失败（HTTP ${result.status}）`);
      token.value = "";
      location.replace("/");
    } catch (error) { feedback.textContent = error.name === "AbortError" ? "连接超时，请检查网络后重试。" : error.message || "网络连接失败，请重试。"; }
    finally { clearTimeout(timeout); submit.disabled = false; token.disabled = false; show.disabled = false; }
  });
})();
