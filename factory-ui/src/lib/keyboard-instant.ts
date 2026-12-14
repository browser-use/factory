/** Keyboard actions get no animation (Emil Kowalski's review-animations): a panel or menu a shortcut opens or closes
 * appears or goes at once. Marks the page for one spring's time (--spring-time, 0.45s) while fn runs; the springing
 * parts (ui/menu, ui/dialog) drop their transition under html[data-instant]. */
export function instantly(fn: () => void) {
  const html = document.documentElement;
  html.dataset.instant = "";
  clearTimeout(timer);
  try {
    fn();
  } finally {
    timer = setTimeout(() => {
      delete html.dataset.instant;
    }, 500);
  }
}
let timer: ReturnType<typeof setTimeout> | undefined;
