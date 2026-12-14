// Tailwind button looks for the auth pages and the session viewer; kx pages use the .btn class instead.
const base =
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md text-sm font-medium transition-colors focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50";

export const btn = {
  primary: `${base} h-9 px-4 py-2 bg-primary text-primary-foreground shadow-sm hover:bg-primary/90`,
  outline: `${base} h-9 px-4 py-2 border border-input bg-background shadow-xs hover:bg-accent hover:text-accent-foreground`,
  outlineSm: `${base} h-8 px-3 text-xs border border-input bg-background shadow-xs hover:bg-accent hover:text-accent-foreground`,
  outlineLg: `${base} h-10 px-8 border border-input bg-background shadow-xs hover:bg-accent hover:text-accent-foreground`,
};

export const gatePrimary = `${btn.primary} h-12 w-full rounded-full! text-base`;
