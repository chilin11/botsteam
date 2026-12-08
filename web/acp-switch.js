// One-click Antigravity account switch after a quota / rate-limit stop.
// The user decides every time: nothing here switches on its own. A click
// selects the chosen isolated account (local-only API) and then uses the
// normal "Continue" path, which resends the original goal with an honest
// handoff note; the request is never disguised.
(function () {
  "use strict";
  const STOPS = new Set(["rate_limit", "quota"]);
  const CACHE_MS = 5000;

  // Only an Antigravity task whose last Run failed on quota / rate limit.
  function applies(failure, employee) {
    return !!failure && STOPS.has(failure.code) && employee?.provider_id === "antigravity-acp";
  }

  // Other accounts that agy last reported as signed in, with their address.
  function candidates(status) {
    if (!Array.isArray(status?.accounts)) return [];
    // The local default account is neither a target nor a source: switching only
    // moves between separate accounts (same rule as automatic rotation). An
    // older status without active_account means local too.
    if ((status.active_account || "local") === "local") return [];
    // Account maintenance (update, sign-in, delete…) rejects selection with 409.
    if (status.account_maintenance) return [];
    // Windows pauses separate accounts until the agy isolation check passes; the
    // backend would reject the select (ErrIsolationUnverified), so offer none.
    const isolation = status.capabilities?.isolation_state;
    if (isolation && isolation !== "ready") return [];
    return status.accounts.filter(a => a.id !== "local" && a.id !== status.active_account && a.signed_in === true && a.email);
  }

  // The card is one neutral button: no address, no failure reason. The model gets
  // the task plus one working instruction to look at the project first.
  const instruction = () => "Before continuing, check the current project structure and the files already in place for this task, then finish the work without repeating changes that are already there.";

  // create(options): api, english(), employee(id), notice(text, isError)
  function create(options) {
    const text = (zh, en) => options.english() ? en : zh;
    let cached = null, at = 0, pending = null;
    async function status(force) {
      if (!force && cached && Date.now() - at < CACHE_MS) return cached;
      if (!pending) pending = (async () => {
        try {
          const response = await options.api("/api/antigravity");
          cached = response.ok ? await response.json() : null; // remote clients: local-only API, hide
        } catch { cached = null; }
        at = Date.now(); pending = null;
        return cached;
      })();
      return pending;
    }
    return {
      // row(onContinue): onContinue(instructions) runs the normal Continue.
      row(onContinue) {
        const el = document.createElement("div");
        el.className = "acp-switch-row"; el.hidden = true;
        let busy = false, generation = 0;
        const render = (list, ref) => {
          el.replaceChildren();
          if (!list.length) { el.hidden = true; return; }
          const target = list[0];
          const button = document.createElement("button");
          button.type = "button"; button.className = "task-message-button acp-switch-button"; button.disabled = busy;
          button.textContent = text("换号并继续", "Switch account and continue");
          button.addEventListener("click", async event => {
            event.stopPropagation();
            if (busy) return;
            busy = true; render(list, ref);
            try {
              const response = await options.api("/api/antigravity/accounts/select", { method: "POST", body: { id: target.id } });
              let data = null; try { data = await response.json(); } catch {}
              if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
              cached = data; at = Date.now();
              if (data?.active_account !== target.id) throw new Error(text("账号没有切换成功，请到设置里核对。", "The account did not switch; check Settings."));
              await onContinue(instruction());
            } catch (error) {
              options.notice(text("换号继续失败：", "Could not switch and continue: ") + (error.message || error), true);
            } finally { busy = false; update(true, ref, true); }
          });
          el.appendChild(button);
          el.hidden = false;
        };
        const update = async (visible, ref, force) => {
          const mine = ++generation;
          const employee = ref && options.employee(ref.empId);
          if (!visible || !applies(ref?.piFailure, employee)) { el.hidden = true; return false; }
          const list = candidates(await status(force));
          if (mine === generation) render(list, ref);
          return !el.hidden;
        };
        return { el, update };
      },
    };
  }

  window.BotsTeamACPSwitch = Object.freeze({ applies, candidates, create });
})();
