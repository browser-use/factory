import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import { ErrorLine } from "@/components/factory/Card";
import {
  ResponsiveDialog,
  ResponsiveDialogContent,
  ResponsiveDialogHeading,
} from "@/components/factory/PhoneOverlay";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

type ConfirmSpec = {
  title: string;
  body: ReactNode;
  /** Exact text the operator must type before the button unlocks (danger actions). */
  type?: string;
  label?: string;
  danger?: boolean;
  run: () => Promise<string | undefined>;
};

type Ctx = { confirm: (s: ConfirmSpec) => void; toast: (t: ReactNode) => void };
const C = createContext<Ctx | null>(null);
export const useConfirm = () => {
  const c = useContext(C);
  if (!c) throw new Error("useConfirm needs <ConfirmHost>");
  return c;
};

/** One modal for every admin write, a full-screen drawer on a phone or tablet: typed confirmation for danger actions, errors
 * stay in the dialog. */
export function ConfirmHost({ children }: { children: ReactNode }) {
  const [spec, setSpec] = useState<ConfirmSpec | null>(null);
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [toasts, setToasts] = useState<{ id: number; t: ReactNode }[]>([]);
  const yes = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLInputElement>(null);

  const toast = useCallback((t: ReactNode) => {
    const id = Date.now() + Math.random();
    // one toast at a time: a repeated key press replaces it instead of stacking copies
    setToasts([{ id, t }]);
    setTimeout(() => setToasts((x) => x.filter((y) => y.id !== id)), 6000);
  }, []);
  const running = useRef(false);
  const confirm = useCallback((s: ConfirmSpec) => {
    // One write at a time: a request made while one runs would be closed by its completion.
    if (running.current) return;
    setSpec(s);
    setTyped("");
    setErr(null);
    setBusy(false);
  }, []);
  const close = useCallback(() => {
    if (!busy) setSpec(null);
  }, [busy]);

  useEffect(() => {
    if (!spec) return;
    (spec.type ? input.current : yes.current)?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        close();
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => document.removeEventListener("keydown", onKey, true);
  }, [spec, close]);

  const ok = !!spec && (!spec.type || typed.trim() === spec.type) && !busy;
  const go = async () => {
    if (!spec || !ok) return;
    setBusy(true);
    running.current = true;
    setErr(null);
    try {
      const msg = await spec.run();
      setSpec(null);
      toast(msg || `${spec.title}: done`);
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Request failed");
    } finally {
      running.current = false;
      setBusy(false);
    }
  };

  return (
    <C.Provider value={{ confirm, toast }}>
      {children}
      <ResponsiveDialog open={!!spec} onOpenChange={(open) => !open && close()}>
        <ResponsiveDialogContent
          showCloseButton={false}
          aria-label={spec?.title}
          className="w-[calc(100%-2rem)] max-w-[480px] rounded-lg"
          initialFocus={() => (spec?.type ? input.current : yes.current)}
        >
          {spec ? (
            <>
              <ResponsiveDialogHeading title={spec.title} />
              <div className="flex flex-col gap-3 group-data-[side=bottom]/drawer-content:overflow-y-auto group-data-[side=bottom]/drawer-content:overscroll-contain group-data-[side=bottom]/drawer-content:px-[var(--phone-gutter)] group-data-[side=bottom]/drawer-content:py-4">
                <p className="whitespace-pre-line text-sm text-muted-foreground group-data-[side=bottom]/drawer-content:text-[length:var(--phone-body)]">
                  {spec.body}
                </p>
                {spec.type ? (
                  <Input
                    ref={input}
                    placeholder={`Type ${spec.type} to confirm`}
                    autoComplete="off"
                    value={typed}
                    onChange={(e) => setTyped(e.target.value)}
                    onKeyDown={(e) => e.key === "Enter" && go()}
                  />
                ) : null}
                {err ? <ErrorLine>{err}</ErrorLine> : null}
                <div className="flex items-stretch justify-end gap-3">
                  <Button
                    variant="outline"
                    className="h-auto min-h-[var(--phone-btn)] shrink-0 rounded-full px-5"
                    disabled={busy}
                    onClick={close}
                  >
                    Cancel
                  </Button>
                  <Button
                    ref={yes}
                    variant={spec.danger ? "destructive" : "default"}
                    className="h-auto min-h-[var(--phone-btn)] min-w-0 whitespace-normal rounded-full py-2 group-data-[side=bottom]/drawer-content:flex-1"
                    disabled={!ok}
                    onClick={go}
                  >
                    {busy ? "Working…" : (spec.label ?? "Confirm")}
                  </Button>
                </div>
              </div>
            </>
          ) : null}
        </ResponsiveDialogContent>
      </ResponsiveDialog>
      <div className="kx contents">
        <div className="kx-toasts" aria-live="polite">
          {toasts.map((x) => (
            <div key={x.id} className="kx-toast">
              {x.t}
            </div>
          ))}
        </div>
      </div>
    </C.Provider>
  );
}
