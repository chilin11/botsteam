// Preserve stable Markdown blocks while the tail grows. The renderer still
// builds safe DOM, never HTML strings; this layer only chooses which nodes move.
(function () {
  "use strict";
  const actions = ["open", "download", "openUrl", "openUrlMenu", "fileMenu"];
  function context(options) {
    return JSON.stringify([options.root || "", !!options.english, options.version ?? null, ...actions.map(key => !!options[key])]);
  }
  function compatibleWith(container, options) {
    const previous = container._markdownOptions;
    return !!previous && context(previous) === context(options) &&
      (options.version !== undefined || previous.files === options.files && actions.every(key => previous[key] === options[key]));
  }
  // `keep` leading nodes are already in place (see stable) and `next` holds the rest.
  function commit(container, next, options, keep = 0) {
    const compatible = compatibleWith(container, options);
    const nodes = Array.from(next.children);
    if (!container.insertBefore) container.replaceChildren(...nodes);
    else {
      for (const child of Array.from(container.childNodes || [])) if (child.nodeType !== 1) child.remove();
      for (let i = 0; i < nodes.length; i++) {
        const old = container.children[keep + i], incoming = nodes[i];
        let same = compatible && old?.isEqualNode?.(incoming);
        // A copy handler closes over its code node. Replace the toolbar along
        // with changed code, even when the button label has stayed identical.
        if (same && incoming.className === "message-code-toolbar") same = !!container.children[keep + i + 1]?.isEqualNode?.(nodes[i + 1]);
        if (same) continue;
        container.insertBefore(incoming, old || null);
        old?.remove();
      }
      while (container.children.length > keep + nodes.length) container.children[keep + nodes.length].remove();
    }
    container._markdownOptions = options; container._markdownBlocks = null;
  }
  // A growing reply repeats every finished block in each frame. A block whose
  // source did not change renders to the same nodes, so only the rest is built.
  // Reference definitions let a later line change earlier links: build it all.
  const reusable = tokens => !Object.keys(tokens?.links || {}).length;
  function stable(container, tokens, options) {
    const blocks = container._markdownBlocks, children = container.children;
    if (!blocks || !reusable(tokens) || !compatibleWith(container, options)) return [];
    let count = 0, at = 0;
    for (; count < blocks.length && count < tokens.length; count++) {
      const block = blocks[count], token = tokens[count];
      if (block.type !== token.type || block.raw !== token.raw || block.nodes.some((node, i) => children[at + i] !== node)) break;
      at += block.nodes.length;
    }
    return blocks.slice(0, count);
  }
  // Builds the message from top-level tokens. renderBlock(parent, token) appends
  // the token's nodes; `seen` collects the artifacts already offered above it.
  function render(container, next, tokens, options, renderBlock) {
    const seen = options.artifactsSeen, blocks = stable(container, tokens, options);
    const keep = blocks.reduce((sum, block) => sum + block.nodes.length, 0), kept = blocks.length;
    for (const block of blocks) for (const path of block.artifacts) seen.add(path);
    for (const token of tokens.slice(kept)) {
      const from = next.children.length, before = seen.size;
      renderBlock(next, token);
      blocks.push({type:token.type, raw:token.raw, count:next.children.length - from, artifacts:[...seen].slice(before)});
    }
    commit(container, next, options, keep);
    if (!container.insertBefore || !reusable(tokens)) return;
    const placed = Array.from(container.children); let at = keep;
    for (const block of blocks.slice(kept)) { block.nodes = placed.slice(at, at + block.count); at += block.count; }
    container._markdownBlocks = blocks;
  }
  window.BotsTeamMarkdownDOM = {commit, render};
})();
