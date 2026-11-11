// DOM-only presentation of the existing, already scope-filtered business inboxes.
// Load before app.js; instantiate after both original containers exist. Navigation:
// change scope -> reset() -> render BOTH filtered inboxes -> refresh(). Observer
// updates cannot release reset's scope barrier; only that explicit refresh can.
(function () {
  "use strict";
  let sequence = 0;
  const node = (tag, className, text) => {
    const element = document.createElement(tag);
    element.className = className;
    if (text !== undefined) element.textContent = text;
    return element;
  };
  const text = (element, value) => { if (element.textContent !== value) element.textContent = value; };
  const attribute = (element, name, value) => {
    if (element.getAttribute(name) !== String(value)) element.setAttribute(name, String(value));
  };
  const visible = (card, source) => {
    for (let element = card; element; element = element.parentNode) {
      if (element.hidden) return false;
      if (element === source) return true;
    }
    return false;
  };

  class PendingInbox {
    static describeApproval(ref, request, options) {
      const redact = value => window.BotsTeamActivity?.redact(value) ?? String(value || "");
      const resource = redact(request.resource), root = (options.root || "").replace(/\/$/, "");
      text(ref.title, options.capability);
      text(ref.resource, ["file_read", "file_write"].includes(request.capability) && root && resource.startsWith(root + "/") ? resource.slice(root.length + 1) : resource);
      ref.resource.title = resource;
      ref.card.dataset.ownerName = options.name || request.employee_id; ref.card.dataset.employeeId = request.employee_id; ref.card.dataset.taskId = request.task_id;
      text(ref.attribution, [ref.card.dataset.ownerName, options.taskTitle].filter(Boolean).join(" · "));
      if (!ref.reason) { ref.reason = node("small", "approval-reason"); ref.attribution.parentElement.appendChild(ref.reason); }
      text(ref.reason, redact(request.reason));
    }
    constructor(container, options) {
      this.container = container;
      this.options = options;
      this.scopeValue = this.scope();
      this.suspended = false;
      this.destroyed = false;
      this.total = 0;
      this.restoreOnClose = true;
      this.originalHidden = container.hidden;
      this.hadClass = container.classList.contains("pending-inbox");
      container.classList.add("pending-inbox");
      const id = `pending-inbox-dialog-${++sequence}`;
      this.button = node("button", "pending-inbox-entry");
      this.button.type = "button";
      this.button.setAttribute("aria-haspopup", "dialog");
      this.button.setAttribute("aria-controls", id);
      this.button.setAttribute("aria-expanded", "false");
      container.appendChild(this.button);

      this.dialog = node("dialog", "pending-inbox-dialog");
      this.dialog.id = id;
      this.dialog.setAttribute("aria-labelledby", `${id}-title`);
      const header = node("header", "pending-inbox-header");
      this.title = node("h2", "pending-inbox-title");
      this.title.id = `${id}-title`;
      this.closeButton = node("button", "pending-inbox-close");
      this.closeButton.type = "button";
      // Native initial focus must never land on an Allow/Answer business action.
      this.closeButton.setAttribute("autofocus", "");
      header.append(this.title, this.closeButton);
      this.navigation = node("nav", "pending-inbox-navigation");
      this.scroller = node("div", "pending-inbox-scroll");
      this.empty = node("p", "pending-inbox-empty");
      this.scroller.appendChild(this.empty);
      this.groups = [
        {type: "question", source: options.questions, selector: ".question-card"},
        {type: "approval", source: options.approvals, selector: ".approval-card"}
      ];
      for (const group of this.groups) {
        group.section = node("section", `pending-inbox-group pending-inbox-${group.type}s`);
        group.heading = node("h3", "pending-inbox-group-title");
        group.heading.id = `${id}-${group.type}s`;
        group.heading.tabIndex = -1;
        group.section.setAttribute("aria-labelledby", group.heading.id);
        group.jump = node("button", "pending-inbox-jump");
        group.jump.type = "button";
        group.jump.setAttribute("aria-controls", group.heading.id);
        group.onJump = () => {
          group.heading.focus({preventScroll: true});
          // Only an explicit category jump scrolls, and only inside this panel.
          this.scroller.scrollTop += group.heading.getBoundingClientRect().top - this.scroller.getBoundingClientRect().top;
        };
        group.jump.addEventListener("click", group.onJump);
        this.navigation.appendChild(group.jump);
        group.section.appendChild(group.heading);
        // Keep exact source elements, listeners, drafts and business state. They
        // move once, not on open/close/render; markers restore them on destroy.
        group.marker = document.createComment("pending-inbox source");
        group.source.parentNode?.insertBefore(group.marker, group.source);
        group.section.appendChild(group.source);
        this.scroller.appendChild(group.section);
      }
      this.dialog.append(header, this.navigation, this.scroller);
      // A hidden entry must not suppress the final, polite zero-count update.
      this.status = node("div", "pending-inbox-status");
      this.status.setAttribute("role", "status");
      this.status.setAttribute("aria-live", "polite");
      this.status.setAttribute("aria-atomic", "true");
      document.body.append(this.dialog, this.status);
      this.onOpen = () => this.openPanel();
      this.onCloseClick = () => this.dialog.close();
      this.onClose = () => {
        if (this.destroyed || this.dialog.open) return;
        attribute(this.button, "aria-expanded", "false");
        if (this.restoreOnClose && !this.container.hidden) this.button.focus({preventScroll: true});
        this.restoreOnClose = true;
      };
      this.button.addEventListener("click", this.onOpen);
      this.closeButton.addEventListener("click", this.onCloseClick);
      this.dialog.addEventListener("close", this.onClose);
      // Esc, Tab containment and background inertness belong to native dialog;
      // never set body.inert or intercept keyboard events on the document.
      const Observer = window.MutationObserver;
      if (typeof Observer === "function") {
        this.observer = new Observer(() => this.update(false));
        for (const group of this.groups) this.observer.observe(group.source, {
          childList: true, subtree: true, attributes: true,
          attributeFilter: ["hidden", "class", "data-owner-name", "data-employee-id", "data-task-id", "data-request-id", "data-type"]
        });
      }
      this.refresh();
    }

    scope() { return this.options.scope ? this.options.scope() : ""; }
    english() { return this.options.language?.() === "en"; }
    refresh() { this.update(true); }

    update(explicit) {
      if (this.destroyed) return;
      if (!Object.is(this.scopeValue, this.scope())) {
        this.reset();
        return;
      }
      if (this.suspended && !explicit) return;
      this.suspended = false;
      const en = this.english();
      const counts = [];
      for (const group of this.groups) {
        const enabled = !group.source.hidden && (group.type !== "approval" || group.source.classList.contains("active"));
        const cards = enabled ? Array.from(group.source.querySelectorAll(group.selector)).filter(card => visible(card, group.source)) : [];
        counts.push(cards);
        const label = group.type === "question" ? (en ? "Questions" : "问题") : (en ? "Approvals" : "授权");
        text(group.heading, `${label} · ${cards.length}`);
        text(group.jump, `${label} ${cards.length}`);
        group.jump.disabled = cards.length === 0;
        group.section.hidden = cards.length === 0;
      }
      this.total = counts[0].length + counts[1].length;
      const quantity = (count, type) => en
        ? `${count} ${type}${count === 1 ? "" : "s"}`
        : `${count} ${type === "question" ? "个问题" : "项授权"}`;
      const parts = [];
      this.groups.forEach((group, index) => {
        const cards = counts[index];
        if (!cards.length) return;
        if (this.total > 3) { parts.push(quantity(cards.length, group.type)); return; }
        const owners = new Map();
        for (const card of cards) {
          const owner = card.dataset.ownerName || card.dataset.employeeId || "Bot";
          owners.set(owner, (owners.get(owner) || 0) + 1);
        }
        for (const [owner, count] of owners) parts.push(`${owner}${en ? ": " : " "}${quantity(count, group.type)}`);
      });
      const summary = [(en ? "Needs you" : "待你处理"), ...parts].join(" · ");
      text(this.title, en ? "Pending items" : "待你处理");
      text(this.closeButton, en ? "Close" : "关闭");
      attribute(this.navigation, "aria-label", en ? "Pending item categories" : "待处理类别");
      text(this.empty, en ? "All handled. You can close this panel." : "已全部处理，可以关闭面板。");
      this.empty.hidden = this.total !== 0;
      text(this.button, summary);
      attribute(this.button, "aria-label", summary);
      attribute(this.button, "title", summary);
      this.container.hidden = this.total === 0;
      const announcement = this.total ? summary : (en ? "No pending items." : "暂无待处理事项。");
      text(this.status, announcement);
    }

    openPanel() {
      // A click is not a scope-ready hook and must not release reset's barrier.
      this.update(false);
      if (this.destroyed || this.suspended || !this.total || this.dialog.open) return;
      this.restoreOnClose = true;
      this.dialog.showModal();
      attribute(this.button, "aria-expanded", "true");
      this.closeButton.focus({preventScroll: true});
    }

    reset() {
      if (this.destroyed) return;
      this.scopeValue = this.scope();
      this.suspended = true;
      this.total = 0;
      this.restoreOnClose = false;
      if (this.dialog.open) this.dialog.close();
      attribute(this.button, "aria-expanded", "false");
      this.container.hidden = true;
      for (const group of this.groups) group.section.hidden = true;
      text(this.status, "");
      // Do not clear, settle or reset either real business Inbox's storage.
    }

    destroy() {
      if (this.destroyed) return;
      this.observer?.disconnect();
      this.reset();
      this.destroyed = true;
      this.button.removeEventListener("click", this.onOpen);
      this.closeButton.removeEventListener("click", this.onCloseClick);
      this.dialog.removeEventListener("close", this.onClose);
      for (const group of this.groups) {
        group.jump.removeEventListener("click", group.onJump);
        if (group.marker.parentNode) {
          group.marker.parentNode.insertBefore(group.source, group.marker);
          group.marker.remove();
        } else if (this.dialog.contains(group.source)) {
          // Even if the host removed its old layout, retain the source element.
          this.container.appendChild(group.source);
        }
      }
      this.dialog.remove();
      this.status.remove();
      this.button.remove();
      if (!this.hadClass) this.container.classList.remove("pending-inbox");
      this.container.hidden = this.originalHidden;
    }
  }
  window.BotsTeamPendingInbox = PendingInbox;
})();
