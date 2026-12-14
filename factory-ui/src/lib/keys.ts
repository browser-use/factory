/** True when a key event should be left alone: modifiers, typing, or an open dialog or drawer. */
export const ignoreKey = (event: KeyboardEvent) =>
  event.metaKey ||
  event.ctrlKey ||
  event.altKey ||
  /input|textarea|select/i.test((event.target as HTMLElement)?.tagName ?? "") ||
  !!document.querySelector('.kx-k,[role="dialog"][data-open]');
