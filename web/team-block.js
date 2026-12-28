// One team conversation per dispatch. Replies are rendered once, in speech order;
// planned-but-unspoken work stays a compact status line, never invented speech.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { pick, node: el, svg: svgEl } = window.BotsTeamDom;
  const SETTLED_OK = ["done", "approved", "skipped"];
  const THROTTLE_MS = 500;

  function plainText(markdown) {
    return String(markdown || "")
      .replace(/```[\s\S]*?(?:```|$)/g, "\n")
      .replace(/!\[[^\]]*\]\([^)]*\)/g, "")
      .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
      .replace(/<\/?[a-z][^>\n]*>/gi, " ")
      .replace(/`([^`\n]*)`/g, "$1")
      .replace(/^\s{0,3}(?:#{1,6}\s+|>\s?|[-*+•]\s+(?:\[[ xX]\]\s+)?|\d+[.)]\s+)/gm, "")
      .replace(/^\s*\|?(?:\s*:?-{2,}:?\s*\|)+\s*:?-*:?\s*$/gm, "")
      .replace(/\|/g, " ")
      .replace(/(\*\*|__|~~|\*)(?=\S)([^\n]*?\S)\1/g, "$2")
      .replace(/(^|[^\w])_(?=\S)([^_\n]*?\S)_(?!\w)/g, "$1$2")
      .replace(/[ \t]+/g, " ");
  }
  function firstSentence(text, max = 80, keepStop = false) {
    const lines = String(text || "").split("\n"), body = lines.filter(line => !/^\s{0,3}#{1,6}\s/.test(line));
    const line = plainText(body.some(part => part.trim()) ? body.join("\n") : text).split("\n").map(part => part.trim()).find(Boolean) || "";
    const match = line.match(/^.*?(?:[。！？]|[.!?](?=\s|$))/);
    let sentence = match ? match[0] : line;
    if (!keepStop) sentence = sentence.replace(/[。.]$/, "").trim();
    if (max > 0 && sentence.length > max) {
      const chars = Array.from(sentence); if (chars.length > max) sentence = chars.slice(0, max - 1).join("").trimEnd() + "…";
    }
    return sentence;
  }
  // A member reply has two readers (policy: the first plain sentence is the
  // main-chat answer, the rest is the full report). The shared conversation
  // shows only that answer, live as well as settled, so a report never streams
  // into it; the full report stays one click away here and in the detail pane.
  const squash = text => String(text || "").replace(/\s+/g, "");
  const longSpeech = block => !block?.plain && squash(plainText(block?.text)).length > squash(firstSentence(block?.text, 0, true)).length + 8;
  function issueCount(text) {
    const lines = String(text || "").split("\n").map(line => line.trim()).filter(Boolean);
    const items = lines.filter(line => /^(?:[-*+•]|\d+[.)])\s+/.test(line));
    return items.length || (lines.length ? 1 : 0);
  }
  const fileCount = handoff => new Set((handoff?.changed_files || []).filter(Boolean)).size;
  const conclusion = (handoff, reply, max = 80) => firstSentence(handoff?.headline, max) || firstSentence(handoff?.summary, max) || firstSentence(reply, max);
  // A verdict already shown by the task badge is not the reviewer's explanation.
  function memberHeadline(headline, final, state) {
    const raw = String(final || "").trim(), verdict = raw.match(/^(?:\*\*|`)?(APPROVE|CHANGES_REQUESTED|ESCALATION_REQUIRED)\b(?:\*\*|`)?[\s:：.\-–—]*/);
    const reason = firstSentence(headline, 120, true) || firstSentence(raw.slice(verdict?.[0].length || 0), 120, true);
    const badge = {APPROVE:"approved", CHANGES_REQUESTED:"changes", ESCALATION_REQUIRED:"changes"};
    return verdict && badge[verdict[1]] !== state ? [verdict[1], reason].filter(Boolean).join(" · ") : reason;
  }
  function memberContent(runs, final, task, node, headline, diagnostic) {
    const project = window.BotsTeamMessageProjection.memberSpeech, run = runs.at(-1);
    const earlier = runs.slice(0, -1).flatMap(previous => project(previous, previous.savedReply));
    const current = project(run, final), result = current.at(-1)?.final ? current.pop() : null;
    earlier.push(...current);
    const saved = terminal(task?.status) && !diagnostic ? (run?.summary || task?.result_summary || "").replace(/\n\[bounded\]$/, "") : "";
    // A distinct saved summary is still readable, but never a full reply.
    // Do not repeat a stream preview (including a cancellation's WIP copy).
    const previewCopy = saved && (run?.text?.includes(saved) || /^\[WIP\b/.test(saved));
    const summary = !result && (!earlier.length || !previewCopy) ? saved : "";
    const source = result ? "reply" : summary || headline ? "summary" : "stream";
    // A cumulative final can start with the opening speech; in that case its
    // actual final section, not a headline repeating the preamble, owns the result.
    const repeatsOpening = headline && result && result.text !== final && earlier.some(block => firstSentence(block.text, 120) === firstSentence(headline, 120));
    const compact = memberHeadline(repeatsOpening ? "" : headline, result?.text || summary, node.state);
    const delivery = result || (summary || headline ? {id:`${node.id}:delivery`, text:summary || compact, time:run?.endedAt} : null);
    return {earlier:earlier.filter(block => block.text.trim()), delivery, compact, source};
  }
  function duration(ms, english) {
    if (!Number.isFinite(ms) || ms < 0) return "";
    const s = Math.round(ms / 1000), h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), sec = s % 60;
    if (english) return h ? `${h}h ${m}m` : m ? `${m}m ${sec}s` : `${sec}s`;
    return h ? `${h} 小时 ${m} 分` : m ? `${m} 分 ${sec} 秒` : `${sec} 秒`;
  }
  function parallelAction(tools, english) {
    if (tools.size < 2) return "";
    const counts = new Map();
    let total = 0;
    for (const [id, name] of tools) {
      if (typeof id !== "string" || !id || id.includes("/")) continue;
      total++;
      const kind = ["bash","powershell"].includes(name) ? "command" : ["write","edit","apply_patch"].includes(name) ? "change"
        : ["read","read_batch","code_context"].includes(name) ? "read" : ["grep","find","ls","code_query"].includes(name) ? "search" : "other";
      counts.set(kind,(counts.get(kind)||0)+1);
    }
    if (total < 2) return "";
    const parts = [];
    let rest = total;
    for (const [kind, zh, en] of [["change","改动","Edit"],["command","命令","Command"],["read","读取","Read"],["search","查找","Search"],["other","工具","Tool"]]) {
      const n = counts.get(kind);
      if (!n) continue;
      parts.push(pick(english,zh,en) + (n > 1 ? ` ×${n}` : ""));
      rest -= n;
      if (parts.length === 2) break;
    }
    return parts.join(" · ") + (rest ? ` +${rest}` : "");
  }
  function actionText(run, english, options = {}) {
    if (run?.retry) return window.BotsTeamMessageProjection.retryText(run.retry, english);
    if (run?.phase === "waiting_quota_reset") return window.BotsTeamQuotaReset.base(run.resetWait?.code, english);
    if (run?.phase === "starting") return pick(english, "启动中", "Starting");
    const describe = window.BotsTeamActivity?.describe, last = run?.lastActivity, open = run?.tools?.size > 0;
    let text = open ? parallelAction(run.tools,english) : "";
    if (open && !text) {
      const current = last && !last.ended ? last : {tool: [...run.tools.values()].at(-1), args: {}};
      const args = current.args || {}, title = (describe && describe({name: current.tool, args: {}}, english).title) || current.tool || pick(english, "调用工具", "Tool");
      const redact = window.BotsTeamActivity?.redact || (value => String(value)), object = args.path ? redact(options.path ? options.path(args.path) : args.path)
        : args.command ? redact(String(args.command).split("\n")[0].trim()).slice(0, 40) : "";
      text = object ? `${title} · ${object}` : title;
    } else if (!open) {
      if (run?.messageOpen && !run.lastStream) text = pick(english,"等待模型输出","Waiting for model output");
      else if (run?.lastStream === "tool" || run?.messageOpen === false || run?.phase === "responding" && !run.lastStream) text = pick(english,"等待响应","Waiting for response");
      else text = run?.lastStream === "text" ? pick(english, "撰写中", "Writing") : pick(english, "思考中", "Thinking");
    }
    const todos = options.todos;
    if (Array.isArray(todos) && todos.length) {
      const counted = todos.filter(item => item.status !== "cancelled"), done = counted.filter(item => item.status === "completed").length;
      if (counted.length && done < counted.length) text += english ? ` (${done}/${counted.length})` : `（${done}/${counted.length}）`;
    }
    return text;
  }

  function extras(plans, children) {
    const named = new Set((plans || []).flatMap(plan => (plan?.tasks || []).map(work => work.task_id).filter(Boolean)));
    return (children || []).filter(task => !named.has(task.id));
  }
  // Each durable dispatch owns a separate pipeline. Legacy/unplanned children
  // stay with the dispatch preceding their creation, including after replay.
  function batch(entry, entries, children) {
    const all = entries.length ? entries : [entry], index = Math.max(0, all.findIndex(item => item.id === entry.id));
    const previous = new Set(all.slice(0, index).flatMap(item => (item.plan.tasks || []).map(work => work.task_id).filter(Boolean)));
    const plan = {...entry.plan, tasks: (entry.plan.tasks || []).filter(work => !work.task_id || !previous.has(work.task_id))};
    const extra = extras(all.map(item => item.plan), children).filter(task => {
      const created = Date.parse(task.created_at) || 0;
      let owner = 0;
      for (let i = 1; i < all.length; i++) { const at = Date.parse(all[i].time || all[i].created_at) || 0; if (at && created >= at) owner = i; }
      return owner === index;
    });
    return {plan, extra, number: index + 1};
  }
  function taskNodes(plans, tasksByID, nameOf, english, extraTasks = []) {
    const pipeline = window.BotsTeamPipeline, seen = new Set(), nodes = [];
    for (const [index, plan] of (Array.isArray(plans) ? plans : [plans]).filter(Boolean).entries()) {
      const view = pipeline.view(plan, tasksByID, nameOf, english), identity = work => work.task_id || `plan:${index}:${work.key}`;
      const ids = new Map([...view.nodes.values()].map(node => [node.work.key, identity(node.work)]));
      for (const node of view.nodes.values()) {
        if (!node.work.task_id) continue; // an unissued plan idea is not a team participant
        const id = identity(node.work), task = tasksByID.get(node.work.task_id);
        const dependencies = [...new Set([...(task?.dependency_task_ids || []), ...(node.work.depends_on || []).map(key => ids.get(key)).filter(Boolean)])];
        if (!seen.has(id)) { seen.add(id); nodes.push({...node, id, dependencies}); }
      }
    }
    const unplanned = extraTasks.filter(task => !seen.has(task.id)), works = unplanned.map(task => ({key: task.id, task_id: task.id, title: task.title, assigned_employee_id: task.assigned_employee_id, depends_on: task.dependency_task_ids || [], kind: task.kind, read_only: !!task.read_only}));
    const lookup = {tasks: [...works, ...[...tasksByID.values()].filter(task => !unplanned.includes(task)).map(task => ({key: task.id, task_id: task.id, assigned_employee_id: task.assigned_employee_id}))]};
    for (const work of works) nodes.push({id: work.task_id, work, dependencies: work.depends_on, ...pipeline.nodeState(work, tasksByID.get(work.task_id), lookup, tasksByID, nameOf, english)});
    return nodes;
  }
  // Aggregate only counts and per-Bot stop ownership, never the reply bodies.
  function model(plans, tasksByID, nameOf, english = false, extraTasks = []) {
    return groupMembers(taskNodes(plans, tasksByID, nameOf, english, extraTasks), tasksByID, nameOf);
  }
  function groupMembers(nodes, tasksByID, nameOf) {
    const rows = new Map();
    for (const node of nodes) {
      const task = tasksByID.get(node.work.task_id), employeeID = task?.assigned_employee_id || node.work.assigned_employee_id || "";
      if (!rows.has(employeeID)) rows.set(employeeID, []);
      rows.get(employeeID).push({work: node.work, task, node});
    }
    return [...rows].map(([employeeID, items]) => {
      const live = items.filter(item => item.task && !terminal(item.task.status));
      const active = live.find(item => item.task.status === "running" && !item.task.control?.user_interrupted) || live[0];
      const issue = items.find(item => ["failed", "changes", "blocked", "stopped"].includes(item.node.state));
      const current = active || issue || items[items.length - 1], stopping = live.length > 0 && live.every(item => item.task.control?.user_interrupted);
      return {employeeID, name: nameOf(employeeID), task: current.task || null, work: current.work, taskID: current.task?.id || current.work.task_id || "",
        taskIDs: items.map(item => item.task?.id || item.work.task_id).filter(Boolean), liveTaskIDs: live.map(item => item.task.id),
        live: live.length > 0, known: items.every(item => item.task), count: items.length, state: stopping ? "stopping" : current.node.state, label: current.node.label};
    });
  }
  function rowContent(row, info = {}, english = false) {
    const task = row.task || {}, reply = String(info.reply ?? task.result_summary ?? ""), handoff = info.handoff || null, meta = [];
    if (row.count > 1) meta.push({kind: "count", text: pick(english, `${row.count} 项`, `${row.count} tasks`)});
    let text = row.label, tone = "";
    const afterVerdict = () => firstSentence(reply.split("\n").slice(1).join("\n"));
    switch (row.state) {
      case "running": text = actionText(info.run, english, info); break;
      case "approval": text = row.label + (info.capability ? ` · ${info.capability}` : ""); tone = "amber"; break;
      case "stopping": text = pick(english, "停止中…", "Stopping…"); break;
      case "done": text = conclusion(handoff, reply) || row.label; break;
      case "approved": { const rest = conclusion(handoff, "") || afterVerdict(); text = rest ? `${row.label} · ${rest}` : row.label; break; }
      case "changes": {
        const reason = reply.startsWith("ESCALATION_REQUIRED:") ? firstSentence(reply.slice(20)) : afterVerdict();
        text = reason ? `${row.label} · ${reason}` : row.label; tone = "amber";
        const open = issueCount(handoff?.unresolved_issues);
        if (open) meta.push({kind: "issues", text: pick(english, `${open} 条遗留`, `${open} open item${open === 1 ? "" : "s"}`)});
        break;
      }
      case "failed": text = firstSentence(reply) || row.label; tone = "rose"; break;
      default: break;
    }
    if (SETTLED_OK.includes(row.state) && handoff) { const files = fileCount(handoff); meta.push({kind: "files", text: pick(english, `${files} 个文件`, `${files} file${files === 1 ? "" : "s"}`)}); }
    const full = row.state === "done" ? conclusion(handoff, reply, 0) || text : row.state === "failed" ? firstSentence(reply, 0) || text : text;
    return {text, full, tone, meta};
  }
  function summary(rows, english, times = {}) {
    const total = rows.length, settled = rows.filter(row => !row.live && row.known !== false).length;
    const failed = rows.filter(row => row.state === "failed").length, waiting = rows.filter(row => row.state === "approval").length;
    const allSettled = total > 0 && settled === total, allOk = allSettled && rows.every(row => SETTLED_OK.includes(row.state));
    const other = rows.filter(row => ["changes", "blocked", "stopped"].includes(row.state)).length;
    const issues = [failed ? pick(english, `${failed} 项失败`, `${failed} failed`) : "", waiting ? pick(english, `${waiting} 项等你`, `${waiting} waiting for you`) : "", other ? pick(english, `${other} 项需复核`, `${other} to review`) : ""].filter(Boolean);
    let progress = `${settled} / ${total} ${pick(english, "完成", "done")}`;
    if (issues.length) progress = issues.join(" · ");
    else if (allSettled) { const took = duration(times.end - times.start, english); progress += took ? ` · ${took}` : ""; }
    return {total, settled, failed, waiting, allSettled, allOk, progress, tone: issues.length ? "rose" : ""};
  }

  function liveWork(node, task, run, todos, english) {
    const title = task.title || node.work.title || "";
    const working = node.state === "running" && !run?.terminal && !run?.retry && !["starting","compacting","saving_attachments"].includes(task.phase);
    if (!working) return {title, detail:""};
    const list = Array.isArray(todos) ? todos : [];
    const current = list.find(item => item.status === "in_progress")?.content?.trim();
    const pending = list.filter(item => item.status === "pending" && item.content?.trim());
    const left = pending.length;
    const next = left ? pick(english, `待办 ${left} 项 · ${pending[0].content}`, `${left} pending · ${pending[0].content}`) : "";
    return {title:current || title, detail:next};
  }
  const setText = (node, text) => { if (node.textContent !== text) node.textContent = text; };
  const reconcile = (parent, desired) => { for (let i = 0; i < desired.length; i++) if (parent.children[i] !== desired[i]) parent.insertBefore(desired[i], parent.children[i] || null); for (const node of Array.from(parent.children)) if (!desired.includes(node)) node.remove(); };

  // Orthogonal polyline with rounded corners: long links and the narrow-window gutter.
  function rounded(points, radius = 10) {
    const clean = [];
    for (const pt of points) {
      const prev = clean[clean.length - 1];
      if (!prev || Math.hypot(pt[0] - prev[0], pt[1] - prev[1]) >= 0.5) clean.push(pt);
    }
    const simplified = [];
    for (const pt of clean) {
      while (simplified.length >= 2) {
        const a = simplified[simplified.length - 2], b = simplified[simplified.length - 1];
        if ((Math.abs(a[0] - b[0]) < 0.5 && Math.abs(b[0] - pt[0]) < 0.5) || (Math.abs(a[1] - b[1]) < 0.5 && Math.abs(b[1] - pt[1]) < 0.5)) simplified.pop();
        else break;
      }
      simplified.push(pt);
    }
    if (simplified.length <= 2) return `M${simplified[0][0]},${simplified[0][1]} L${simplified[simplified.length - 1][0]},${simplified[simplified.length - 1][1]}`;
    let d = `M${simplified[0][0]},${simplified[0][1]}`;
    for (let i = 1; i < simplified.length - 1; i++) {
      const [px, py] = simplified[i - 1], [x, y] = simplified[i], [nx, ny] = simplified[i + 1];
      const r = Math.min(radius, Math.hypot(x - px, y - py) / 2, Math.hypot(nx - x, ny - y) / 2);
      d += ` L${x - Math.sign(x - px) * r},${y - Math.sign(y - py) * r} Q${x},${y} ${x + Math.sign(nx - x) * r},${y + Math.sign(ny - y) * r}`;
    }
    const last = simplified[simplified.length - 1]; return `${d} L${last[0]},${last[1]}`;
  }

  // Corridor-aware horizontal router: adjacent lanes use smooth Bezier curves;
  // long/skip edges prefer unobstructed inner gaps between rows (straight through
  // when clear), and fall back to a dedicated bottom bypass channel below cards
  // instead of colliding with lane headers or card top badges.
  function horizontalRoutes(view, positions, P) {
    const routes = new Map();
    const edgeKey = edge => JSON.stringify([edge.from, edge.to, edge.kind]);
    const incoming = new Map();
    for (const edge of view.edges) {
      (incoming.get(edge.to) || incoming.set(edge.to, []).get(edge.to)).push(edge);
    }
    const targetPortY = new Map();
    for (const [toID, list] of incoming) {
      const to = positions.get(toID), cy = to.y + to.h / 2;
      if (list.length === 1) { targetPortY.set(edgeKey(list[0]), cy); continue; }
      const ordered = [...list].sort((a, b) => {
        const fa = positions.get(a.from), fb = positions.get(b.from);
        return (fa.y + fa.h / 2) - (fb.y + fb.h / 2) || fb.column - fa.column || String(a.from).localeCompare(String(b.from));
      });
      const step = Math.min(16, Math.floor((to.h - 36) / (ordered.length - 1)));
      const start = cy - step * (ordered.length - 1) / 2;
      ordered.forEach((edge, i) => targetPortY.set(edgeKey(edge), start + i * step));
    }

    const colSpan = new Map();
    let maxCardBottom = P.pad + P.heading + P.height;
    for (const node of view.nodes) {
      maxCardBottom = Math.max(maxCardBottom, node.y + node.h);
      const cur = colSpan.get(node.column) || {left: node.x, right: node.x + node.w};
      cur.left = Math.min(cur.left, node.x); cur.right = Math.max(cur.right, node.x + node.w);
      colSpan.set(node.column, cur);
    }

    const topFloor = P.pad + P.heading + 4; // strictly below lane headings
    const usedCorridors = []; // {y, minX, maxX}
    const exitSlots = new Map(), enterSlots = new Map();
    const overlapsUsed = (y, minX, maxX, tol = 6) => usedCorridors.some(c => Math.abs(c.y - y) < tol && c.minX < maxX && minX < c.maxX);
    const hasTopBadge = node => !!(node.review || node.reference || node.readOnly);
    const mergedBands = nodes => {
      const raw = nodes.map(n => [n.y - (hasTopBadge(n) ? 13 : 6), n.y + n.h + 6]).sort((a, b) => a[0] - b[0]);
      const merged = [];
      for (const band of raw) {
        const last = merged[merged.length - 1];
        if (!last || band[0] > last[1]) merged.push([...band]);
        else last[1] = Math.max(last[1], band[1]);
      }
      return merged;
    };
    const isClearInBands = (y, bands) => y >= topFloor && bands.every(b => y <= b[0] || y >= b[1]);

    let maxBottomY = maxCardBottom;
    // Route shorter spans first so nested bypass arcs wrap cleanly without crossing.
    const orderedEdges = [...view.edges].sort((a, b) => {
      const fa = positions.get(a.from), ta = positions.get(a.to), fb = positions.get(b.from), tb = positions.get(b.to);
      return Math.abs(ta.column - fa.column) - Math.abs(tb.column - fb.column);
    });
    for (const edge of orderedEdges) {
      const key = edgeKey(edge), from = positions.get(edge.from), to = positions.get(edge.to);
      const sx = from.x + from.w, sy = from.y + from.h / 2, tx = to.x - 1, ey = targetPortY.get(key) ?? (to.y + to.h / 2);
      const tip = `M${tx - 7},${ey - 3.8} L${tx},${ey} L${tx - 7},${ey + 3.8} L${tx - 5.2},${ey} Z`;
      if (to.column === from.column + 1) {
        const mid = (sx + tx) / 2;
        const d = Math.abs(sy - ey) < 0.5 ? `M${sx},${sy} H${tx - 5}` : `M${sx},${sy} C${mid},${sy} ${mid},${ey} ${tx - 5},${ey}`;
        routes.set(key, {d, tip});
        continue;
      }

      const forward = to.column > from.column + 1;
      const minX = Math.min(sx, tx), maxX = Math.max(sx, tx);
      const between = forward ? view.nodes.filter(n => n.column > from.column && n.column < to.column) : [];
      const bands = mergedBands(between);

      // 1. Direct straight horizontal corridor when unobstructed.
      if (forward && Math.abs(sy - ey) <= 2 && isClearInBands(sy, bands) && !overlapsUsed(sy, minX, maxX)) {
        usedCorridors.push({y: sy, minX, maxX});
        routes.set(key, {d: `M${sx},${sy} H${tx - 5}`, tip});
        continue;
      }

      // 2. Collect clear inner corridors between rows (or above/below shorter intermediate columns).
      let chosenY = null;
      if (forward) {
        const prefer = (sy + ey) / 2;
        const gapRanges = [];
        if (!bands.length) {
          gapRanges.push([topFloor, maxCardBottom - 4]);
        } else {
          if (bands[0][0] >= topFloor + 6) gapRanges.push([topFloor, bands[0][0]]);
          for (let i = 0; i < bands.length - 1; i++) {
            if (bands[i + 1][0] - bands[i][1] >= 4) gapRanges.push([bands[i][1], bands[i + 1][0]]);
          }
          if (bands[bands.length - 1][1] <= maxCardBottom - 6) gapRanges.push([bands[bands.length - 1][1], maxCardBottom - 4]);
        }
        const candidates = [];
        for (const [lo, hi] of gapRanges) {
          const mid = (lo + hi) / 2;
          const basePoints = [mid];
          if (hi - lo >= 20) basePoints.push(Math.max(lo + 4, Math.min(hi - 4, prefer)));
          for (const base of basePoints) {
            for (const delta of [0, 7, -7, 14, -14]) {
              const y = base + delta;
              if (y >= lo && y <= hi && !overlapsUsed(y, minX, maxX)) {
                candidates.push(y);
                break;
              }
            }
          }
        }
        if (candidates.length) {
          candidates.sort((a, b) => (Math.abs(a - sy) + Math.abs(a - ey)) - (Math.abs(b - sy) + Math.abs(b - ey)));
          chosenY = candidates[0];
        }
      }

      // 3. Dedicated bottom bypass channel (never collides with top lane headers or badges).
      if (chosenY === null) {
        let track = 0;
        while (overlapsUsed(maxCardBottom + 16 + track * 10, minX, maxX, 8)) track++;
        chosenY = maxCardBottom + 16 + track * 10;
        maxBottomY = Math.max(maxBottomY, chosenY);
      }

      usedCorridors.push({y: chosenY, minX, maxX});
      const exitKey = `${from.column}:${chosenY < sy ? "u" : "d"}`;
      const enterKey = `${to.column}:${chosenY < ey ? "u" : "d"}`;
      const exitSlot = exitSlots.get(exitKey) || 0; exitSlots.set(exitKey, exitSlot + 1);
      const enterSlot = enterSlots.get(enterKey) || 0; enterSlots.set(enterKey, enterSlot + 1);
      const nextCol = colSpan.get(from.column + 1), prevCol = colSpan.get(to.column - 1);
      const gapRight = nextCol ? Math.max(24, nextCol.left - sx) : P.gapX;
      const gapLeft = prevCol ? Math.max(24, tx - prevCol.right) : P.gapX;
      const exitX = Math.min(view.width - 6, sx + Math.min(gapRight * 0.56, 13 + (exitSlot % 4) * 5));
      const enterX = Math.max(6, tx - Math.min(gapLeft * 0.56, 14 + (enterSlot % 4) * 5));
      const pts = [[sx, sy]];
      if (Math.abs(chosenY - sy) >= 1) pts.push([exitX, sy], [exitX, chosenY]);
      if (Math.abs(chosenY - ey) >= 1) pts.push([enterX, chosenY], [enterX, ey]);
      pts.push([tx - 5, ey]);
      routes.set(key, {d: rounded(pts, 12), tip});
    }

    const height = Math.max(view.height, maxBottomY > maxCardBottom ? maxBottomY + P.pad : view.height);
    return {routes, height, maxCardBottom};
  }
  // Real per-node execution progress derived only from observed tool calls, live
  // activity, and published checklists (never fabricated or time-estimated).
  // Each card answers, from observed data only: how long (Run wall time), progress
  // (the member's published checklist; tool steps are activity, not progress),
  // speed (request-paired output tok/s) and usage (Run-scoped tokens). A long
  // open call has its own clock; quiet time is neither a failure nor an ETA.
  const QUIET_MS = 60000;
  function nodeProgress(node, runs, todos, pathFn, english, task, now = Date.now()) {
    const P = window.BotsTeamPipeline;
    if (node.coordinator) return {steps: 0, todoDone: 0, todoTotal: 0, progress: "", status: node.label, detail: "", metrics: null, quiet: false};
    const list = (Array.isArray(runs) ? runs : []).filter(Boolean), m = P.metrics(list, task, now), steps = m.steps;
    const activeTodos = Array.isArray(todos) ? todos.filter(item => item.status !== "cancelled") : [];
    const todoTotal = activeTodos.length, todoDone = activeTodos.filter(item => item.status === "completed").length;
    const latest = list.at(-1);
    let status = node.state === "running" && latest?.retry ? actionText(latest, english) : node.label, quiet = false;
    if (node.state === "running" && m.live && latest && !latest.retry && !latest.approvals?.size && !latest.questions?.size && !["compacting","saving_attachments"].includes(task?.phase)) {
      if (latest.tools?.size) {
        const projection = window.BotsTeamMessageProjection;
        const wait = projection?.observedWait?.(latest,"tool");
        if (wait) status = projection.waitText(wait,english,now,true) || status;
      } else {
        const span = now - Date.parse(latest.lastAt || latest.time);
        if (span >= QUIET_MS) { status = pick(english, `${P.clock(span)} 无新输出`, `No output for ${P.clock(span)}`); quiet = true; }
      }
    }
    const progress = todoTotal > 0 ? `${todoDone}/${todoTotal}` : SETTLED_OK.includes(node.state) ? pick(english, "完成", "Done") : "";
    const parts = [];
    // Live clocks stay out of the accessible name so it does not change every second.
    if (m.elapsed !== null && !m.live) parts.push(pick(english, `执行耗时 ${duration(m.elapsed, english)}`, `Run time ${duration(m.elapsed, english)}`) + (m.runs > 1 ? pick(english, `（${m.runs} 次运行）`, ` (${m.runs} runs)`) : ""));
    if (todoTotal > 0) parts.push(pick(english, `清单 ${todoDone}/${todoTotal}`, `Checklist ${todoDone}/${todoTotal}`));
    if (steps > 0) parts.push(pick(english, `已执行 ${steps} 步`, `${steps} ${steps === 1 ? "step" : "steps"} run`));
    if (m.speed) parts.push(pick(english, `输出 ${P.rate(m.speed.tps)} tok/s`, `Output ${P.rate(m.speed.tps)} tok/s`) + (m.speed.partial ? pick(english, "（部分采样）", " (partial)") : ""));
    if (m.tokens) parts.push(`Tokens ${P.tokenCount(m.tokens.total)}` + pick(english, `（输入 ${P.tokenCount(m.tokens.input)} · 输出 ${P.tokenCount(m.tokens.output)} · 缓存 ${P.tokenCount(m.tokens.cacheRead + m.tokens.cacheWrite)}）`, ` (in ${P.tokenCount(m.tokens.input)} · out ${P.tokenCount(m.tokens.output)} · cache ${P.tokenCount(m.tokens.cacheRead + m.tokens.cacheWrite)})`));
    return {steps, todoDone, todoTotal, progress, status, quiet, metrics: m, detail: parts.join(" · ")};
  }
  let diagramID = 0;
  // The diagram is a task navigator, not another member list or progress estimate.
  // It opens by default; who is working and which route is live carry the emphasis.
  class DelegationDiagram {
    constructor(options) {
      this.o = options; this.open = true; this.items = new Map(); this.paths = new Map(); this.order = new Map(); this.lanes = []; this.cols = [];
      this.el = el("section", "team-structure");
      const header = el("div", "team-structure-header");
      this.toggle = el("button", "team-structure-toggle"); this.toggle.type = "button";
      const icon = svgEl("svg", {viewBox: "0 0 20 20", width: 20, height: 20, "aria-hidden": "true"});
      icon.append(svgEl("path", {d: "M5 6v8m0-4h7a3 3 0 0 0 3-3V6M12 10a3 3 0 0 1 3 3v1", fill: "none", stroke: "currentColor", "stroke-width": 1.3}),
        ...[[5,4],[5,16],[15,4],[15,16]].map(([cx, cy]) => svgEl("circle", {cx, cy, r: 2, fill: "currentColor"})));
      this.heading = el("span", "team-structure-heading"); this.count = el("span", "team-structure-count");
      this.sources = el("span", "team-structure-count");
      const chevron = el("span", "team-structure-chevron", "⌄"); chevron.setAttribute("aria-hidden", "true");
      this.toggle.append(icon, this.heading, this.count, this.sources, chevron);
      this.signal = el("span", "team-structure-signal");
      this.progressTrack = el("div", "team-structure-progress"); this.progressTrack.setAttribute("aria-hidden", "true");
      this.progressDone = el("span", "team-structure-progress-done"); this.progressLive = el("span", "team-structure-progress-live");
      this.progressTrack.append(this.progressDone, this.progressLive);
      // Batch HUD: wall time, settled/total, output speed and tokens of the members.
      this.stats = el("span", "team-structure-stats"); this.stat = {};
      for (const kind of ["time", "progress", "speed", "tokens"]) {
        const chip = el("span", "team-structure-stat"), value = el("span", "team-structure-stat-value");
        chip.dataset.kind = kind; chip.append(value); chip.hidden = true;
        this.stat[kind] = {chip, value}; this.stats.append(chip);
      }
      header.append(this.toggle, this.stats, this.signal, this.progressTrack);
      this.scroll = el("div", "team-structure-scroll"); this.scroll.id = `delegation-diagram-${++diagramID}`;
      this.scroll.setAttribute("tabindex", "0"); this.scroll.setAttribute("role", "group"); this.toggle.setAttribute("aria-controls", this.scroll.id);
      this.canvas = el("div", "team-structure-canvas"); this.svg = svgEl("svg", {"aria-hidden": "true"}); this.canvas.append(this.svg); this.scroll.append(this.canvas);
      this.legend = el("div", "team-structure-legend"); this.connection = el("span", "team-structure-key"); this.activity = el("span", "team-structure-key is-active");
      this.hint = el("span", "team-structure-hint"); this.legend.append(this.connection, this.activity, this.hint);
      this.el.append(header, this.scroll, this.legend);
      // Only a reader's own toggle plays the reveal; mounting history never animates.
      this.toggle.addEventListener("click", () => { this.open = !this.open; this.el.dataset.motion = this.open ? "in" : ""; this.setOpen(); this.reflow(); });
      this.svg.addEventListener("animationend", () => { this.el.dataset.motion = ""; });
      // Looping light only costs GPU while someone can see it; pause it once scrolled away.
      if (typeof IntersectionObserver === "function") new IntersectionObserver(entries => {
        for (const entry of entries) this.el.dataset.offscreen = String(!entry.isIntersecting);
      }, {rootMargin: "120px 0px"}).observe(this.el);
    }
    setOpen() {
      this.scroll.hidden = this.legend.hidden = !this.open; this.el.dataset.open = String(this.open);
      this.toggle.setAttribute("aria-expanded", String(this.open));
    }
    reveal(button) {
      // Native Tab may accept a partly clipped card. Reveal the whole target only
      // inside this diagram, without moving the surrounding conversation.
      if (!this.scroll.clientWidth) return;
      for (const [offset, size, start, extent] of [["scrollLeft", "clientWidth", "offsetLeft", "offsetWidth"], ["scrollTop", "clientHeight", "offsetTop", "offsetHeight"]]) {
        const min = button[start] - 10, max = button[start] + button[extent] + 10;
        if (min < this.scroll[offset]) this.scroll[offset] = Math.max(0, min);
        else if (max > this.scroll[offset] + this.scroll[size]) this.scroll[offset] = max - this.scroll[size];
      }
    }
    highlight() {
      const id = this.focused || this.hovered || ""; this.el.dataset.highlight = String(!!id);
      for (const item of this.paths.values()) item.group.setAttribute("data-related", String(item.edge.from === id || item.edge.to === id));
      const related = new Set([id]);
      for (const item of this.paths.values()) if (item.edge.from === id || item.edge.to === id) { related.add(item.edge.from); related.add(item.edge.to); }
      for (const [key, item] of this.items) item.button.dataset.related = String(related.has(key));
    }
    reflow() { if (this.input && (this.el.clientWidth || 0) !== this.measured) this.update(this.input); }
    layout(view) {
      const P = window.BotsTeamPipeline.DIAGRAM, measured = this.el.clientWidth || 0;
      this.measured = measured; this.vertical = measured > 0 && measured < 660;
      this.el.dataset.axis = this.vertical ? "vertical" : "horizontal";
      if (!this.vertical) {
        // Spare width goes into the lane gaps (gentler curves); CSS centres whatever is left.
        const gaps = view.lanes.length - 1, add = gaps > 0 && measured > view.width ? Math.min(60, Math.floor((measured - view.width) / gaps)) : 0;
        return add ? {...view, nodes: view.nodes.map(item => ({...item, x: item.x + item.column * add})), lanes: view.lanes.map((lane, index) => ({...lane, x: lane.x + index * add})), width: view.width + gaps * add} : view;
      }
      // Narrow windows flow top to bottom: each lane is a centred row of equal cards
      // (wrapping only when too narrow), so routes leave a card's bottom for the next lane.
      const gap = 14, minW = 140, maxW = 320, avail = Math.max(minW, measured - P.pad * 2);
      const most = Math.max(1, ...view.lanes.map((_, column) => view.nodes.filter(item => item.column === column && !item.coordinator).length));
      const perRow = Math.max(1, Math.min(most, Math.floor((avail + gap) / (minW + gap))));
      const w = Math.min(maxW, Math.floor((avail - (perRow - 1) * gap) / perRow)), hubW = Math.min(avail, Math.max(w, 240));
      const positions = new Map(), lanes = []; let y = P.pad;
      for (const [column, lane] of view.lanes.entries()) {
        const items = view.nodes.filter(item => item.column === column), laneY = y, rows = Math.ceil(items.length / perRow); let left = Infinity, right = -Infinity;
        y += P.heading;
        for (let row = 0; row < rows; row++) {
          const chunk = items.slice(row * perRow, (row + 1) * perRow), cw = chunk[0].coordinator ? hubW : w, h = chunk[0].coordinator ? 52 : P.height;
          const span = chunk.length * cw + (chunk.length - 1) * gap, x0 = P.pad + Math.floor((avail - span) / 2);
          chunk.forEach((item, index) => positions.set(item.id, {...item, x: x0 + index * (cw + gap), y, w: cw, h, row, lastRow: row === rows - 1}));
          left = Math.min(left, x0); right = Math.max(right, x0 + span); y += h + P.gapY;
        }
        lanes.push({...lane, x: left, y: laneY, w: right - left});
      }
      const nodes = view.nodes.map(item => positions.get(item.id));
      return {...view, nodes, lanes, gap, gutter: Math.max(...nodes.map(item => item.x + item.w)) + 8, width: P.pad * 2 + avail, height: y - P.gapY + P.pad};
    }
    update(input) {
      this.input = input; const english = !!input.english, P = window.BotsTeamPipeline;
      for (const node of input.nodes) if (input.tasksByID.has(node.work.task_id) && !this.order.has(node.id)) this.order.set(node.id, this.order.size);
      const view = this.layout(P.diagram(input.nodes, input.root, input.tasksByID, input.nameOf, english, this.order));
      this.el.hidden = !view.total; this.setOpen();
      setText(this.heading, pick(english, "任务结构图", "Task structure")); setText(this.count, pick(english, `${view.total} 项`, `${view.total} task${view.total === 1 ? "" : "s"}`));
      const sources = view.nodes.filter(node => node.reference).length;
      this.sources.hidden = !sources; setText(this.sources, pick(english, `· ${sources} 个前序来源`, `· ${sources} prior source${sources === 1 ? "" : "s"}`));
      // Name who is working, so the answer is visible even while the graph is folded.
      const runners = [...new Set(view.nodes.filter(node => node.state === "running" && !node.reference && !node.coordinator).map(node => node.name))];
      setText(this.signal, view.attention ? pick(english, `${view.attention} 项需关注`, `${view.attention} need attention`)
        : view.running ? runners.length && runners.length <= 2 ? `${runners.join(" · ")} ${pick(english, "执行中", "working")}` : pick(english, `${view.running} 项执行中`, `${view.running} working`)
        : pick(english, "任务关系", "Task connections"));
      this.signal.dataset.tone = this.el.dataset.tone = view.attention ? "attention" : view.running ? "running" : "quiet";
      const realNodes = view.nodes.filter(node => !node.reference && !node.coordinator);
      const settledCount = realNodes.filter(node => SETTLED_OK.includes(node.state) || ["failed", "changes", "blocked", "stopped"].includes(node.state)).length;
      const doneRatio = realNodes.length ? settledCount / realNodes.length : 0;
      const liveRatio = realNodes.length ? Math.min(1 - doneRatio, view.running / realNodes.length) : 0;
      this.progressTrack.dataset.tone = view.attention ? "attention" : view.running ? "running" : doneRatio >= 1 && realNodes.length ? "done" : "idle";
      this.progressDone.style.transform = `scaleX(${doneRatio})`;
      this.progressLive.style.left = `${(doneRatio * 100).toFixed(2)}%`;
      this.progressLive.style.transform = `scaleX(${liveRatio})`;
      this.scroll.setAttribute("aria-label", pick(english, "真实任务关系图；Tab 选择节点，Enter 查看详情", "Real task graph; Tab to a task, Enter for details"));
      setText(this.connection, pick(english, "任务关系", "Task connection")); setText(this.activity, pick(english, "执行中", "Working"));
      setText(this.hint, pick(english, "点击节点查看详情", "Select a task to inspect"));
      const positions = new Map(view.nodes.map(node => [node.id, node]));
      const signature = JSON.stringify([view, english]);
      if (signature === this.signature) {
        this.updateProgress(view, positions, english);
        return;
      }
      this.signature = signature;
      const keepEdges = new Set();
      const routed = this.vertical ? null : horizontalRoutes(view, positions, P.DIAGRAM);
      const canvasHeight = routed ? routed.height : view.height;
      this.canvas.style.width = `${view.width}px`; this.canvas.style.height = `${canvasHeight}px`;
      this.svg.setAttribute("width", view.width); this.svg.setAttribute("height", canvasHeight);
      for (let i = 0; i < view.lanes.length; i++) {
        const laneNodes = view.nodes.filter(node => node.column === i);
        const laneState = laneNodes[0]?.coordinator ? "coordinator"
          : laneNodes.every(node => node.reference) ? "reference"
          : laneNodes.some(node => node.state === "failed") ? "failed"
          : laneNodes.some(node => ["approval", "changes", "blocked"].includes(node.state)) ? "attention"
          : laneNodes.some(node => node.state === "running") ? "running"
          : laneNodes.length && laneNodes.every(node => SETTLED_OK.includes(node.state)) ? "done" : "idle";
        const lane = this.lanes[i] ||= el("div", "team-structure-lane");
        lane.style.left = `${view.lanes[i].x}px`; lane.style.top = `${view.lanes[i].y}px`; lane.style.width = `${view.lanes[i].w}px`;
        lane.dataset.laneState = laneState; setText(lane, view.lanes[i].label); lane.setAttribute("aria-hidden", "true");
        if (!this.vertical) {
          const col = this.cols[i] ||= el("div", "team-structure-col");
          const padX = 6, left = Math.max(4, view.lanes[i].x - padX), right = Math.min(view.width - 4, view.lanes[i].x + view.lanes[i].w + padX);
          col.style.left = `${left}px`; col.style.top = `${P.DIAGRAM.pad - 6}px`;
          col.style.width = `${right - left}px`; col.style.height = `${routed.maxCardBottom - P.DIAGRAM.pad + 14}px`;
          col.dataset.laneState = laneState; col.setAttribute("aria-hidden", "true");
        }
      }
      for (const lane of this.lanes.splice(view.lanes.length)) lane.remove();
      for (const col of this.cols.splice(this.vertical ? 0 : view.lanes.length)) col.remove();
      for (const [index, edge] of view.edges.entries()) {
        const key = JSON.stringify([edge.from, edge.to, edge.kind]); keepEdges.add(key);
        let item = this.paths.get(key);
        if (!item) {
          const group = svgEl("g", {class: `team-structure-route is-${edge.kind}`, "data-from": edge.from, "data-to": edge.to});
          // The solid edge is the relation; the flow layer only moves while the route is live.
          const title = svgEl("title"), path = svgEl("path", {class: "team-structure-edge"}), flow = svgEl("path", {class: "team-structure-flow", pathLength: 100}), arrow = svgEl("path", {class: "team-structure-arrow"});
          const halo = svgEl("path", {class: "team-structure-halo"});
          group.append(title, halo, path, flow, arrow); item = {group, title, halo, path, flow, arrow, edge}; this.paths.set(key, item); this.svg.append(group);
        }
        const from = positions.get(edge.from), to = positions.get(edge.to);
        const route = P.routeState(edge, from, to, english);
        item.group.setAttribute("data-state", route.state); setText(item.title, (edge.kind === "rework" ? pick(english, "审查返工 · ", "Review fixes · ") : "") + route.label);
        let d, tip;
        if (this.vertical) {
          // Top to bottom: leave the source's bottom centre, enter the target's top centre.
          // Next-lane links curve straight down. A link that would cross a card (wrapped
          // rows, long links, malformed cycles) runs down the nearest clear gap between
          // cards; only when no gap is clear does it fall back to the side gutter.
          const bx = from.x + from.w / 2, by = from.y + from.h, tx = to.x + to.w / 2, top = to.y - 1, end = top - 5;
          if (to.column === from.column + 1 && to.row === 0 && from.lastRow) {
            const mid = (by + end) / 2; d = bx === tx ? `M${bx},${by} V${end}` : `M${bx},${by} C${bx},${mid} ${tx},${mid} ${tx},${end}`;
          } else {
            const shift = index % 3 * 2, y1 = by + 9 + shift, y2 = top - 9 - shift, low = Math.min(y1, y2), high = Math.max(y1, y2);
            const clear = x => view.nodes.every(node => x < node.x - 2 || x > node.x + node.w + 2 || node.y + node.h < low || node.y > high);
            const lanesX = [to.x - view.gap / 2, to.x + to.w + view.gap / 2, from.x - view.gap / 2, from.x + from.w + view.gap / 2]
              .filter(x => x > 0 && x < view.width && clear(x)).sort((a, b) => Math.abs(a - tx) + Math.abs(a - bx) - Math.abs(b - tx) - Math.abs(b - bx));
            const x = lanesX[0] ?? Math.min(view.width - 5, view.gutter + index % 3 * 3);
            d = rounded([[bx, by], [bx, y1], [x, y1], [x, y2], [tx, y2], [tx, end]], 8);
          }
          tip = `M${tx - 3.8},${end - 1.5} L${tx},${top} L${tx + 3.8},${end - 1.5} L${tx},${end + 0.5} Z`;
        } else {
          ({d, tip} = routed.routes.get(key));
        }
        item.path.setAttribute("d", d); item.halo.setAttribute("d", d); item.flow.setAttribute("d", d); item.arrow.setAttribute("d", tip);
      }
      for (const [key, item] of this.paths) if (!keepEdges.has(key)) { item.group.remove(); this.paths.delete(key); }
      const keep = new Set();
      for (const node of view.nodes) {
        keep.add(node.id); let item = this.items.get(node.id);
        if (!item) {
          const button = el("button", "team-structure-node"), ring = el("span", "team-structure-ring"), top = el("span", "team-structure-node-top"), avatar = el("span", "team-structure-avatar"), name = el("strong", "team-structure-name"), clock = el("span", "team-structure-clock"), kind = el("span", "team-structure-kind"), title = el("span", "team-structure-task"), bottom = el("span", "team-structure-node-bottom"), mark = el("span", "team-structure-mark"), status = el("span", "team-structure-status"), inspect = el("span", "team-structure-inspect", "↗"), meter = el("span", "team-structure-meter"), meterBar = el("span", "team-structure-meter-bar");
          // Telemetry strip: untitled cells whose units say what they are (1/3 steps | 45 tok/s | 18.2K tok); unknown cells are not shown.
          const strip = el("span", "team-structure-strip"), cell = (kind, unitText = "") => { const box = el("span", "team-structure-cell"), value = el("span", "team-structure-cell-value"), number = el("span", "team-structure-cell-number"), unit = el("span", "team-structure-cell-unit", unitText); box.dataset.cell = kind; value.append(number, unit); box.append(value); strip.append(box); return [box, number, unit]; };
          const [progressCell, steps, stepsUnit] = cell("progress"), [speedCell, speed] = cell("speed", "tok/s"), [tokenCell, tokens] = cell("tokens", "tok");
          button.type = "button"; for (const part of [ring, avatar, mark, inspect, meter, strip, clock]) part.setAttribute("aria-hidden", "true");
          clock.hidden = true; meter.hidden = true; meter.append(meterBar);
          top.append(avatar, name, clock); bottom.append(mark, status, inspect); button.append(ring, top, kind, title, bottom, strip, meter);
          button.addEventListener("click", () => { if (item.button.dataset.reference === "true") this.o.locate?.(node.id); else this.o.focus?.(node.id); });
          button.addEventListener("mouseenter", () => { this.hovered = node.id; this.highlight(); }); button.addEventListener("mouseleave", () => { this.hovered = ""; this.highlight(); });
          button.addEventListener("focus", () => { this.focused = node.id; this.reveal(button); this.highlight(); }); button.addEventListener("blur", () => { this.focused = ""; this.highlight(); });
          item = {button, avatar, name, clock, steps, stepsUnit, kind, title, mark, status, meter, meterBar, strip, progressCell, speedCell, speed, tokenCell, tokens}; this.items.set(node.id, item);
        }
        item.button.style.left = `${node.x}px`; item.button.style.top = `${node.y}px`; item.button.style.width = `${node.w}px`; item.button.style.height = `${node.h}px`;
        item.button.dataset.taskId = node.id; item.button.dataset.state = node.state; item.button.dataset.coordinator = String(!!node.coordinator); item.button.dataset.reference = String(!!node.reference);
        item.button.dataset.column = String(node.column); item.button.dataset.out = String(view.edges.some(edge => edge.from === node.id));
        item.button.disabled = false;
        const avatarKey = this.o.avatarKey?.(node.employeeID) ?? node.employeeID;
        if (item.avatarKey !== avatarKey) { item.avatarKey = avatarKey; this.o.avatar?.(item.avatar, node.employeeID); }
        setText(item.name, node.name); setText(item.title, node.title || pick(english, "未命名任务", "Untitled task"));
        item.kind.hidden = !node.review && !node.coordinator && !node.reference && !node.readOnly;
        item.kind.dataset.kind = node.reference ? "reference" : node.coordinator ? "coordinator" : node.review ? "review" : node.readOnly ? "readonly" : "";
        setText(item.kind, node.reference ? pick(english, node.review ? "前序审查" : "前序任务", node.review ? "PRIOR REVIEW" : "PRIOR TASK") : node.coordinator ? pick(english, "协调", "COORDINATE") : node.review ? pick(english, "审查", "REVIEW") : pick(english, "只读", "READ-ONLY"));
        setText(item.mark, SETTLED_OK.includes(node.state) ? "✓" : ["failed", "changes", "approval", "blocked"].includes(node.state) ? "!" : ["stopped", "stopping"].includes(node.state) ? "■" : node.state === "running" ? "●" : "◷");
      }
      for (const [id, item] of this.items) if (!keep.has(id)) { item.button.remove(); this.items.delete(id); if (this.focused === id) this.focused = ""; if (this.hovered === id) this.hovered = ""; }
      this.updateProgress(view, positions, english);
      reconcile(this.canvas, [...this.cols, this.svg, ...this.lanes, ...view.nodes.map(node => this.items.get(node.id).button)]); this.highlight();
    }
    updateProgress(view, positions, english) {
      const P = window.BotsTeamPipeline, now = Date.now(), tasks = this.input?.tasksByID || new Map();
      this.view = view; this.positions = positions; this.english = english;
      const members = [];
      let settled = 0, todoDone = 0, todoTotal = 0;
      for (const node of view.nodes) {
        const item = this.items.get(node.id);
        if (!item) continue;
        const progress = nodeProgress(node, this.o.runs?.(node.id), this.o.todos?.(node.id), this.o.path, english, tasks.get(node.id), now), m = progress.metrics;
        if (!node.coordinator && !node.reference) {
          members.push(m); todoDone += progress.todoDone; todoTotal += progress.todoTotal;
          if (SETTLED_OK.includes(node.state)) settled++;
        }
        setText(item.status, progress.status); item.button.dataset.quiet = String(progress.quiet);
        // How long: the clock ticks only for a live Run; settled tasks keep their final time.
        item.clock.hidden = !m || m.elapsed === null;
        if (m && m.elapsed !== null) { setText(item.clock, P.clock(m.elapsed)); item.clock.dataset.live = String(m.live); }
        // Progress: checklist first (a real ratio), else tool steps as plain activity.
        item.button.dataset.telemetry = String(!!m?.runs);
        if (m) {
          setText(item.steps, progress.progress || ""); item.progressCell.dataset.known = String(!!progress.progress); item.progressCell.hidden = !progress.progress;
          setText(item.stepsUnit, pick(english, "步", "steps")); item.stepsUnit.hidden = !(progress.todoTotal > 0);
          setText(item.speed, m.speed ? P.rate(m.speed.tps) : ""); item.speedCell.dataset.known = String(!!m.speed); item.speedCell.hidden = !m.speed;
          setText(item.tokens, m.tokens ? P.tokenCount(m.tokens.total, true) : ""); item.tokenCell.dataset.known = String(!!m.tokens); item.tokenCell.hidden = !m.tokens;
        }
        // Unknown figures (no Run yet, or an ACP Run without speed) are left out rather than shown as "—".
        item.strip.hidden = !m || (!progress.progress && !m.speed && !m.tokens);
        if (node.coordinator || node.reference) {
          item.meter.hidden = true;
        } else if (progress.todoTotal > 0) {
          item.meter.hidden = false; item.meter.dataset.mode = "ratio";
          item.meterBar.style.transform = `scaleX(${Math.max(0.06, progress.todoDone / progress.todoTotal)})`;
        } else if (node.state === "running") {
          item.meter.hidden = false; item.meter.dataset.mode = "live"; item.meterBar.style.transform = "";
        } else if (SETTLED_OK.includes(node.state)) {
          item.meter.hidden = false; item.meter.dataset.mode = "done"; item.meterBar.style.transform = "";
        } else {
          item.meter.hidden = true;
        }
        const incoming = view.edges.filter(edge => edge.to === node.id);
        const relations = incoming.map(edge => (edge.kind === "rework" ? pick(english, "审查返工：", "Review fixes from: ") : pick(english, edge.kind === "dependency" ? "依赖：" : "派工：", edge.kind === "dependency" ? "Depends on: " : "Delegated by: ")) + positions.get(edge.from).name + " · " + P.routeState(edge, positions.get(edge.from), node, english).label);
        const description = [node.name, node.title, node.label, progress.detail, node.readOnly && !node.review ? pick(english, "只读任务", "Read-only task") : "", node.reference ? pick(english, "前序来源 · 不计入本批任务", "Prior source · not counted in this batch") : "", ...relations, pick(english, "查看任务详情", "Inspect task details")].filter(Boolean).join("\n");
        if (item.button.title !== description) { item.button.title = description; item.button.setAttribute("aria-label", description); }
      }
      this.paintStats(P.aggregate(members), {settled, total: view.total, todoDone, todoTotal}, english);
    }
    // Batch HUD. Each chip is hidden until its figure is actually known.
    paintStats(sum, counts, english) {
      // Untitled chips: the clock, "3/5 steps", "45 tok/s" and "18.2K tokens" read on their own; the tooltip keeps the definition.
      const P = window.BotsTeamPipeline, chip = (kind, text, title) => {
        const {chip: node, value} = this.stat[kind]; node.hidden = !text;
        if (text) { setText(value, text); if (node.title !== title) { node.title = title; node.setAttribute("aria-label", title); } }
        return node;
      };
      chip("time", sum.elapsed === null ? "" : P.clock(sum.elapsed), pick(english, "本批耗时：首个成员开始到最后结束（并行重叠只计一次）", "Batch time: first member start to last finish (parallel work counted once)")).dataset.live = String(sum.live);
      chip("progress", counts.total ? `${counts.settled}/${counts.total} ` + pick(english, "步", "steps") : "", pick(english, `${counts.settled}/${counts.total} 项完成`, `${counts.settled}/${counts.total} done`) + (counts.todoTotal ? pick(english, ` · 清单 ${counts.todoDone}/${counts.todoTotal}`, ` · checklist ${counts.todoDone}/${counts.todoTotal}`) : ""));
      chip("speed", sum.speed ? `${P.rate(sum.speed.tps)} tok/s` : "", pick(english, `成员输出速度：${sum.speed?.calls || 0} 次请求的输出 token 总数 ÷ 各次请求耗时之和，含首包等待，不含工具执行和请求间隔`, `Member output speed: output tokens / summed time for ${sum.speed?.calls || 0} requests, including time to first byte; tools and gaps between requests excluded`) + (sum.speed?.partial ? pick(english, " · 部分采样", " · partial") : ""));
      chip("tokens", sum.tokens ? `${P.tokenCount(sum.tokens.total)} tokens` : "", sum.tokens ? pick(english, `成员 Tokens ${sum.tokens.total.toLocaleString()} · 输入 ${P.tokenCount(sum.tokens.input)} · 输出 ${P.tokenCount(sum.tokens.output)} · 缓存 ${P.tokenCount(sum.tokens.cacheRead + sum.tokens.cacheWrite)}`, `Member tokens ${sum.tokens.total.toLocaleString()} · in ${P.tokenCount(sum.tokens.input)} · out ${P.tokenCount(sum.tokens.output)} · cache ${P.tokenCount(sum.tokens.cacheRead + sum.tokens.cacheWrite)}`) + (sum.tokens.partial ? pick(english, " · 运行中/不完整", " · live or incomplete") : "") : "");
      this.stats.hidden = Object.values(this.stat).every(item => item.chip.hidden);
      this.ticking(sum.live);
    }
    // One 1 s ticker per live diagram; it skips work while folded or off screen and
    // stops by itself once nothing is running or the diagram leaves the document.
    ticking(live) {
      if (live && !this.timer && typeof setInterval === "function") this.timer = setInterval(() => {
        if (this.el.isConnected === false) { this.ticking(false); return; }
        if (!this.open || this.el.dataset.offscreen === "true" || !this.view) return;
        this.updateProgress(this.view, this.positions, this.english);
      }, 1000);
      else if (!live && this.timer) { clearInterval(this.timer); this.timer = null; }
    }
  }
  class UI {
    constructor(options) { this.o = options; }
    nameOf(id) { const emp = this.o.employee(id); return emp ? this.o.name(emp) : id; }
    create() { const root = el("section", "team-block"); root.setAttribute("aria-label", "Team conversation"); return root; }
    update(root, input) {
      const english = !!input.english, plans = (input.plans || [input.plan]).filter(Boolean), name = id => this.nameOf(id);
      const nodes = taskNodes(plans, input.tasksByID, name, english, input.extra || []);
      // A question or permission event can precede the task phase refresh.
      const runsByTask = new Map();
      for (const node of nodes) {
        const runs = this.o.runs?.(node.id) || [], run = runs.at(-1), task = input.tasksByID.get(node.id);
        runsByTask.set(node.id,runs);
        if (node.state !== "running" || !run || run.terminal || (task.run_id && task.run_id !== run.runID)) continue;
        const phase = run.approvals?.size ? "waiting_approval" : run.questions?.size ? "waiting_input" : "";
        if (phase) {
          node.requestPhase = phase;
          node.state = "approval";
          node.label = phase === "waiting_approval" ? pick(english,"等待你的授权","Awaiting approval") : pick(english,"等待你的选择","Waiting for your choice");
        }
      }
      const rows = groupMembers(nodes, input.tasksByID, name);
      const tasks = nodes.map(node => input.tasksByID.get(node.id)).filter(Boolean);
      const states = nodes.map(node => {
        const task = input.tasksByID.get(node.id);
        return {state:node.state, known:!!task, live:!!task && !terminal(task.status)};
      });
      const view = summary(states, english, {start: Date.parse(input.startedAt) || Math.min(...tasks.map(task => Date.parse(task.created_at) || Infinity)), end: Math.max(0, ...tasks.map(task => Date.parse(task.updated_at) || 0))});
      if (root._expanded === undefined) root._expanded = !(view.allSettled && !input.latest);
      if (!view.allSettled) root._expanded = true;
      const collapsed = !root._expanded;
      root._ctx = {rootID: input.rootID, english}; root.dataset.collapsed = String(collapsed);
      root._batchInfo = {id:input.batchID || input.rootID, number:input.batchNumber || 1, title:input.title || plans[0]?.workflow?.name || pick(english, "团队协作", "Team conversation"), taskIDs:tasks.map(task => task.id), active:rows.some(row => row.live), settled:view.allSettled, warning:states.some(row => ["failed","changes","blocked","stopped"].includes(row.state))};
      root._reveal = () => { root._expanded = true; root.dataset.collapsed = "false"; if(root._refs){root._refs.body.hidden=false;root._refs.summary.hidden=true;} this.o.refresh?.(); };
      root._openReplies ||= new Map(); root._speechOrder ||= new Map();
      if (!root._refs || root._refs.english !== english) this.build(root, english);
      const refs = root._refs, flow = plans.findLast(plan => plan.workflow)?.workflow;
      const batchLabel = input.batchNumber > 0 ? pick(english, ` · 第 ${input.batchNumber} 批`, ` · Batch ${input.batchNumber}`) : "";
      setText(refs.title, (flow?.name ? pick(english, `协作 · ${flow.name}`, `Team · ${flow.name}`) : pick(english, "团队协作", "Team conversation")) + batchLabel);
      refs.round.hidden = !(flow?.round > 0); if (flow?.round > 0) setText(refs.round, `${flow.round}/${flow.max_rounds}`);
      setText(refs.progress, view.progress); refs.progress.dataset.tone = view.tone;
      refs.fold.hidden = !view.allSettled;
      refs.body.hidden = collapsed; refs.summary.hidden = !collapsed; refs.summary.setAttribute("aria-expanded", String(!collapsed));
      root.setAttribute("aria-label", pick(english, "团队对话", "Team conversation"));
      this.renderSummary(root, rows, view, english, input.tasksByID);
      this.renderAttention(root, nodes, input, runsByTask);
      root._structure?.update({nodes, root: input.tasksByID.get(input.rootID), tasksByID: input.tasksByID, nameOf: name, english});
      const stopRows = input.stopTasks ? model([], input.tasksByID, name, english, input.stopTasks) : rows;
      root._stopOwners = new Map(stopRows.filter(row => row.live).map(row => [row.employeeID, row.taskID]));
      const spoken = [], pending = [], keep = new Set();
      for (const node of nodes) {
        const id = node.work.task_id, task = input.tasksByID.get(id);
        const runs = runsByTask.get(id), run = runs.at(-1);
        const settled = ["completed", "failed"].includes(task?.status), final = settled ? run?.savedReply : undefined;
        const headline = settled ? (task.handoff?.headline || this.o.handoff?.(task, !!input.latest && !collapsed)?.headline) : "";
        const projection = window.BotsTeamMessageProjection;
        let diagnostic = task?.status === "failed" ? projection.startupText(run?.startup, english) || projection.failureText(run?.failure, english, run?.lastRetry) : "";
        if (!diagnostic && task?.status === "failed" && final && run?.summary && !final.startsWith(run.summary.replace(/\n\[bounded\]$/, ""))) diagnostic = firstSentence(run.summary, 120, true);
        const content = memberContent(runs, final, task, node, headline, diagnostic);
        const first = content.earlier[0] || content.delivery, spokenHere = !!(first || diagnostic);
        let item = root._messages.get(node.id);
        if (!item) { item = this.buildMessage(root, node.id); root._messages.set(node.id, item); }
        setText(item.diagnostic, diagnostic); item.diagnostic.hidden = !diagnostic;
        keep.add(node.id);
        this.renderMessage(root, item, {node, task, run, runs, ...content, spokenHere, english});
        if (spokenHere) {
          if (!root._speechOrder.has(node.id)) root._speechOrder.set(node.id, {at: Date.parse(first?.time || run?.endedAt || run?.time || task?.created_at) || 0, seq: first?.eventID || run?.endEventID || run?.eventID || 0, index: root._speechOrder.size});
          spoken.push(item);
        } else pending.push(item);
      }
      spoken.sort((a, b) => { const x = root._speechOrder.get(a.id), y = root._speechOrder.get(b.id); return x.at - y.at || x.seq - y.seq || x.index - y.index; });
      reconcile(refs.messages, spoken.map(item => item.li)); reconcile(refs.pending, pending.map(item => item.li)); refs.pending.hidden = !pending.length;
      for (const [id, item] of root._messages) if (!keep.has(id)) { clearTimeout(item.timer); item.li.remove(); root._messages.delete(id); }
      return rows;
    }
    renderAttention(root, nodes, input, runsByTask) {
      const english = !!input.english, tasks = input.tasksByID, refs = root._refs;
      const dependents = new Map();
      const pending = nodes.filter(node => {
        const task = tasks.get(node.id);
        if (!task || task.control?.replacement_task_id || task.control?.user_interrupted && terminal(task.status)) return false;
        for (const id of node.waitingOn || []) dependents.set(id,(dependents.get(id)||0)+1);
        return !terminal(task.status) || ["blocked","changes","failed"].includes(node.state);
      });
      const priority = ["approval","failed","blocked","changes","running","waiting","queued","stopping"];
      pending.sort((a,b) => priority.indexOf(a.state)-priority.indexOf(b.state));
      const unfinished = pending.filter(node => !terminal(tasks.get(node.id).status)).length;
      const running = pending.filter(node => node.state === "running").length;
      refs.remaining.hidden = !unfinished;
      setText(refs.remaining, unfinished ? pick(english, `剩余 ${unfinished} 项 · 执行中 ${running} 项`, `${unfinished} open · ${running} working`) : "");
      const ids = new Set(), links = [];
      for (const node of pending) {
        const task = tasks.get(node.id), name = this.nameOf(task.assigned_employee_id || node.work.assigned_employee_id);
        const key = node.id;
        let link = refs.links.get(key);
        if (!link) {
          link = el("button", "team-attention-link"); link.type = "button";
          link.who = el("span","team-work-who"); link.what = el("span","team-work-what");
          link.next = el("span","team-work-next"); link.impact = el("span","team-work-impact");
          link.append(link.who,link.what,link.impact,link.next);
          link.addEventListener("click", () => {
            if (root._refs !== refs || refs.links.get(key) !== link) return;
            if (link.dataset.phase === "waiting_input" && this.o.locateQuestion?.(key)) return;
            if (link.dataset.phase === "waiting_approval" && this.o.locateApproval?.(key)) return;
            if (this.o.locate) this.o.locate(key); else this.o.focus?.(key);
          });
          refs.links.set(key,link);
        }
        const phase = node.state === "approval" ? node.requestPhase || task.phase : "";
        const tone = phase ? "request" : ["failed","changes","blocked"].includes(node.state) ? "issue" : node.state === "running" ? "live" : "wait";
        if (link.dataset.phase !== phase) link.dataset.phase = phase;
        if (link.dataset.tone !== tone) link.dataset.tone = tone;
        const run = node.state === "running" ? runsByTask.get(key).at(-1) : null;
        const {title:work, detail} = liveWork(node, task, run, this.o.todos?.(key), english);
        const capability = phase === "waiting_approval" ? this.o.capability?.(key) : "";
        const status = run?.retry ? actionText(run, english) : node.label;
        const label = [name, status, capability].filter(Boolean).join(" · ");
        const count = dependents.get(key);
        const impact = count ? pick(english, `${count} 项在等`, `${count} waiting on this`) : "";
        setText(link.who,label); setText(link.what,work); setText(link.next,detail); setText(link.impact,impact);
        link.next.hidden = !detail; link.impact.hidden = !impact;
        const action = phase === "waiting_input" ? pick(english,"查看问题","Show question") : phase ? pick(english,"查看授权请求","Show approval") : pick(english,"定位任务","Locate task");
        const title = [...new Set([action, label, task.title || node.work.title, work, detail, impact].filter(Boolean))].join(" · ");
        if (link.title !== title) { link.title = title; link.setAttribute("aria-label",title); }
        ids.add(key); links.push(link);
      }
      for (const key of refs.links.keys()) if (!ids.has(key)) refs.links.delete(key);
      const active = document.activeElement;
      reconcile(refs.attention, links); refs.attention.hidden = !links.length;
      if (links.includes(active) && active !== document.activeElement) active.focus({preventScroll:true});
      const limit = Math.max(4, pending.filter(node=>["approval","failed","blocked","changes"].includes(node.state)).length);
      refs.moreWork.hidden = links.length <= limit;
      if (refs.moreWork.hidden) root._allWork=false;
      else if (links.indexOf(active) >= limit) root._allWork=true;
      refs.showWork = () => {
        const expanded = !!root._allWork;
        for (const [index,link] of links.entries()) link.hidden = !expanded && index >= limit;
        refs.moreWork.setAttribute("aria-expanded",String(expanded));
        const extra = links.length - limit;
        setText(refs.moreWork, extra <= 0 ? "" : expanded ? pick(english,"收起任务列表","Show fewer tasks") : pick(english,`另有 ${extra} 项，展开查看`,`Show ${extra} more`));
      };
      refs.showWork();
    }
    build(root, english) {
      for (const item of root._messages?.values() || []) clearTimeout(item.timer);
      const head = el("header", "team-block-head"), title = el("span", "team-block-title"), round = el("span", "team-block-round"), progress = el("span", "team-block-progress"), fold = el("button", "team-block-fold", pick(english, "收起", "Collapse"));
      const remaining = el("span","team-work-remaining");
      fold.type = "button"; fold.addEventListener("click", () => { root._expanded = false; this.o.refresh?.(); }); progress.setAttribute("role", "status"); head.append(title, round, remaining, progress, fold);
      root._structure ||= new DelegationDiagram({focus: id => this.o.focus?.(id), locate:id => this.o.locate?.(id),
        runs: id => this.o.runs?.(id), todos: id => this.o.todos?.(id), path: this.o.path,
        avatar: (slot, id) => this.o.avatar?.(slot, this.o.employee(id) || {id}, 26), avatarKey: id => { const emp = this.o.employee(id); return `${id}:${emp?.avatar || ""}:${emp?.role || ""}`; }});
      const attention = el("div", "team-attention"); attention.setAttribute("role","group"); attention.setAttribute("aria-label",pick(english,"当前工作与待处理事项","Current work and items needing attention"));
      const moreWork = el("button","team-work-more"); moreWork.type="button";
      moreWork.addEventListener("click",()=>{ root._allWork=!root._allWork; root._refs.showWork(); });
      const messages = el("ol", "team-chat-messages"), pending = el("ul", "team-chat-pending"), body = el("div", "team-block-body"); body.append(head, attention, moreWork, ...(root._structure ? [root._structure.el] : []), messages, pending);
      const summary = el("button", "team-block-summary"), mark = el("span", "team-block-summary-mark"), label = el("span", "team-block-summary-text"), more = el("span", "team-block-summary-more", pick(english, "展开", "Expand"));
      summary.type = "button"; mark.setAttribute("aria-hidden", "true"); summary.append(mark, label, more); summary.addEventListener("click", () => { root._expanded = true; this.o.refresh?.(); });
      root.replaceChildren(summary, body); root._messages = new Map(); root._refs = {english, title, round, remaining, progress, fold, body, messages, pending, summary, mark, label, attention, moreWork, links:new Map()};
    }
    renderSummary(root, rows, view, english, tasksByID) {
      const files = new Set(); let known = true;
      for (const row of rows) for (const id of row.taskIDs) {
        const task = tasksByID.get(id), handoff = task ? this.o.handoff?.(task, false) : null;
        if (handoff === undefined) known = false;
        for (const path of handoff?.changed_files || []) if (path) files.add(path);
      }
      const people = pick(english, `${rows.length} 位成员`, `${rows.length} member${rows.length === 1 ? "" : "s"}`);
      let text = view.allOk ? `${people}${pick(english, "全部完成", " all done")}` : `${people} · ${view.progress}`;
      if (known && files.size) text += pick(english, ` · ${files.size} 个文件`, ` · ${files.size} file${files.size === 1 ? "" : "s"}`);
      setText(root._refs.mark, view.allOk ? "✓" : "!"); root._refs.summary.dataset.tone = view.allOk ? "" : "rose";
      root._refs.summary.dataset.warning = String(root._batchInfo.warning);
      const history = root._batchInfo.warning ? pick(english, " · 历史警示", " · Historical warning") : "";
      setText(root._refs.label, `${root._refs.title.textContent} · ${tasksByID ? root._batchInfo.taskIDs.length : 0} ${pick(english, "项任务", "tasks")} · ${text}${history}`);
    }
    renderMessage(root, item, content) {
      const {node, task, run, runs = [], english} = content, employeeID = task?.assigned_employee_id || node.work.assigned_employee_id || "", emp = this.o.employee(employeeID), name = this.nameOf(employeeID);
      item.taskID = node.work.task_id; item.employeeID = employeeID;
      item.li.dataset.taskId = item.taskID || node.id; item.li.dataset.state = node.state; item.li.dataset.spoken = String(content.spokenHere);
      // Each member's speech is its own quotable source (message-selection.js), never merged with the coordinator's.
      Object.assign(item.reply.dataset, {quoteTask: item.taskID || "", quoteEmployee: employeeID, quoteName: name});
      const avatarKey = `${employeeID}:${emp?.avatar || ""}:${emp?.role || ""}`;
      if (item.avatarKey !== avatarKey) { item.avatarKey = avatarKey; this.o.avatar(item.avatar, emp || {id: employeeID}, 24); }
      setText(item.name, name); item.name.title = pick(english, `查看 ${name} 的任务详情`, `Inspect ${name}'s task`);
      setText(item.task, task?.title || node.work.title || ""); item.task.title = item.task.textContent;
      let status = node.state === "running" && run && !run.terminal && !["compacting","saving_attachments","starting"].includes(task?.phase) ? actionText(run, english, {path: this.o.path}) : node.label;
      const capability = node.state === "approval" && (node.requestPhase || task?.phase) === "waiting_approval" ? this.o.capability?.(item.taskID) : "";
      if (capability) status += ` · ${capability}`;
      // The approval card itself sits above the composer; this only brings it into view.
      item.authorize.hidden = !capability || !this.o.locateApproval;
      setText(item.authorize, pick(english, "去授权", "Review approval"));
      const authorizeLabel = pick(english, `查看 ${name} 的授权请求`, `Show ${name}'s approval request`); if (item.authorize.title !== authorizeLabel) { item.authorize.title = authorizeLabel; item.authorize.setAttribute("aria-label", authorizeLabel); }
      // Expired approvals stay on the row after settlement; history replay rebuilds them.
      const expired = window.BotsTeamMessageProjection?.expired?.(runs) || [];
      const expiredText = expired.length ? (() => { const labels = [...new Set(expired.map(record => this.o.capabilityLabel?.(record.capability) || record.capability))].join(pick(english, "、", ", ")); return pick(english, `授权已过期 · 本次请求未执行 · ${labels}`, `Approval expired · this request did not run · ${labels}`) + (expired.length > 1 ? pick(english, `（${expired.length} 次）`, ` (${expired.length}×)`) : ""); })() : "";
      item.expired.hidden = !expiredText; setText(item.expired, expiredText);
      item.status.dataset.retrying = String(node.state === "running" && !!run?.retry);
      setText(item.status, status); item.status.title = status;
      const busy = node.state === "stopping" || !!this.o.interrupting?.(root._ctx.rootID, employeeID);
      item.stop.hidden = !item.taskID || root._stopOwners.get(employeeID) !== item.taskID; item.stop.disabled = busy;
      const stopLabel = pick(english, `${busy ? "正在停止" : "停止"}本轮 ${name}`, `${busy ? "Stopping" : "Stop"} ${name} in this turn`); item.stop.title = stopLabel; item.stop.setAttribute("aria-label", stopLabel);
      setText(item.stop, pick(english, busy ? "■ 停止中" : "■ 停止", busy ? "■ Stopping" : "■ Stop"));
      // 定向补充: only a member that is running right now can take a targeted note.
      const steerable = !busy && !!item.taskID && node.state === "running" && !!this.o.steerable?.(root._ctx.rootID, item.taskID), targeted = steerable && !!this.o.steering?.(item.taskID);
      item.steer.hidden = !steerable; item.steer.setAttribute("aria-pressed", String(targeted));
      const steerLabel = targeted ? pick(english, `取消补充给 ${name}，恢复整轮补充`, `Stop targeting ${name}; guide the whole turn`) : pick(english, `补充给 ${name}（协调员同步收到副本）`, `Guide ${name} only (the coordinator gets a copy)`);
      item.steer.title = steerLabel; item.steer.setAttribute("aria-label", steerLabel);
      setText(item.steer, pick(english, "↳ 补充", "↳ Guide"));
      const afterExpiry = !!expiredText && terminal(task?.status) && node.state !== "failed";
      const actionable = (node.state === "failed" || afterExpiry) && !!task && !task.control?.replacement_task_id && !task.loop_id && !!(this.o.continue || this.o.retry);
      item.actions.hidden = !actionable; setText(item.resume, afterExpiry ? pick(english, "让它继续", "Let it continue") : pick(english, "继续", "Continue")); setText(item.reassign, pick(english, "改派…", "Reassign…"));
      const fix = actionable && node.state === "failed" && this.o.openSettings && window.BotsTeamMessageProjection?.recoverySettings?.(run,english);
      item.settings.hidden = !fix || (fix.tab === "bots" && !emp);
      if (fix) { item.settings.dataset.tab = fix.tab; setText(item.settings,fix.label); }
      item.resume.disabled = window.BotsTeamTargets?.available(emp) === false;
      const key = JSON.stringify([content.earlier, content.delivery, content.compact, content.source, terminal(task?.status), english, this.o.version?.()]);
      if (key === item.replyKey) { clearTimeout(item.timer); item.timer = null; item.pending = null; return; }
      content.key = key;
      if (node.state === "running" && item.content?.spokenHere && Date.now() - (item.replyAt || 0) < THROTTLE_MS) {
        item.pending = content;
        if (!item.timer) item.timer = setTimeout(() => { item.timer = null; if (item.pending) { this.applyReply(root, item, item.pending); item.pending = null; } }, THROTTLE_MS);
      } else { clearTimeout(item.timer); item.timer = null; item.pending = null; this.applyReply(root, item, content); }
    }
    applyReply(root, item, content) {
      const {delivery, compact, source, english} = content;
      item.content = content; item.replyKey = content.key; item.replyAt = Date.now();
      item.source.hidden = source === "reply" || source === "stream" && (!content.earlier.length || !terminal(content.task?.status));
      setText(item.source, source === "summary" ? pick(english, "交付摘要 · 非完整回复", "Delivery summary · not the full reply") : pick(english, "过程发言 · 非最终回复", "Earlier speech · not a final reply"));
      item.li.dataset.foldable = String(!!delivery && delivery.text !== compact || content.earlier.some(longSpeech));
      item.expand.hidden = item.li.dataset.foldable !== "true";
      this.setExpanded(root, item);
    }
    setExpanded(root, item) {
      const open = root._openReplies.get(item.id) === true, english = root._ctx.english;
      item.li.dataset.expanded = String(open); item.expand.setAttribute("aria-expanded", String(open));
      const {earlier, delivery, compact, source} = item.content;
      // Long process speech (including a report still streaming, or a failed
      // Run's unsaved answer) folds to its first sentence; the main chat stays
      // a conversation and the full text is one click (or the detail pane) away.
      const blocks = open ? [...earlier] : earlier.map(block => longSpeech(block) ? {...block, id:`${block.id}:preview`, text:`${firstSentence(block.text, 120, true)} …`, plain:true} : block);
      if (delivery) {
        if (open || item.expand.hidden || delivery.text === compact) blocks.push(delivery);
        else if (compact) blocks.push({...delivery, id:`${delivery.id}:preview`, text:compact, plain:true});
      }
      item.reply.hidden = !blocks.length;
      window.BotsTeamMessageProjection.renderSpeech(item.reply, blocks.map((block, i) => ({...block, continuation:i > 0})), {...this.o.markdownOptions?.(), english});
      setText(item.expand, open ? pick(english, "收起", "Collapse") : source === "summary" ? pick(english, "展开摘要", "Expand summary") : source === "reply" ? pick(english, "展开全文", "Read full reply") : pick(english, "展开发言", "Read message"));
    }
    buildMessage(root, id) {
      const li = el("li", "team-chat-message"), avatar = el("span", "team-chat-avatar"), content = el("div", "team-chat-content"), head = el("div", "team-chat-head"), name = el("button", "team-chat-name"), status = el("span", "team-chat-status"), task = el("div", "team-chat-task"), source = el("div", "team-chat-source"), reply = el("div", "team-chat-reply message-markdown"), expand = el("button", "team-chat-expand"), stop = el("button", "team-chat-stop", "■");
      reply.dataset.quoteSource = "member";
      const steer = el("button", "team-chat-steer", "↳"); steer.hidden = true;
      const authorize = el("button", "team-chat-authorize"); authorize.hidden = true;
      const expired = el("p", "team-chat-expired"); expired.hidden = true;
      name.type = expand.type = stop.type = steer.type = authorize.type = "button";
      const item = {id, li, avatar, head, name, status, task, source, reply, expand, stop, steer, authorize, expired};
      authorize.addEventListener("click", () => { if (!authorize.hidden && item.taskID) this.o.locateApproval?.(item.taskID); });
      steer.addEventListener("click", () => { if (!steer.hidden && item.taskID) this.o.steer?.(root._ctx.rootID, item.taskID, item.employeeID); });
      item.diagnostic = el("p", "team-provider-failure");
      name.addEventListener("click", () => { if (item.taskID) this.o.focus?.(item.taskID); });
      expand.addEventListener("click", () => { root._openReplies.set(id, root._openReplies.get(id) !== true); this.setExpanded(root, item); });
      stop.addEventListener("click", () => {
        if (stop.disabled) return; stop.disabled = true;
        return Promise.resolve(this.o.interrupt?.(root._ctx.rootID, item.employeeID)).finally(() => { stop.disabled = !!this.o.interrupting?.(root._ctx.rootID, item.employeeID); });
      });
      const actions = el("div", "team-chat-actions"), resume = el("button", "text-btn"), reassign = el("button", "text-btn"); resume.type = reassign.type = "button"; actions.hidden = true; actions.append(resume, reassign);
      resume.addEventListener("click", () => this.o.continue?.(item.taskID)); reassign.addEventListener("click", () => this.o.retry?.(item.taskID));
      item.settings = el("button", "text-btn"); item.settings.type = "button"; item.settings.hidden = true;
      item.settings.addEventListener("click", () => {
        if (!item.settings.hidden && !actions.hidden) this.o.openSettings?.(item.settings.dataset.tab, item.settings.dataset.tab === "bots" ? item.employeeID : "");
      });
      actions.appendChild(item.settings);
      head.append(name, status, steer, stop); content.append(head, task, authorize, expired, item.diagnostic, source, reply, expand, actions); li.append(avatar, content); Object.assign(item, {actions, resume, reassign}); return item;
    }
  }
  window.BotsTeamTeamBlock = Object.freeze({model, extras, batch, taskNodes, rowContent, summary, actionText, nodeProgress, firstSentence, memberHeadline, plainText, issueCount, duration, DelegationDiagram, UI});
})();
