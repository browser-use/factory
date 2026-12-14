import { Lock } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { deskWhose } from "@/lib/front-desk";
import type { PanelContext } from "./context";

export function DeskNote({ ctx }: { ctx: PanelContext }) {
  const { desk, viewer, otherDesk } = ctx;
  return !viewer.admin ? (
    <div className="flex items-center gap-2 border-b border-border px-4 py-2 text-xs text-muted-foreground">
      <Lock className="h-3.5 w-3.5" />
      Your {desk.loop ? `${desk.loop} desk` : "Front desk"} · private to you
    </div>
  ) : otherDesk ? (
    <div className="flex items-center gap-2 border-b border-border px-4 py-2 text-xs text-muted-foreground">
      <span>{deskWhose(desk)} · viewing as admin</span>
      <Badge variant="outline" className="font-normal">
        Admin
      </Badge>
    </div>
  ) : null;
}
