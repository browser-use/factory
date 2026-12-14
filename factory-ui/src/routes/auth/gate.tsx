import { createFileRoute, useLoaderData } from "@tanstack/react-router";
import { GateSignIn } from "@/components/auth/GateSignIn";

export const Route = createFileRoute("/auth/gate")({
  validateSearch: (search: Record<string, unknown>) => ({
    callbackUrl:
      typeof search.callbackUrl === "string" ? search.callbackUrl : undefined,
  }),
  head: () => ({ meta: [{ title: "Sign in · Factory" }] }),
  component: GatePage,
});

function GatePage() {
  const { gate } = useLoaderData({ from: "__root__" });
  const { callbackUrl } = Route.useSearch();
  return <GateSignIn identity={gate ?? null} callbackUrl={callbackUrl} />;
}
