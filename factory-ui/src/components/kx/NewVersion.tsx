import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { reloadNow } from "@/lib/reload-on-deploy";

/** Shown while a newer build is out; the page reloads only when the person presses Reload. Chat drafts come back after
 * it; what can't (files, a message being sent, text in other boxes) takes a second press. An open dialog covers it. */
export default function NewVersion() {
  const client = useQueryClient();
  const [loses, setLoses] = useState(false);
  return (
    <div
      role="status"
      className="fixed left-1/2 top-14 z-40 flex w-max max-w-[calc(100vw-2rem)] -translate-x-1/2 items-center gap-3 rounded-full border border-border bg-card py-1 pl-4 pr-1 text-sm text-card-foreground shadow-md max-md:top-[calc(96px+env(safe-area-inset-top))]"
    >
      {loses ? "Some unsaved work will be lost" : "New version"}
      <Button
        size="sm"
        className="rounded-full"
        onClick={() => setLoses(!reloadNow(client, loses))}
      >
        {loses ? "Reload anyway" : "Reload"}
      </Button>
    </div>
  );
}
