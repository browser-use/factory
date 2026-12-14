import { count } from "@/lib/format";

export const int = (v: number | null | undefined): string =>
  v == null ? "-" : count(Math.round(v));
