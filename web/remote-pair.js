// Landing page for the desktop's pairing QR. The one-time code arrives in the
// URL fragment (never sent to the server or proxies) and is removed from the
// address bar immediately. The phone then either hands it to the BotsTeam App
// or redeems it here for a browser session.
(function () {
  "use strict";
  const $ = id => document.getElementById(id);
  const feedback = $("remote-pair-feedback"), app = $("remote-pair-app"), browser = $("remote-pair-browser");
  const params = new URLSearchParams(location.hash.slice(1));
  history.replaceState(null, "", location.pathname); // keep the code out of history and screenshots
  const code = params.get("code") || "", name = (params.get("name") || "").slice(0, 60);
  $("remote-pair-origin").textContent = (name ? name + " · " : "") + location.origin;
  const fail = message => { feedback.textContent = message; };
  const valid = params.get("v") === "1" && /^btp_[0-9a-f]{64}$/.test(code);
  const privateIPv4 = host => { const p = host.split("."); if (p.length !== 4 || !p.every(x => /^(0|[1-9]\d{0,2})$/.test(x) && +x <= 255)) return false; const [a, b] = p.map(Number); return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127); };
  const lan = location.protocol === "http:" && privateIPv4(location.hostname);
  if (location.protocol !== "https:" && !lan) { browser.disabled = true; fail("配对必须通过 HTTPS 或局域网地址进行，请检查电脑上填写的地址。"); return; }
  if (lan) $("remote-pair-note").textContent = "这是局域网明文连接，只在自己信任的 Wi‑Fi 上使用；在这条连接上不能输入 API Key 等密钥。配对后可在电脑上随时移除这台设备。";
  if (!valid) { browser.disabled = true; $("remote-pair-intro").textContent = "这个配对链接无效或不完整。"; fail("请在电脑「设置 → 远程访问」重新生成二维码后再扫。"); return; }

  if (/Android/i.test(navigator.userAgent)) {
    // intent:// with an explicit package only ever opens the BotsTeam App.
    const query = new URLSearchParams({ v: "1", url: location.origin, code, name }).toString();
    app.href = `intent://pair?${query}#Intent;scheme=botsteam;package=com.chi.botsteam.android;end`;
    app.hidden = false;
    app.addEventListener("click", () => fail("正在打开 App；若没有反应，说明手机未安装 BotsTeam App，可改用浏览器。"));
  }

  const deviceName = () => {
    const ua = navigator.userAgent;
    const platform = /iPhone/.test(ua) ? "iPhone" : /iPad/.test(ua) ? "iPad" : /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : "";
    return (platform ? platform + " " : "") + "浏览器";
  };
  const post = async (path, body, signal) => fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), credentials: "same-origin", redirect: "error", signal });
  const reason = status => status === 401 ? "配对码无效、已用过或已过期，请在电脑上重新生成。" : status === 403 ? "远程访问未开启，或反代没有使用 HTTPS。" : status === 409 ? "已配对的设备太多，请先在电脑上移除不用的设备。" : status === 429 ? "尝试次数过多，请一分钟后再试。" : `配对失败（HTTP ${status}）`;

  browser.addEventListener("click", async () => {
    if (browser.disabled) return;
    browser.disabled = true; app.hidden = true; fail("正在配对…");
    const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 20000);
    try {
      const paired = await post("/api/remote-access/pair", { credential: code, device_name: deviceName() }, controller.signal);
      if (!paired.ok) throw new Error(reason(paired.status));
      const { token } = await paired.json();
      if (!/^bt_[0-9a-f]{64}$/.test(token || "")) throw new Error("服务器返回的凭据格式不正确。");
      // The device Token signs in once; only the HttpOnly session cookie is kept.
      const login = await post("/api/remote-access/login", { token }, controller.signal);
      if (!login.ok) throw new Error(reason(login.status));
      fail("已连接，正在打开工作台…");
      location.replace("/");
    } catch (error) {
      browser.disabled = false; // a used or expired code is refused by the server, so retrying is safe
      fail(error.name === "AbortError" ? "连接超时，请检查网络后重试，或在电脑上重新生成二维码。" : error.message || "网络连接失败。");
    } finally { clearTimeout(timeout); }
  });
})();
