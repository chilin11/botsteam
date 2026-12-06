// Background polls skip ticks while the window is hidden and catch up once
// when it becomes visible again, so a backgrounded App stays quiet.
(function () {
  "use strict";
  function start(polls, env = {}) {
    const doc = env.document || document, every = env.setInterval || setInterval;
    for (const poll of polls) every(() => { if (!doc.hidden) poll.run(); }, poll.every);
    doc.addEventListener?.("visibilitychange", () => { if (!doc.hidden) for (const poll of polls) poll.run(); });
  }
  window.BotsTeamPolling = Object.freeze({ start });
})();
