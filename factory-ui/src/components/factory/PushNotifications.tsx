import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import type { SettingRow } from "@/components/factory/Settings";
import { apiService } from "@/lib/api";
import { fromB64url } from "@/lib/passkey";

type PushState = "unsupported" | "install" | "blocked" | "off" | "on";

const STATUS: Record<PushState, string> = {
  unsupported: "Not available",
  install: "Off",
  blocked: "Blocked",
  off: "Off",
  on: "On",
};

const HINT: Partial<Record<PushState, string>> = {
  unsupported: "This browser can't show notifications",
  install: "Add to Home Screen first",
  blocked: "Turn them on in this device's settings",
  on: "On. Turn them off in this device's settings",
};

// iPadOS calls itself a Mac, so a touch screen tells them apart
const isIos = () =>
  /iPad|iPhone|iPod/.test(navigator.userAgent) ||
  (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);

const isInstalled = () =>
  matchMedia("(display-mode: standalone)").matches ||
  (navigator as { standalone?: boolean }).standalone === true;

const supported = () =>
  "serviceWorker" in navigator &&
  "PushManager" in window &&
  "Notification" in window;

async function currentSubscription() {
  const registration = await navigator.serviceWorker.getRegistration();
  return (await registration?.pushManager.getSubscription()) ?? null;
}

/** Whether this device gets native notifications: allowed, subscribed, and the service has it (told again here, so a
 * device the service dropped falls back to toasts). Such a device shows no toasts for what the service pushes. */
export async function pushOn() {
  try {
    if (!supported() || Notification.permission !== "granted") return false;
    const subscription = await currentSubscription();
    if (!subscription) return false;
    await register(subscription);
    return true;
  } catch {
    return false;
  }
}

/** Tells the service about this device, for whoever is signed in now. Saying it again changes nothing. */
async function register(subscription: PushSubscription) {
  const { keys } = subscription.toJSON();
  await apiService.subscribePush({
    endpoint: subscription.endpoint,
    p256dh: keys?.p256dh ?? "",
    auth: keys?.auth ?? "",
  });
}

async function readState(): Promise<PushState> {
  // iOS offers notifications only to a page opened from the home screen
  if (isIos() && !isInstalled()) return "install";
  if (!supported()) return "unsupported";
  if (Notification.permission === "denied") return "blocked";
  if (Notification.permission !== "granted") return "off";
  // the browser's subscription alone proves nothing: "on" means the service has this device
  try {
    const subscription = await currentSubscription();
    if (!subscription) return "off";
    await register(subscription);
    return "on";
  } catch {
    return "off";
  }
}

/** Registers the service worker and this device. Only a tap may call it, and iOS needs the permission asked first. */
async function enable(): Promise<PushState> {
  const permission = await Notification.requestPermission();
  if (permission !== "granted")
    return permission === "denied" ? "blocked" : "off";
  const { public_key } = await apiService.getPushKey();
  await navigator.serviceWorker.register("/sw.js");
  const registration = await navigator.serviceWorker.ready;
  const subscription = await registration.pushManager.subscribe({
    userVisibleOnly: true,
    applicationServerKey: fromB64url(public_key),
  });
  await register(subscription);
  return "on";
}

/** The "Notifications on this device" row of Settings: its state, and Enable or Send test. */
export function usePushRow(): SettingRow {
  const [state, setState] = useState<PushState>();
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState("");
  useEffect(() => {
    void readState().then(setState);
  }, []);
  const run = async (action: () => Promise<void>, failure: string) => {
    setBusy(true);
    setNote("");
    try {
      await action();
    } catch {
      setNote(failure);
    } finally {
      setBusy(false);
    }
  };
  const onEnable = () =>
    run(async () => {
      const next = await enable();
      setState(next);
      if (next === "on") setNote("Notifications are on");
    }, "Couldn't turn them on. Try again.");
  const onTest = () =>
    run(async () => {
      const subscription = await currentSubscription();
      const { sent } = subscription
        ? await apiService.testPush(subscription.endpoint)
        : { sent: false };
      if (sent) {
        setNote("Sent");
        return;
      }
      setState("off");
      setNote("This device is no longer registered. Turn the switch on again.");
    }, "Couldn't send it. Try again.");
  // one switch for on and off; turning them off again lives in the device's settings, so the switch only turns them on
  const toggle =
    state === "off" || state === "on" ? (
      <Switch
        checked={state === "on"}
        disabled={busy || state === "on"}
        aria-label="Notifications on this device"
        onCheckedChange={() => void onEnable()}
      />
    ) : null;
  const action =
    state === "on" ? (
      <Button
        type="button"
        variant="ghost"
        size="sm"
        disabled={busy}
        onClick={() => void onTest()}
      >
        Send test
      </Button>
    ) : null;
  return {
    key: "push",
    title: "Notifications on this device",
    live: true,
    hint:
      note ||
      (state && HINT[state]) ||
      "Native notifications instead of toasts",
    control: state ? (
      <>
        {action}
        {toggle ?? (
          <span className="text-muted-foreground">{STATUS[state]}</span>
        )}
      </>
    ) : null,
  };
}
