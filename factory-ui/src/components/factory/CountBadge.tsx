/** A toolbar icon's count at its top right, up to 99+, and nothing at zero; the button's label says it aloud. */
export function CountBadge({ n }: { n: number }) {
  return n > 0 ? (
    <span aria-hidden className="fd-count">
      {n > 99 ? "99+" : n}
    </span>
  ) : null;
}
