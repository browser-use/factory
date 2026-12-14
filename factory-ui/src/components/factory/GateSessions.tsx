import { EmptyLine, ErrorLine } from "@/components/factory/Card";
import { Button } from "@ui-sdk/react/button";
import { Checkbox, CheckboxIndicator } from "@ui-sdk/react/checkbox";
import { Input } from "@ui-sdk/react/input";
import { Check } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
} from "@/components/ui/drawer";
import { btn } from "@/lib/button";
import {
  gateError,
  gatePost,
  GateRequestError,
  gateRequest,
  passkeyLogin,
  passkeyRegister,
} from "@/lib/gate-passkey";
import { clearPersisted } from "@/lib/query-persist";
import { useGateAction } from "@/lib/use-gate-action";
import { cn } from "@/lib/utils";
import { PersonCard, place, SessionRow } from "./ActiveSessions";
import { signOut, useStaff } from "@/lib/staff";
import { useDrawers } from "./PhoneOverlay";
import {
  GROUP_BOX,
  GroupNote,
  GroupTitle,
  SettingsGroup,
} from "./settings/SettingsList";

type Session = {
  id: string;
  expires: string;
  lifetime_seconds: number;
  city: string;
  country: string;
  user_agent: string;
  kind: string;
  /** at most every 5 minutes; the zero time when the gate has not recorded a use */
  last_used?: string;
};
type OwnSession = Session & { current: boolean };
const browserSession = ({ kind }: Session) => kind !== "device";
/** GET /api/gate/admin/sessions: every staff person's live sessions, for an admin after a recent passkey touch */
type StaffSessions = { email: string; name: string; sessions: Session[] };

/** Place, then what the old rows showed: a 12-hour or Google-only session, and when it ends. */
const where = (s: Session) =>
  [
    place(s),
    s.lifetime_seconds === 43200 && "12-hour session",
    s.kind === "google" && "Google only",
    `ends ${new Date(s.expires).toLocaleString(undefined, { day: "numeric", month: "short", hour: "numeric", minute: "2-digit" })}`,
  ]
    .filter(Boolean)
    .join(" · ");

const used = (s: Session) =>
  s.last_used && !s.last_used.startsWith("0001-") ? s.last_used : undefined;

type Passkey = { credential_id: string; name: string; short: boolean };
type Member = {
  email: string;
  name: string;
  active: boolean;
  admin: boolean;
  passkeys: Passkey[];
};
type Enrolment = { member: Member; lost: boolean };

// one button look with the rest of Settings: small, outlined, the Settings radius
const action = `${btn.outlineSm} shrink-0 rounded-md`;
const primary = `${btn.primary} rounded-md`;
const localDate = (date: string) =>
  new Date(date).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });

function Row({
  title,
  detail,
  children,
}: {
  title: string;
  detail: string;
  children?: ReactNode;
}) {
  return (
    <li
      data-row
      className="flex h-14 min-w-0 items-center gap-3 px-4 max-md:h-[4.25rem]"
    >
      <div className="min-w-0 flex-1">
        <p
          className="min-h-[1lh] truncate text-[length:var(--fd-t-15)] text-foreground max-md:text-[length:var(--phone-ui)]"
          title={title}
        >
          {title}
        </p>
        <p
          className="min-h-[1lh] truncate text-[length:var(--fd-text-sm)] text-muted-foreground max-md:text-[length:var(--phone-small)]"
          title={detail}
        >
          {detail}
        </p>
      </div>
      {children}
    </li>
  );
}

export function GateSessions() {
  const staff = useStaff();
  const admin = !!staff?.gateAdmin;
  const [sessions, setSessions] = useState<OwnSession[] | null>(null);
  // the own sessions' first read has ended, with the list or a failure: the groups under the list wait for it
  const [sessionsRead, setSessionsRead] = useState(false);
  const [everyone, showEveryone] = useState<StaffSessions[] | null>(null);
  // sessions ended here: an admin list read before the end (in flight, or after a passkey touch) must not bring them back
  const ended = useRef(new Set<string>());
  const setEveryone = (
    next:
      | StaffSessions[]
      | null
      | ((all: StaffSessions[] | null) => StaffSessions[] | null),
  ) =>
    showEveryone((all) => {
      const list = typeof next === "function" ? next(all) : next;
      return (
        list?.map((p) => ({
          ...p,
          sessions: p.sessions.filter(
            (session) =>
              browserSession(session) && !ended.current.has(session.id),
          ),
        })) ?? null
      );
    });
  const [members, setMembers] = useState<Member[] | null>(null);
  const [enrolment, setEnrolment] = useState<Enrolment | null>(null);
  const [notice, setNotice] = useState("");
  const { error, setError, run } = useGateAction({
    onStart: () => setNotice(""),
  });
  const [passkeyName, setPasskeyName] = useState("");

  async function loadSessions(signal?: AbortSignal) {
    const list: OwnSession[] = await (
      await gateRequest("/sessions", { signal })
    ).json();
    setSessions(list.filter(browserSession));
  }

  // the admin list needs a passkey touch of the last 5 minutes; without one the gate refuses and the button asks for it
  async function loadEveryone(touch = false) {
    if (touch) await passkeyLogin();
    setEveryone(await (await gateRequest("/admin/sessions")).json());
  }

  async function loadMembers(touch = false) {
    if (touch) await passkeyLogin();
    setMembers(await (await gateRequest("/admin/staff")).json());
  }

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const report = (failure: unknown) => {
      if (!signal.aborted) setError(gateError(failure));
    };
    void loadSessions(signal)
      .catch(report)
      .finally(() => {
        if (!signal.aborted) setSessionsRead(true);
      });
    if (admin) {
      void gateRequest("/admin/sessions", { signal })
        .then((response) => response.json())
        .then(setEveryone, (failure) => {
          if (!(failure instanceof GateRequestError && failure.status === 403))
            report(failure);
        });
      void gateRequest("/admin/staff", { signal })
        .then((response) => response.json())
        .then(setMembers, (failure) => {
          if (!(failure instanceof GateRequestError && failure.status === 403))
            report(failure);
        });
    }
    return () => controller.abort();
  }, [admin]);

  const end = (session: OwnSession) =>
    run(async () => {
      if (session.current) {
        await clearPersisted().finally(() => signOut());
        return;
      }
      await gatePost("/sessions/end", { id: session.id });
      ended.current.add(session.id);
      setSessions(
        (current) => current?.filter(({ id }) => id !== session.id) ?? null,
      );
      setEveryone(
        (all) =>
          all?.map((p) => ({
            ...p,
            sessions: p.sessions.filter(({ id }) => id !== session.id),
          })) ?? null,
      );
      setNotice("Session ended.");
    });
  const setShort = (member: Member, passkey: Passkey) =>
    run(async () => {
      await passkeyLogin();
      await gatePost("/admin/passkeys/short", {
        email: member.email,
        credential_id: passkey.credential_id,
        short: !passkey.short,
      });
      await loadMembers();
      setNotice(
        passkey.short
          ? "12-hour limit removed for future sessions."
          : "Future sessions started with this passkey last at most 12 hours.",
      );
    });

  return (
    <div className="flex flex-col gap-7">
      <div className="flex flex-col gap-5">
        <GroupTitle>
          {everyone ? "Everyone signed in" : "Your sessions"}
        </GroupTitle>
        {!sessions &&
          (sessionsRead ? (
            <ErrorLine
              what="Sessions"
              className="px-4"
              onRetry={() => void run(loadSessions)}
            />
          ) : (
            <EmptyLine className="px-4">Loading sessions…</EmptyLine>
          ))}
        {sessions &&
          (everyone ?? [{ email: staff?.email ?? "", name: "", sessions }])
            // people with no live session have nothing to show
            .filter((p) => p.sessions.length > 0 || p.email === staff?.email)
            // yours first, then everyone else by email
            .sort(
              (a, b) =>
                Number(b.email === staff?.email) -
                  Number(a.email === staff?.email) ||
                a.email.localeCompare(b.email),
            )
            .map((person) => {
              const mine = person.email === staff?.email;
              return (
                <PersonCard
                  key={person.email}
                  email={person.email}
                  sessions={person.sessions.length}
                  you={mine}
                >
                  {person.sessions.map((session) => {
                    const own = mine
                      ? sessions.find(({ id }) => id === session.id)
                      : undefined;
                    return (
                      <SessionRow
                        key={session.id}
                        agent={session.user_agent}
                        current={!!own?.current}
                        where={where(session)}
                        lastUsed={used(session)}
                        control={
                          // the gate ends only your own sessions; another person's are reset through their passkeys
                          own ? (
                            <Button
                              type="button"
                              className={action}
                              onClick={() => end(own)}
                              aria-label={`End session expiring ${localDate(session.expires)}`}
                            >
                              Sign out
                            </Button>
                          ) : undefined
                        }
                      />
                    );
                  })}
                </PersonCard>
              );
            })}
        {admin && sessions && !everyone && (
          <Button
            type="button"
            className={cn(action, "self-start")}
            onClick={() => run(() => loadEveryone(true))}
          >
            Show everyone's sessions with my passkey
          </Button>
        )}
        {everyone && (
          <GroupNote>
            You can sign out only your own sessions here. To sign someone else
            out, allow them a new passkey under Factory staff.
          </GroupNote>
        )}
      </div>
      {/* the groups below wait for the sessions read to end, so they appear once and never move when the list arrives */}
      {sessionsRead && (
        <SettingsGroup
          title="Spare passkey"
          footer="Register a passkey for another device, so you can sign in there too."
        >
          <div data-row className="flex min-h-11 items-center gap-2 px-4 py-2">
            <Input
              type="text"
              aria-label="Name for a spare passkey"
              placeholder="Passkey name (e.g. Work laptop)"
              maxLength={100}
              value={passkeyName}
              onChange={(event) => setPasskeyName(event.currentTarget.value)}
              className="h-8 min-w-0 grow rounded-md bg-muted px-3 text-[length:var(--fd-text-sm)] outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-9 max-md:text-base"
            />
            <Button
              type="button"
              aria-label="Add a spare passkey"
              className={action}
              onClick={() =>
                run(async () => {
                  await passkeyLogin();
                  await passkeyRegister(passkeyName.trim() || "Spare passkey");
                  setPasskeyName("");
                  setNotice("Spare passkey saved.");
                })
              }
            >
              Add
            </Button>
          </div>
        </SettingsGroup>
      )}

      {admin && sessionsRead && (
        <div className="flex flex-col gap-5">
          <GroupTitle>Factory staff</GroupTitle>
          {members === null ? (
            <Button
              type="button"
              className={cn(action, "self-start")}
              onClick={() => run(() => loadMembers(true))}
            >
              Show staff with my passkey
            </Button>
          ) : (
            members
              .filter((member) => member.active)
              .map((member) => {
                const hasPasskeys = !!member.passkeys?.length;
                return (
                  <ul
                    key={member.email}
                    className={GROUP_BOX}
                    aria-label={`Passkeys for ${member.email}`}
                  >
                    <Row
                      title={member.name || member.email}
                      detail={
                        member.name
                          ? `${member.email}${member.admin ? " · admin" : ""}`
                          : member.admin
                            ? "Admin"
                            : ""
                      }
                    >
                      {staff?.email !== member.email && (
                        <Button
                          type="button"
                          className={action}
                          onClick={() => {
                            setError("");
                            setEnrolment({ member, lost: hasPasskeys });
                          }}
                        >
                          {hasPasskeys
                            ? "Allow a new passkey"
                            : "Approve first passkey"}
                        </Button>
                      )}
                    </Row>
                    {(member.passkeys ?? []).map((passkey) => (
                      <Row
                        key={passkey.credential_id}
                        title={passkey.name || "Passkey"}
                        detail={
                          passkey.short
                            ? "New sessions last 12 hours at most"
                            : "Standard session length"
                        }
                      >
                        <Button
                          type="button"
                          className={action}
                          onClick={() => setShort(member, passkey)}
                          aria-label={`${passkey.short ? "Clear 12-hour limit" : "Mark 12-hour"} for ${passkey.name}, ${member.email}`}
                        >
                          {passkey.short ? "Clear 12-hour" : "Mark 12-hour"}
                        </Button>
                      </Row>
                    ))}
                  </ul>
                );
              })
          )}
        </div>
      )}
      {notice && (
        <p
          role="status"
          className="px-4 text-[length:var(--fd-text-sm)] text-muted-foreground"
        >
          {notice}
        </p>
      )}
      {error && !enrolment && (
        <p
          role="alert"
          className="px-4 text-[length:var(--fd-text-sm)] text-destructive"
        >
          {error}
        </p>
      )}
      {enrolment && (
        <EnrolmentPrompt
          enrolment={enrolment}
          error={error}
          close={() => {
            setEnrolment(null);
            setError("");
          }}
          approve={() =>
            run(async () => {
              await passkeyLogin();
              await gatePost("/admin/enrolment/open", {
                email: enrolment.member.email,
                lost: enrolment.lost,
              });
              setEnrolment(null);
              setNotice("Enrolment is open for 15 minutes.");
              await loadMembers();
            })
          }
        />
      )}
    </div>
  );
}

function EnrolmentPrompt({
  enrolment: { member, lost },
  error,
  close,
  approve,
}: {
  enrolment: Enrolment;
  error: string;
  close: () => void;
  approve: () => Promise<void>;
}) {
  const phone = useDrawers();
  const [checked, setChecked] = useState(false);
  const [busy, setBusy] = useState(false);
  const name = member.name || member.email;
  const title = lost
    ? `Let ${name} add a new passkey?`
    : `Approve the first passkey for ${name}?`;
  const description =
    "They have 15 minutes to add one passkey after a fresh Google sign-in.";
  const details = (
    <>
      {member.admin && (
        <p className="text-sm text-muted-foreground">
          Admins can’t approve their own enrolment.
        </p>
      )}
      {lost && (
        <p className="text-sm text-muted-foreground">
          Their old passkeys will stop working and their open sessions will be
          signed out.
        </p>
      )}
      <Checkbox
        checked={checked}
        onCheckedChange={(value) => setChecked(value === true)}
        disabled={busy}
        className="flex w-full items-start gap-2 rounded-lg border p-3 text-left text-sm focus-visible:outline-2 focus-visible:outline-ring"
      >
        <span
          aria-hidden="true"
          className="grid size-5 shrink-0 place-items-center rounded-sm border border-primary text-primary"
        >
          <CheckboxIndicator>
            <Check className="size-4" />
          </CheckboxIndicator>
        </span>
        They asked for this on a video call with me just now.
      </Checkbox>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button
          type="button"
          className={action}
          onClick={close}
          disabled={busy}
        >
          Cancel
        </Button>
        <Button
          type="button"
          className={primary}
          disabled={!checked || busy}
          onClick={async () => {
            setBusy(true);
            try {
              await approve();
            } finally {
              setBusy(false);
            }
          }}
        >
          {lost ? "Allow with my passkey" : "Approve with my passkey"}
        </Button>
      </div>
    </>
  );
  const onOpenChange = (open: boolean) => {
    if (!open && !busy) close();
  };
  return phone ? (
    <Drawer open onOpenChange={onOpenChange}>
      <DrawerContent className="overflow-auto">
        <div className="space-y-4 break-words p-5 pb-[max(1.25rem,env(safe-area-inset-bottom))]">
          <DrawerTitle>{title}</DrawerTitle>
          <DrawerDescription>{description}</DrawerDescription>
          {details}
        </div>
      </DrawerContent>
    </Drawer>
  ) : (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="max-w-[440px] break-words rounded-xl">
        <DialogTitle className="pr-7 leading-snug">{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
        {details}
      </DialogContent>
    </Dialog>
  );
}
