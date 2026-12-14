import { createFileRoute, redirect } from "@tanstack/react-router";

/** The Changelog was folded into Shipped: old links open Shipped. */
export const Route = createFileRoute("/factory/changelog")({
  beforeLoad: () => {
    throw redirect({ to: "/factory/shipped", replace: true });
  },
});
