export const openPalette = (query?: string) =>
  window.dispatchEvent(new CustomEvent("kx:palette", { detail: query }));
