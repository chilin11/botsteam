// Member detail (workbench "member" tab) for one team member task: conclusion,
// changed files, verification and open items from its handoff; the brief, the
// full reply and the execution stream sit in folds below.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };

  // ctx: {task, reply, english, renderMessage(el, markdown), localPath(path, root), openDiff(path)}
  // ctx.reply is the Run's full final reply; task.result_summary is its bounded copy.
  const fullReply = ctx => String(ctx.reply ?? ctx.task.result_summary ?? "");
  function renderHandoff(box, handoff, rootPath, ctx) {
    const T = (zh, en) => ctx.english ? en : zh, task = ctx.task;
    box.replaceChildren();
    const section = (kind, title) => { const card = node("section", `member-inspector-card member-handoff-${kind}`); card.appendChild(node("h4", "member-inspector-card-title", title)); box.appendChild(card); return card; };
    const markdown = (card, text) => { const body = node("div", "member-inspector-body message-markdown"); ctx.renderMessage(body, text); card.appendChild(body); };
    const conclusion = section("conclusion", T("结论", "Conclusion"));
    const headline = String(handoff?.headline || "").trim(), summary = String(handoff?.summary || "").trim();
    // Members open their reply with the headline, so the summary usually repeats it.
    const plain = window.BotsTeamTeamBlock?.plainText || (text => text), repeated = headline && plain(summary).replace(/\s+/g, " ").includes(headline.replace(/…$/, "").replace(/\s+/g, " "));
    if (headline && !repeated) conclusion.appendChild(node("p", "member-handoff-headline", headline));
    if (summary) markdown(conclusion, summary);
    if (!headline && !summary) {
      const fallback = window.BotsTeamTeamBlock?.firstSentence(fullReply(ctx), 0) || "";
      conclusion.appendChild(node("p", "member-inspector-body", fallback || T("此任务尚无持久化交付。", "No persisted delivery is available for this task.")));
    }
    if (!handoff) return;
    const files = [...new Set((handoff.changed_files || []).map(path => ctx.localPath(path, rootPath)).filter(Boolean))];
    if (files.length) {
      const card = section("files", `${T("改动文件", "Changed files")} · ${files.length}`), list = node("ul", "member-handoff-files");
      for (const path of files) {
        const item = node("li", "member-handoff-file"), view = node("button", "text-btn member-handoff-diff", T("看改动", "View diff"));
        view.type = "button"; view.setAttribute("aria-label", `${T("看改动", "View diff")} · ${path}`);
        view.addEventListener("click", () => ctx.openDiff(path));
        item.append(node("span", "member-handoff-path", path), view); list.appendChild(item);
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
    box.open = ctx.open[name] ?? openByDefault;
    box.addEventListener("toggle", () => { ctx.open[name] = box.open; });
    return {box, title};
  }

  // The member's own checklist (todo_write), read-only; the team chat shows only its count.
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
    if (ctx.brief) folds.appendChild(fold("brief", T("任务说明", "Task brief"), ctx.brief, ctx).box);
    const todos = Array.isArray(ctx.todos) ? ctx.todos.filter(todo => todo && todo.content) : [];
    if (todos.length) {
      const counted = todos.filter(todo => todo.status !== "cancelled"), done = counted.filter(todo => todo.status === "completed").length;
      folds.appendChild(fold("todos", `${T("工作清单", "Checklist")} · ${done}/${counted.length}`, checklist(todos, ctx.english), ctx).box);
    }
    const reply = fullReply(ctx);
    if (reply.trim()) {
      const body = node("div", "member-inspector-body message-markdown"); ctx.renderMessage(body, reply);
      folds.appendChild(fold("reply", T("完整回复", "Full reply"), body, ctx).box);
    }
    // While the member still works, its execution is what you came to see.
    const trace = fold("trace", T("执行过程", "Execution"), ctx.trace, ctx, !terminal(task.status));
    folds.appendChild(trace.box); root.appendChild(folds);
    return {traceTitle: trace.title};
  }
  function traceLabel(steps, english) { return english ? `Execution · ${steps} step${steps === 1 ? "" : "s"}` : `执行过程 · ${steps} 步`; }

  window.BotsTeamMemberDetail = Object.freeze({render, renderHandoff, traceLabel});
})();
