// Loop quota waits: the engine closed the limited Run and starts the next one itself
// at resume_at. This module only words that; it never schedules or retries anything.
(function () {
  "use strict";
  const { pick } = window.BotsTeamDom;
  const known = code => code === "quota" || code === "rate_limit";
  const PLAN_WAIT = /^Waiting for (quota|rate_limit) reset \(\d+s\); next iteration at (\S+)\.$/;
  // A loop_reset_wait payload, or null when it is not one.
  function parse(data) {
    if (!known(data?.code) || !Number.isSafeInteger(data.reset_seconds) || data.reset_seconds <= 0) return null;
    const at = Date.parse(data.resume_at);
    return Number.isFinite(at) ? { code: data.code, at } : null;
  }
  // Clock time, with the date when it is not today. An absolute time stays true without re-rendering.
  function clock(at, english, now = Date.now()) {
    const day = value => new Date(value).toDateString(), time = { hour: "2-digit", minute: "2-digit", hour12: false };
    return new Date(at).toLocaleString(english ? "en-GB" : "zh-CN", day(at) === day(now) ? time : { month: "numeric", day: "numeric", ...time });
  }
  function base(code, english) {
    return code === "rate_limit" ? pick(english, "等待限流解除后继续", "Waiting for the rate limit to reset") : pick(english, "等待额度重置后继续", "Waiting for quota reset");
  }
  function label(wait, english, now) {
    const when = wait ? pick(english, `预计 ${clock(wait.at, english, now)} 恢复`, `resumes around ${clock(wait.at, english, now)}`) : "";
    return [base(wait?.code, english), when, pick(english, "可随时停止", "stop anytime")].filter(Boolean).join(" · ");
  }
  // A plan keeps the same wait as one fixed diagnostic sentence in last_error.
  function plan(text) {
    const match = PLAN_WAIT.exec(text || ""), at = match ? Date.parse(match[2]) : NaN;
    return Number.isFinite(at) ? { code: match[1], at } : null;
  }
  window.BotsTeamQuotaReset = Object.freeze({ parse, base, label, plan });
})();
