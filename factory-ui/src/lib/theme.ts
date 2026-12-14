type Theme = "dark" | "paper";

export const THEME_COOKIE = "kx_theme";

export const parseTheme = (v: string | undefined): Theme =>
  v === "paper" ? "paper" : "dark";
