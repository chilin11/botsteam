// Preserve stable Markdown blocks while the tail grows. The renderer still
// builds safe DOM, never HTML strings; this layer only chooses which nodes move.
(function () {
  "use strict";
  const actions = ["open", "download", "openUrl", "openUrlMenu", "fileMenu"];
  function context(options) {
    return JSON.stringify([options.root || "", !!options.english, options.version ?? null, ...actions.map(key => !!options[key])]);
  }
  function commit(container, next, options) {
    const previous = container._markdownOptions;
    const compatible = previous && context(previous) === context(options) &&
      (options.version !== undefined || previous.files === options.files && actions.every(key => previous[key] === options[key]));
    const nodes = Array.from(next.children);
    if (!container.insertBefore) container.replaceChildren(...nodes);
    else {
      for (const child of Array.from(container.childNodes || [])) if (child.nodeType !== 1) child.remove();
      for (let i = 0; i < nodes.length; i++) {
        const old = container.children[i], incoming = nodes[i];
        let same = compatible && old?.isEqualNode?.(incoming);
        // A copy handler closes over its code node. Replace the toolbar along
        // with changed code, even when the button label has stayed identical.
        if (same && incoming.className === "message-code-toolbar") same = !!container.children[i + 1]?.isEqualNode?.(nodes[i + 1]);
        if (same) continue;
        container.insertBefore(incoming, old || null);
        old?.remove();
      }
      while (container.children.length > nodes.length) container.children[nodes.length].remove();
    }
    container._markdownOptions = options;
  }
  window.BotsTeamMarkdownDOM = {commit};
})();
