import type { ReactNode } from "react";
import { kxFonts } from "@/lib/kpi/fonts";
import { useStaff } from "@/lib/staff";

export function AdminOnly(props: { message: string; children: ReactNode }) {
  if (useStaff()?.gateAdmin) return props.children;
  return (
    <div className={`kx kx-app ${kxFonts}`}>
      <div className="page">
        <div className="empty">{props.message}</div>
      </div>
    </div>
  );
}
