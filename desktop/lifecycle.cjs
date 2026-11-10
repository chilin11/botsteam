'use strict';
// Only the ChildProcess object returned by our spawn is signalled. Never find a
// process by port/name, reuse a PID, create a second backend or kill a process group.
function stopOwnedBackend(child, { graceMs = 25000, forceMs = 5000, requestStop = owned => owned.kill('SIGTERM') } = {}) {
  if (!child?.pid) return Promise.resolve({ status: 'not-started', cleanupTimedOut: false });
  if (child.exitCode !== null || child.signalCode !== null) return Promise.resolve({
    status: 'already-exited', code: child.exitCode, signal: child.signalCode, cleanupTimedOut: false,
  });
  return new Promise(resolve => {
    let timer, forced = false, settled = false;
    const done = result => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      child.off('exit', exited);
      child.off('error', errored);
      resolve(result);
    };
    const exited = (code, signal) => done({ status: forced ? 'forced-exit' : 'exited', code, signal, cleanupTimedOut: forced });
    // A kill error is not evidence of exit; still wait for the bounded exit check.
    const errored = () => {};
    child.once('exit', exited);
    child.on('error', errored);
    const force = () => {
      if (child.exitCode !== null || child.signalCode !== null) { exited(child.exitCode, child.signalCode); return; }
      forced = true;
      timer = setTimeout(() => {
        if (child.exitCode !== null || child.signalCode !== null) exited(child.exitCode, child.signalCode);
        else done({ status: 'exit-unconfirmed', cleanupTimedOut: true });
      }, forceMs);
      try { child.kill('SIGKILL'); } catch { /* Report unconfirmed if no exit follows. */ }
    };
    timer = setTimeout(force, graceMs);
    try { requestStop(child); } catch { /* The force deadline remains bounded. */ }
    if (child.exitCode !== null || child.signalCode !== null) exited(child.exitCode, child.signalCode);
  });
}
function gracefulQuit({ app, getBackend, prepare, canQuit = async () => true, onOutcome = () => {}, graceMs, forceMs, requestStop }) {
  let started = false, ready = false, pending;
  return {
    get started() { return started; },
    get ready() { return ready; },
    get pending() { return pending; },
    beforeQuit(event) {
      if (ready) return;
      event.preventDefault();
      if (started) return;
      started = true;
      pending = (async () => {
        let allowed = false;
        try { allowed = await canQuit(); } catch { /* Unknown UI state must not discard edits. */ }
        if (!allowed) { started = false; return { status: 'cancelled', cleanupTimedOut: false }; }
        try { await prepare(); } catch { /* UI teardown cannot bypass backend cleanup. */ }
        const outcome = await stopOwnedBackend(getBackend(), { graceMs, forceMs, requestStop });
        try { onOutcome(outcome); } catch { /* Still complete the bounded shutdown. */ }
        ready = true;
        // Successful/forced exit has been observed, not merely requested.
        // A failure to observe exit is explicitly reported with a nonzero status.
        if (outcome.status === 'exit-unconfirmed') app.exit(1);
        else app.quit();
        return outcome;
      })();
    },
  };
}
module.exports = { stopOwnedBackend, gracefulQuit };
