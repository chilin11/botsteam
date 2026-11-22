// Landing page for the desktop's pairing QR. The one-time code arrives in the
// URL fragment (never sent to the server or proxies) and is removed from the
// address bar immediately. The phone then either hands it to the BotsTeam App
// or redeems it here for a browser session.
(function () {
  "use strict";
  const $ = id => document.getElementById(id);
  // The phone scanning the QR may not use the computer's language: follow the phone.
  const zh = /^zh\b/i.test(navigator.language || "");
  const t = (cn, en) => zh ? cn : en;
  if (!zh) {
    document.documentElement.lang = "en";
    document.title = "BotsTeam · Connect phone";
    $("remote-pair-title").textContent = "Connect to this computer";
    $("remote-pair-intro").textContent = "Make sure this is your own computer, then continue in the App or in this browser. The code is valid for two minutes and works once.";
    $("remote-pair-app").textContent = "Open in the BotsTeam App";
    $("remote-pair-browser").textContent = "Use in this browser";
    $("remote-pair-note").textContent = "No App? The browser works too. After pairing you can remove this device anytime in the computer's Settings → Remote access.";
  }
  const feedback = $("remote-pair-feedback"), app = $("remote-pair-app"), browser = $("remote-pair-browser");
  const params = new URLSearchParams(location.hash.slice(1));
  history.replaceState(null, "", location.pathname); // keep the code out of history and screenshots
  const code = params.get("code") || "", name = (params.get("name") || "").slice(0, 60);
  $("remote-pair-origin").textContent = (name ? name + " · " : "") + location.origin;
  const fail = message => { feedback.textContent = message; };
  const valid = params.get("v") === "1" && /^btp_[0-9a-f]{64}$/.test(code);
  const privateIPv4 = host => { const p = host.split("."); if (p.length !== 4 || !p.every(x => /^(0|[1-9]\d{0,2})$/.test(x) && +x <= 255)) return false; const [a, b] = p.map(Number); return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127); };
  const lan = location.protocol === "http:" && privateIPv4(location.hostname);
  if (location.protocol !== "https:" && !lan) { browser.disabled = true; fail(t("配对必须通过 HTTPS 或局域网地址进行，请检查电脑上填写的地址。", "Pairing needs HTTPS or a LAN address. Check the address set on the computer.")); return; }
  if (lan) $("remote-pair-note").textContent = t("这是局域网明文连接，只在自己信任的 Wi‑Fi 上使用；在这条连接上不能输入 API Key 等密钥。配对后可在电脑上随时移除这台设备。", "This is a cleartext LAN connection: use it only on a Wi‑Fi you trust; API keys and other secrets cannot be entered over it. You can remove this device on the computer anytime.");
  if (!valid) { browser.disabled = true; $("remote-pair-intro").textContent = t("这个配对链接无效或不完整。", "This pairing link is invalid or incomplete."); fail(t("请在电脑「设置 → 远程访问」重新生成二维码后再扫。", "Create a new QR code in the computer's Settings → Remote access and scan again.")); return; }

  if (/Android/i.test(navigator.userAgent)) {
    // intent:// with an explicit package only ever opens the BotsTeam App.
    const query = new URLSearchParams({ v: "1", url: location.origin, code, name }).toString();
    app.href = `intent://pair?${query}#Intent;scheme=botsteam;package=com.chi.botsteam.android;end`;
    app.hidden = false;
    app.addEventListener("click", () => fail(t("正在打开 App；若没有反应，说明手机未安装 BotsTeam App，可改用浏览器。", "Opening the App… If nothing happens, the BotsTeam App is not installed; use the browser instead.")));
  }

  const deviceName = () => {
    const ua = navigator.userAgent;
    const platform = /iPhone/.test(ua) ? "iPhone" : /iPad/.test(ua) ? "iPad" : /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : "";
    return (platform ? platform + " " : "") + t("浏览器", "browser");
  };
  const post = async (path, body, signal) => fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), credentials: "same-origin", redirect: "error", signal });
  const reason = status => status === 401 ? t("配对码无效、已用过或已过期，请在电脑上重新生成。", "The code is invalid, used or expired. Create a new one on the computer.")
    : status === 403 ? t("远程访问未开启，或反代没有使用 HTTPS。", "Remote access is off, or the proxy is not using HTTPS.")
    : status === 409 ? t("已配对的设备太多，请先在电脑上移除不用的设备。", "Too many paired devices. Remove one on the computer first.")
    : status === 429 ? t("尝试次数过多，请一分钟后再试。", "Too many attempts. Try again in a minute.")
    : t(`配对失败（HTTP ${status}）`, `Pairing failed (HTTP ${status})`);

  browser.addEventListener("click", async () => {
    if (browser.disabled) return;
    browser.disabled = true; app.hidden = true; fail(t("正在配对…", "Pairing…"));
    const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 20000);
    try {
      const paired = await post("/api/remote-access/pair", { credential: code, device_name: deviceName() }, controller.signal);
      if (!paired.ok) throw new Error(reason(paired.status));
      const { token } = await paired.json();
      if (!/^bt_[0-9a-f]{64}$/.test(token || "")) throw new Error(t("服务器返回的凭据格式不正确。", "The server returned an invalid credential."));
      // The device Token signs in once; only the HttpOnly session cookie is kept.
      const login = await post("/api/remote-access/login", { token }, controller.signal);
      if (!login.ok) throw new Error(reason(login.status));
      fail(t("已连接，正在打开工作台…", "Connected. Opening the workbench…"));
      location.replace("/");
    } catch (error) {
      browser.disabled = false; // a used or expired code is refused by the server, so retrying is safe
      fail(error.name === "AbortError" ? t("连接超时，请检查网络后重试，或在电脑上重新生成二维码。", "Timed out. Check the network and retry, or create a new QR code on the computer.") : error.message || t("网络连接失败。", "Network error."));
    } finally { clearTimeout(timeout); }
  });
})();
