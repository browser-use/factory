import { Button } from "@ui-sdk/react/button";
import { KeyRound } from "lucide-react";
import { type MouseEvent, type ReactNode, useState } from "react";
import { gatePrimary as primary } from "@/lib/button";
import { gateApi } from "@/lib/factory-auth";
import {
  GateRequestError,
  passkeyLogin,
  passkeyRegister,
  passkeySignIn,
} from "@/lib/gate-passkey";
import {
  type GateIdentity,
  gateReturnPath,
  gateScreen,
  restoreGateReturnHash,
  saveGateReturnHash,
} from "@/lib/gate-session";
import { useGateAction } from "@/lib/use-gate-action";
import { GateShell } from "./GateShell";

const link =
  "text-muted-foreground underline underline-offset-4 text-sm hover:text-foreground";
const note = "text-left text-[13px] text-muted-foreground";

export function GateSignIn({
  identity,
  callbackUrl,
  linkOnly = false,
}: {
  identity: GateIdentity;
  callbackUrl?: string;
  // the gate has no Google sign-in: a first passkey starts from a one-time link made on the Factory's machine
  linkOnly?: boolean;
}) {
  const [lost, setLost] = useState(false);
  const [recovery, setRecovery] = useState(false);
  const [saved, setSaved] = useState(0);
  const [verified, setVerified] = useState(false);
  const { error, setError, run } = useGateAction();
  const destination = gateReturnPath(callbackUrl);
  const google = `${gateApi}/signin/google?${new URLSearchParams({ callbackUrl: destination })}`;
  // Google returns without the fragment: keep the one the expired page had (in callbackUrl), else this page's
  const startGoogle = () =>
    saveGateReturnHash(destination.match(/#.*/)?.[0] ?? window.location.hash);
  const openFactory = (event: MouseEvent<HTMLAnchorElement>) => {
    event.currentTarget.href = restoreGateReturnHash(destination);
  };
  const screen = gateScreen(identity);
  const person = identity && identity !== "unavailable" ? identity : null;
  const viaLink = linkOnly || person?.google === false;
  const freshSignIn = viaLink
    ? "Open a new sign-in link"
    : "Sign in with Google again";
  const touch = (phone = false) =>
    run(async () => {
      try {
        // the passkey just saved confirms this account; signing in, any of the browser's passkeys may
        await (saved ? passkeyLogin() : passkeySignIn(phone));
      } catch (failure) {
        // a passkey the gate doesn't know: the way in is Google, to add one
        if (
          !saved &&
          failure instanceof GateRequestError &&
          failure.status === 403
        )
          throw new GateRequestError(
            `That passkey isn’t set up for Factory.${person ? "" : " Set one up below."}`,
            403,
          );
        throw failure;
      }
      if (saved) setVerified(true);
      else window.location.assign(restoreGateReturnHash(destination));
    });
  const register = (name: string) =>
    run(async () => {
      await passkeyRegister(name);
      setSaved((count) => count + 1);
    });
  const showLost = (value: boolean) => () => {
    setLost(value);
    setError("");
  };
  const account = person && (
    <p className="break-words text-muted-foreground">{person.email}</p>
  );
  let title = "Sign in to Factory";
  let description = "";
  let content: ReactNode;

  if (screen === "unavailable") {
    description = "Sign-in is temporarily unavailable.";
    content = (
      <Button
        type="button"
        className={primary}
        onClick={() => window.location.reload()}
      >
        Try again
      </Button>
    );
  } else if (linkOnly && screen !== "ready" && !saved) {
    title = "Sign in with a link";
    description = "This Factory signs people in with one-time links.";
    content = (
      <>
        {account}
        <p className={note}>
          On the Factory’s machine, in <code>~/software-factory</code>, run{" "}
          <code>
            dist/factory-gate -state ~/.local/state/factory-gate -mint-link
            you@example.com
          </code>{" "}
          with your email and open the link it prints within 15 minutes. It
          takes you to your passkey. No access to the machine? Ask an admin for
          a link.
        </p>
        <Button type="button" className={link} onClick={() => touch()}>
          I already have a passkey
        </Button>
      </>
    );
  } else if (screen === "ready") {
    title = "You’re signed in";
    content = (
      <a className={primary} href={destination} onClick={openFactory}>
        Open the Factory
      </a>
    );
  } else if (saved) {
    title = "Passkey saved";
    description =
      saved === 1
        ? "Add a second so a lost phone never locks you out."
        : "You have a spare passkey.";
    content = !verified ? (
      <Button type="button" className={primary} onClick={() => touch()}>
        <KeyRound aria-hidden="true" className="size-4" />
        Continue with passkey
      </Button>
    ) : (
      <>
        {saved === 1 && (
          <Button
            type="button"
            className={primary}
            onClick={() => register("Spare passkey")}
          >
            Add a second passkey
          </Button>
        )}
        <a className={link} href={destination} onClick={openFactory}>
          {saved === 1 ? "Later, open the Factory" : "Open the Factory"}
        </a>
      </>
    );
  } else if (screen === "first") {
    title = "Add a passkey to finish";
    description = "Once. After this, sign-in is one touch.";
    content = (
      <>
        {account}
        <Button
          type="button"
          className={primary}
          onClick={() => register("First passkey")}
        >
          <KeyRound aria-hidden="true" className="size-4" />
          Create passkey
        </Button>
        <p className={note}>
          Save it in iCloud Keychain or Google Password Manager so it is on your
          other devices too.
        </p>
      </>
    );
  } else if (screen === "approval" || screen === "reauth") {
    const approval = screen === "approval";
    title = approval
      ? "Ask for your first passkey"
      : "Sign in to add your first passkey";
    description = approval
      ? "Sign-up closed. An admin now approves every first passkey."
      : viaLink
        ? "A new sign-in link is needed to add a passkey."
        : "A fresh Google sign-in is needed to add a passkey.";
    content = (
      <>
        {account}
        {approval && (
          <p className={note}>
            Ask a Factory admin. They check it’s you on a video call and approve
            with their own passkey. You then have 15 minutes to sign in again
            and add yours.
          </p>
        )}
        <a className={primary} href={google}>
          {approval ? "Sign in again after approval" : freshSignIn}
        </a>
      </>
    );
  } else if (lost) {
    title = "No passkey on this device";
    content = (
      <>
        {account}
        <Button type="button" className={primary} onClick={() => touch(true)}>
          Use a passkey on my phone
        </Button>
        <Button
          type="button"
          className={link}
          onClick={() => setRecovery(true)}
        >
          {person?.admin
            ? "Ask another admin to allow a new one"
            : "I lost all my passkeys"}
        </Button>
        {recovery && (
          <p className={note}>
            {person?.admin
              ? "Admins can’t let themselves back in. Ask another Factory admin for a video call."
              : "Ask a Factory admin for a video call. They can let you add a new passkey."}{" "}
            Your old passkeys will stop working. {freshSignIn} after they
            approve.
          </p>
        )}
        <a className={link} href={`${google}&reauth=1`} onClick={startGoogle}>
          {viaLink
            ? "Not you? Use your own sign-in link"
            : "Not you? Use another Google account"}
        </a>
        <Button type="button" className={link} onClick={showLost(false)}>
          Back to passkey
        </Button>
      </>
    );
  } else {
    description = "One touch with your passkey.";
    content = (
      <>
        <Button type="button" className={primary} onClick={() => touch()}>
          <KeyRound aria-hidden="true" className="size-4" />
          Continue with passkey
        </Button>
        {person ? (
          <Button type="button" className={link} onClick={showLost(true)}>
            No passkey on this device?
          </Button>
        ) : (
          <a className={link} href={google} onClick={startGoogle}>
            First time here? Set up your passkey
          </a>
        )}
      </>
    );
  }

  return (
    <GateShell header={{ title, description }} error={error}>
      <div className="flex flex-col items-center gap-3">{content}</div>
    </GateShell>
  );
}
