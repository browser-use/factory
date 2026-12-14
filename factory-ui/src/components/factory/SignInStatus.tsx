import { cn } from "@/lib/utils";

export const sharedSignInNames: Record<string, string> = {
  aws: "AWS",
  "exe-dev": "exe.dev",
  github: "GitHub",
};

const DOT = {
  ok: "bg-green-500",
  renewed: "bg-green-500 ring-2 ring-green-500/30",
  needs: "bg-amber-500",
  failed: "bg-red-500",
  hold: "border-2 border-amber-500",
  none: "bg-muted-foreground/40",
  unchecked: "border border-muted-foreground/50",
};

export type DotLook = keyof typeof DOT;

export function SignInDot({ look }: { look?: DotLook }) {
  const classes = cn("size-2 shrink-0 rounded-full", look && DOT[look]);
  return <span aria-hidden className={classes} />;
}
