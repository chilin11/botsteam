// Member detail: a concise conclusion plus structured delivery evidence. The
// authoritative full reply is separate from a legacy bounded summary.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;

  // Project only real, completed direct dependencies from the current task snapshot.
  function briefSources(task, lookup, name) {
    if (!task?.project_id || !task.parent_id || !Array.isArray(task.dependency_task_ids)) return [];
    const rows = [];
    for (const id of new Set(task.dependency_task_ids)) {
      const dep = lookup?.(id);
      if (!dep || dep.id !== id || id === task.id || dep.status !== "completed" || dep.parent_id !== task.parent_id || dep.project_id !== task.project_id || (dep.channel || "") !== (task.channel || "") || (dep.conversation_id || "") !== (task.conversation_id || "")) continue;
      const text = String(dep.result_summary || dep.handoff?.summary || "").trim();
      const chars = Array.from(text.replace(/\n\[bounded\]$/, ""));
      rows.push({id, title: dep.title, member: name?.(dep.assigned_employee_id) || dep.assigned_employee_id,
        excerpt: chars.slice(0, 500).join("") + (chars.length > 500 || text.endsWith("\n[bounded]") ? "…" : "")});
    }
    return rows;
  }
  function appendBriefSources(container, sources, english, inspect) {
    if (!sources?.length) return;
    const section = node("section", "member-inspector-acceptance member-brief-sources");
    section.appendChild(node("strong", "", english ? "Upstream findings · member reports" : "上游结论 · 成员报告"));
    for (const source of sources) {
      const button = node("button", "text-btn", `${source.member} · ${source.title || source.id} →`);
      button.type = "button"; button.title = english ? "View source task" : "查看来源任务";
      button.addEventListener("click", () => inspect(source.id));
      section.append(button, node("p", "member-inspector-body", source.excerpt || (english ? "No saved summary." : "没有已保存的摘要。")));
    }
    container.appendChild(section);
  }
  // ctx: {task, reply, english, renderMessage(el, markdown), localPath(path, root), openDiff(path), reviewAll()?}
  // ctx.reply is the Run's full final reply; task.result_summary is its bounded copy.
  const fullReply = ctx => ctx.reply ?? String(ctx.task.result_summary || "").replace(/\n\[bounded\]$/, "");
  function renderHandoff(box, handoff, rootPath, ctx) {
    const T = (zh, en) => ctx.english ? en : zh;
    box.replaceChildren();
    const section = (kind, title) => { const card = node("section", `member-inspector-card member-handoff-${kind}`); card.appendChild(node("h4", "member-inspector-card-title", title)); box.appendChild(card); return card; };
    const markdown = (card, text) => { const body = node("div", "member-inspector-body message-markdown"); ctx.renderMessage(body, text); card.appendChild(body); };
    const text = window.BotsTeamTeamBlock?.memberHeadline(handoff?.headline, ctx.reply) || "";
    const conclusion = section("conclusion", text ? T("结论", "Conclusion") : T("交付", "Delivery"));
    conclusion.appendChild(node("p", "member-handoff-headline", text || T("没有已保存的成员结论。", "No member conclusion was saved.")));
    if (!handoff) return;
    const normalize = window.BotsTeamTurnChanges?.receiptPath || ctx.localPath;
    const files = [...new Set((handoff.changed_files || []).map(path => normalize(path, rootPath)).filter(Boolean))];
    if (files.length) {
      const card = section("files", `${T("改动文件", "Changed files")} · ${files.length}`), list = node("ul", "member-handoff-files");
      if (ctx.reviewAll) {
        // Same entry as under the Leader summary: the whole turn, commentable.
        const all = node("button", "text-btn member-handoff-review", T("审阅全部", "Review all"));
        all.type = "button"; all.setAttribute("aria-label", T("审阅本轮全部改动并批注", "Review and comment on all changes in this turn"));
        all.addEventListener("click", () => ctx.reviewAll());
        card.appendChild(all);
      }
      for (const path of files) {
        const label = T("查看差异", "View diff"), item = node("li", "member-handoff-file"), view = node("button", "turn-changes-row member-handoff-diff");
        view.type = "button"; view.setAttribute("aria-label", `${label} · ${path}`); view.title = path;
        view.addEventListener("click", () => ctx.openDiff(path));
        view.append(node("span", "member-handoff-path", path), node("span", "turn-changes-action", label)); item.appendChild(view); list.appendChild(item);
      }
      card.appendChild(list);
    }
    const evidence = String(handoff.test_evidence || "").trim();
    if (evidence) {
      const card = section("verify", T("验证", "Verification")), observed = evidence.startsWith("Engine observed");
      const source = node("span", `member-handoff-source${observed ? " is-observed" : ""}`, observed ? T("来自工具记录", "From tool records") : T("成员自报，未独立验证", "Member-reported, not independently verified"));
      card.append(source, node("p", "member-handoff-evidence", evidence));
    }
    const open = String(handoff.unresolved_issues || "").trim();
    if (open) markdown(section("issues", T("遗留", "Open items")), open);
    const api = String(handoff.api_spec || "").trim();
    if (api) markdown(section("api", T("接口约定", "API contract")), api);
  }

  // A fold whose open state survives re-renders of the same task (ctx.open).
  function fold(name, label, content, ctx, openByDefault = false) {
    const box = node("details", `member-fold member-fold-${name}`), summary = node("summary", "member-fold-summary"), title = node("span", "member-fold-title", label);
    summary.appendChild(title); box.append(summary, content);
    if (name === "trace" && ctx.open[name] === undefined) ctx.open[name] = openByDefault;
    box.open = ctx.open[name] ?? openByDefault;
    box.addEventListener("toggle", () => { ctx.open[name] = box.open; });
    return {box, title};
  }

  // The member's own checklist (todo_write), including its read-only history.
  function checklist(todos, english) {
    const list = node("ul", "member-todos"), marks = {completed: "✓", in_progress: "•", cancelled: "−"};
    for (const todo of todos) {
      const item = node("li", `member-todo is-${todo.status}`), mark = node("span", "member-todo-mark", marks[todo.status] || "");
      mark.setAttribute("aria-hidden", "true");
      const words = {completed: ["已完成", "done"], in_progress: ["进行中", "in progress"], cancelled: ["已取消", "cancelled"], pending: ["待办", "pending"]}[todo.status] || ["", ""];
      item.setAttribute("aria-label", `${todo.content} · ${words[english ? 1 : 0]}`);
      item.append(mark, node("span", "member-todo-text", todo.content)); list.appendChild(item);
    }
    return list;
  }

  // ctx adds: brief (node|null), trace (node), todos (array|null), delivery (Delivery UI), open (state map).
  function render(root, ctx) {
    const T = (zh, en) => ctx.english ? en : zh, task = ctx.task;
    const handoffBox = node("div", "member-handoff");
    root.appendChild(handoffBox);
    ctx.delivery?.show(handoffBox, task, true, {render: (box, handoff, rootPath) => renderHandoff(box, handoff, rootPath, ctx)});
    const folds = node("div", "member-folds");
    if (ctx.brief) folds.appendChild(fold("brief", T("任务说明", "Task brief") + (task.read_only ? T(" · 只读", " · Read-only") : ""), ctx.brief, ctx).box);
    const todos = Array.isArray(ctx.todos) ? ctx.todos.filter(todo => todo && todo.content) : [];
    if (todos.length) {
      folds.appendChild(fold("todos", T("工作清单", "Checklist"), checklist(todos, ctx.english), ctx).box);
    }
    // E5: phase timings of a plan-first member, folded (on demand), only when recorded.
    if (ctx.phases?.el) folds.appendChild(fold("phases", `${T("阶段耗时", "Phase timings")} · ${window.BotsTeamPhaseTimings?.format(ctx.phases.total, ctx.english) || ""}`, ctx.phases.el, ctx).box);
    const reply = fullReply(ctx);
    if (reply.trim()) {
      const body = node("div", "member-inspector-body message-markdown"); ctx.renderMessage(body, reply);
      const label = typeof ctx.reply === "string" ? T("完整回复", "Full reply") : T("仅保存摘要 · 非完整回复", "Saved summary · not the full reply");
      folds.appendChild(fold("reply", label, body, ctx, terminal(task.status)).box);
    }
    // Opening a member, running or finished, is how you reach its actual process:
    // the execution stays open by default (a reader's own fold is still remembered).
    const trace = fold("trace", T("执行过程", "Execution"), ctx.trace, ctx, true);
    folds.appendChild(trace.box); root.appendChild(folds);
    return {traceTitle: trace.title};
  }
  function traceLabel(steps, english) { return english ? `Execution · ${steps} step${steps === 1 ? "" : "s"}` : `执行过程 · ${steps} 步`; }

  window.BotsTeamMemberDetail = Object.freeze({render, renderHandoff, traceLabel, briefSources, appendBriefSources});
})();
