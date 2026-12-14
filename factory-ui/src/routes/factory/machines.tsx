import { createFileRoute } from "@tanstack/react-router";
import Machines from "@/components/factory/Machines";

export const Route = createFileRoute("/factory/machines")({
  head: () => ({ meta: [{ title: "Machines" }] }),
  component: Machines,
});
