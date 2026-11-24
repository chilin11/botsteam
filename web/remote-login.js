(function () {
  "use strict";
  const form = document.getElementById("remote-login-form"), token = document.getElementById("remote-login-token"), show = document.getElementById("remote-login-show"), submit = document.getElementById("remote-login-submit"), feedback = document.getElementById("remote-login-feedback");
  const zh = /^zh\b/i.test(navigator.language || ""), t = (cn, en) => zh ? cn : en;
  document.documentElement.lang = zh ? "zh-CN" : "en";
  if (!zh) document.querySelectorAll("[data-en]").forEach(el => { el.textContent = el.dataset.en; });
  document.getElementById("remote-origin").textContent = location.origin;
  show.addEventListener("click", () => { token.type = token.type === "password" ? "text" : "password"; show.textContent = token.type === "text" ? t("隐藏", "Hide") : t("显示", "Show"); show.setAttribute("aria-pressed", String(token.type === "text")); });
  // Direct LAN (http://<private IPv4>) admits only paired devices; the shared Token never crosses cleartext.
  const privateIPv4 = host => { const p = host.split("."); if (p.length !== 4 || !p.every(x => /^(0|[1-9]\d{0,2})$/.test(x) && +x <= 255)) return false; const [a, b] = p.map(Number); return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127); };
  const lan = location.protocol === "http:" && privateIPv4(location.hostname);
  if (lan) { feedback.textContent = t("局域网直连请使用扫码配对。在电脑「设置 → 远程访问 → 连接手机」生成二维码后扫描。", "For a direct LAN connection, scan the QR code from Settings → Remote access → Connect phone on your computer."); submit.disabled = true; }
  else if (location.protocol !== "https:") { feedback.textContent = t("远程登录必须使用 HTTPS，请检查反向代理地址。", "Remote sign-in requires HTTPS. Check your reverse proxy address."); submit.disabled = true; }
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (submit.disabled || location.protocol !== "https:") return;
    submit.disabled = true; token.disabled = true; show.disabled = true; feedback.textContent = t("正在验证…", "Verifying…");
    const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 15000);
    try {
      const result = await fetch("/api/remote-access/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({token: token.value.trim()}), credentials: "same-origin", redirect: "error", signal: controller.signal });
      if (!result.ok) {
        feedback.textContent = result.status === 401 ? t("令牌无效或已重置，请从电脑端重新复制。", "The token is invalid or was reset. Copy it again from your computer.") : result.status === 403 ? t("远程访问未开启，或反向代理配置不正确。", "Remote access is off or the reverse proxy is misconfigured.") : result.status === 429 ? t("尝试次数过多，请一分钟后再试。", "Too many attempts. Try again in a minute.") : t(`连接失败（HTTP ${result.status}）`, `Connection failed (HTTP ${result.status})`);
        return;
      }
      token.value = "";
      location.replace("/");
    } catch (error) { feedback.textContent = error.name === "AbortError" ? t("连接超时，请检查网络后重试。", "Connection timed out. Check the network and retry.") : t("网络连接失败，请检查网络后重试。", "Could not connect. Check the network and retry."); }
    finally { clearTimeout(timeout); submit.disabled = false; token.disabled = false; show.disabled = false; }
  });
})();
