/** ?page= past the first, capped; page 1 stays out of the URL. */
export const parsePage = (v: unknown, max: number) => {
  const page = Number(v);
  return Number.isInteger(page) && page > 1 ? Math.min(page, max) : undefined;
};

/** ?q= trimmed: the router JSON-parses search values, so a hand-typed ?q=123 arrives as a number. */
export const parseText = (v: unknown) =>
  typeof v === "string" || typeof v === "number" ? String(v).trim() : "";

/** One page's limit and offset for the API. */
export const pageParams = (page: number, size: number) => ({
  limit: String(size),
  offset: String((page - 1) * size),
});
