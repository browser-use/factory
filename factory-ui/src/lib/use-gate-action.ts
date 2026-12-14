import { useState } from "react";
import { gateError } from "./gate-passkey";

export function useGateAction({ onStart }: { onStart?: () => void } = {}) {
  const [error, setError] = useState("");
  const [pending, setPending] = useState(0);
  const run = async (action: () => Promise<void>) => {
    setError("");
    onStart?.();
    setPending((count) => count + 1);
    try {
      await action();
    } catch (failure) {
      setError(gateError(failure));
    } finally {
      setPending((count) => count - 1);
    }
  };
  return { error, setError, busy: pending > 0, run };
}
