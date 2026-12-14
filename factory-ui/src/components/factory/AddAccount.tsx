// Adding an account to the account router from Settings › AI subscriptions. The page starts a sign-in, the
// person signs in on the provider's page (entering the code shown here for Codex, or pasting back a code for Claude or
// Google), and the router saves the account only once that finishes. Nothing is kept here; an abandoned sign-in expires.
import {
  ArrowSquareOut,
  CheckCircle,
  CircleNotch,
  Copy,
  WarningCircle,
} from "@phosphor-icons/react";
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type AccountLogin,
  type AccountProvider,
  aiUsageKey,
} from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import { GROUP_BOX } from "./settings/SettingsList";

export const NAMES = {
  claude: "Claude",
  codex: "Codex",
  google: "Google",
} as const;
const SITES = {
  claude: "claude.ai",
  codex: "auth.openai.com",
  google: "accounts.google.com",
} as const;
/** How often a sign-in is asked about while it waits. */
const POLL_MS = 3000;
/** Failed asks in a row before the page stops asking. */
const MAX_MISSES = 5;

type State =
  | { kind: "starting" }
  // pending: waiting for the person; processing or installing: for the provider and the router
  | { kind: "open"; login: AccountLogin }
  | { kind: "succeeded" }
  // the router could not confirm the account was saved; only using it shows whether it was
  | { kind: "unknown" }
  | { kind: "failed"; why: string };

function Step({
  n,
  title,
  children,
}: {
  n: number;
  title: string;
  children: ReactNode;
}) {
  return (
    <li data-row className="flex gap-3 px-4 py-3.5">
      <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-muted text-[length:var(--fd-text-sm)] font-semibold tabular-nums">
        {n}
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-2.5 pt-0.5">
        <div className="text-[length:var(--fd-t-15)] font-medium max-md:text-[length:var(--phone-ui)]">
          {title}
        </div>
        {children}
      </div>
    </li>
  );
}

function Outcome({
  icon,
  title,
  children,
  action,
}: {
  icon: ReactNode;
  title: string;
  children: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div
      className="flex flex-col items-center gap-3 py-6 text-center"
      role="status"
    >
      {icon}
      <div className="text-lg font-semibold">{title}</div>
      <p className="max-w-xs text-[13px] text-muted-foreground max-md:text-[length:var(--phone-small)]">
        {children}
      </p>
      {action}
    </div>
  );
}

const minutesLeft = (expiresAt?: number) =>
  expiresAt
    ? Math.max(1, Math.ceil((expiresAt * 1000 - Date.now()) / 60_000))
    : null;

const EXPIRED = "The sign-in expired. Nothing was added.";

export function AddAccount({ provider }: { provider: AccountProvider }) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<State>({ kind: "starting" });
  const [code, setCode] = useState("");
  const [sending, setSending] = useState(false);
  const [copied, setCopied] = useState(false);
  const name = NAMES[provider];
  const usageKey = [...scope.key, ...aiUsageKey];

  // where a sign-in stands, from any answer about it
  const apply = (l: AccountLogin) => {
    switch (l.status) {
      case "succeeded":
        setState({ kind: "succeeded" });
        void qc.invalidateQueries({ queryKey: usageKey });
        return;
      case "install_unknown":
        setState({ kind: "unknown" });
        void qc.invalidateQueries({ queryKey: usageKey });
        return;
      case "expired":
        setState({ kind: "failed", why: EXPIRED });
        return;
      case "failed":
        setState({
          kind: "failed",
          why: "The sign-in didn't finish. Nothing was added.",
        });
        return;
      default:
        setState((s) =>
          s.kind === "open"
            ? {
                kind: "open",
                login: {
                  ...s.login,
                  ...l,
                  url: s.login.url,
                  user_code: s.login.user_code,
                },
              }
            : s,
        );
    }
  };

  // a new sign-in each time the page opens or Try again is pressed
  useEffect(() => {
    let live = true;
    setState({ kind: "starting" });
    setCode("");
    setCopied(false);
    apiService.startAccountLogin(provider).then(
      (login) => {
        if (!live) return;
        if (login.status !== "pending" || !login.url || !login.id)
          setState({
            kind: "failed",
            why: "The sign-in couldn't start. Nothing was added.",
          });
        else setState({ kind: "open", login });
      },
      (e) =>
        live &&
        setState({
          kind: "failed",
          why:
            e instanceof ApiError && e.status === 429
              ? "Too many sign-ins at once. Finish or wait for the other one."
              : "The sign-in couldn't start. Try again in a moment.",
        }),
    );
    return () => {
      live = false;
    };
  }, [provider, attempt]);

  // ask the router until the sign-in ends: Codex from the start, the paste-code flows once their code is in
  const open = state.kind === "open" ? state.login : undefined;
  const asking =
    open && (open.status !== "pending" || provider === "codex") && !sending
      ? open.id
      : "";
  useEffect(() => {
    if (!asking) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let misses = 0;
    // the router keeps a sign-in's end after its expiry, so a late answer is still the truth
    const ask = () => {
      apiService.getAccountLogin(asking, provider, ctl.signal).then(
        (l) => {
          misses = 0;
          apply(l);
          if (
            l.status === "pending" ||
            l.status === "processing" ||
            l.status === "installing"
          )
            timer = setTimeout(ask, POLL_MS);
        },
        (e) => {
          if (ctl.signal.aborted) return;
          if (e instanceof ApiError && (e.status === 404 || e.status === 410)) {
            setState({ kind: "failed", why: EXPIRED });
            return;
          }
          // out of touch: the sign-in may still have finished, so say so rather than that nothing was added
          if (++misses >= MAX_MISSES) {
            setState({ kind: "unknown" });
            return;
          }
          timer = setTimeout(ask, POLL_MS);
        },
      );
    };
    timer = setTimeout(ask, POLL_MS);
    return () => {
      clearTimeout(timer);
      ctl.abort();
    };
  }, [asking, provider]);

  const again = (
    <Button type="button" size="sm" onClick={() => setAttempt((n) => n + 1)}>
      Try again
    </Button>
  );
  if (state.kind === "succeeded")
    return (
      <Outcome
        icon={<CheckCircle weight="fill" className="size-12 text-green-500" />}
        title={`${name} account connected`}
      >
        {provider === "google"
          ? "It's in the pool now. You can find it in AI subscriptions."
          : "It's in the pool now. Its usage shows in AI subscriptions within a minute."}
      </Outcome>
    );
  if (state.kind === "unknown")
    return (
      <Outcome
        icon={
          <WarningCircle weight="fill" className="size-12 text-amber-500" />
        }
        title="Unconfirmed"
        action={again}
      >
        The account couldn't be confirmed as saved. Check that the new account
        works before trying again.
      </Outcome>
    );
  if (state.kind === "failed")
    return (
      <Outcome
        icon={
          <WarningCircle weight="fill" className="size-12 text-amber-500" />
        }
        title="Sign-in didn't finish"
        action={again}
      >
        {state.why}
      </Outcome>
    );

  const working = open && open.status !== "pending";
  const left = minutesLeft(open?.expires_at);
  const send = () => {
    const pasted = code.trim();
    if (!open || !pasted || sending) return;
    // the code works once: it leaves the page as it is sent
    setCode("");
    setSending(true);
    apiService
      .sendAccountLoginCode(open.id, provider, pasted)
      .then(apply, (e) => {
        const status = e instanceof ApiError ? e.status : 0;
        if (status === 422)
          setState({
            kind: "failed",
            why: "That doesn't look like the code from the sign-in page. Nothing was added.",
          });
        else if (status === 410) setState({ kind: "failed", why: EXPIRED });
        // already used, or the answer was lost: the router may have taken the code, so follow the sign-in to its end
        else
          setState((s) =>
            s.kind === "open"
              ? { kind: "open", login: { ...s.login, status: "processing" } }
              : s,
          );
      })
      .finally(() => setSending(false));
  };
  return (
    <ol className={GROUP_BOX}>
      <Step
        n={1}
        title={
          provider === "google"
            ? "Sign in with your Google AI Pro account, then paste the code antigravity.google shows."
            : `Sign in to the ${name} account you want to add`
        }
      >
        <Button
          asChild={!!open?.url}
          variant="outline"
          size="sm"
          className="self-start"
          disabled={!open?.url}
        >
          {open?.url ? (
            <a href={open.url} target="_blank" rel="noreferrer">
              Open {SITES[provider]}
              <ArrowSquareOut />
            </a>
          ) : (
            <span>
              <CircleNotch className="animate-spin" />
              Starting…
            </span>
          )}
        </Button>
      </Step>
      {provider !== "codex" ? (
        <Step n={2} title="Paste the code the page shows">
          <form
            className="flex gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              send();
            }}
          >
            <Input
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="Code from the sign-in page"
              aria-label="Code from the sign-in page"
              autoComplete="off"
              spellCheck={false}
              disabled={!open || sending || !!working}
              className="max-md:h-11 max-md:text-base"
            />
            <Button
              type="submit"
              disabled={!open || !code.trim() || sending || !!working}
            >
              {sending ? <CircleNotch className="animate-spin" /> : null}
              Connect
            </Button>
          </form>
        </Step>
      ) : (
        <Step n={2} title="Enter this code there">
          <div className="flex items-center gap-3">
            <span
              className={cn(
                "rounded-lg border border-border bg-muted/40 px-4 py-2 font-mono text-2xl font-semibold tracking-[0.2em]",
                !open && "text-muted-foreground",
              )}
            >
              {open?.user_code ?? "····-····"}
            </span>
            {open?.user_code ? (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="text-muted-foreground"
                onClick={() =>
                  void navigator.clipboard
                    ?.writeText(open.user_code ?? "")
                    .then(
                      () => setCopied(true),
                      () => {},
                    )
                }
              >
                <Copy />
                {/* both words hold the place, so saying Copied moves nothing */}
                <span className="grid text-left">
                  <span
                    className={cn(
                      "col-start-1 row-start-1",
                      copied && "invisible",
                    )}
                  >
                    Copy
                  </span>
                  <span
                    className={cn(
                      "col-start-1 row-start-1",
                      !copied && "invisible",
                    )}
                  >
                    Copied
                  </span>
                </span>
              </Button>
            ) : null}
          </div>
        </Step>
      )}
      <li
        data-row
        className="flex min-h-11 items-center gap-2.5 px-4 py-2 pl-[3.25rem] text-[length:var(--fd-text-sm)] text-muted-foreground max-md:text-[length:var(--phone-small)]"
        role="status"
      >
        {working || sending ? (
          <>
            <CircleNotch className="size-4 shrink-0 animate-spin" />
            Adding the account…
          </>
        ) : provider !== "codex" ? (
          "The code works once, for this sign-in only."
        ) : open ? (
          <>
            <CircleNotch className="size-4 shrink-0 animate-spin" />
            Waiting for sign-in{left ? ` · expires in ${left} min` : ""}
          </>
        ) : null}
      </li>
    </ol>
  );
}
