// portal moves a node to document.body (or a given target) on mount and removes
// it on destroy. A position:fixed overlay must escape any ancestor that creates
// a containing block for fixed descendants — transform, filter, will-change, or
// backdrop-filter. The room cards use backdrop-filter, so a modal rendered inside
// a card is otherwise clipped to that card's stacking context and later cards
// paint over it. Usage: <div class="backdrop" use:portal> … </div>.
export function portal(node, target) {
  const dest = target || document.body;
  dest.appendChild(node);
  return {
    destroy() {
      node.parentNode?.removeChild(node);
    },
  };
}
