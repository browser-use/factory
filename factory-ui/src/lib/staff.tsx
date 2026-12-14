import { createContext, useContext } from "react";
import { gateApi } from "@/lib/factory-auth";

type Staff = {
  email: string;
  name: string | null;
  image: string | null;
  gateAdmin?: boolean;
};

const StaffContext = createContext<Staff | null>(null);

export const StaffProvider = StaffContext.Provider;

/** The signed-in staff member, or null on the sign-in pages. */
export const useStaff = () => useContext(StaffContext);

/** Ends the session and returns to sign-in. */
export async function signOut() {
  const ended = await fetch(`${gateApi}/signout`, { method: "POST" }).then(
    (r) => r.ok,
    () => false,
  );
  // the session still stands: sign-in would send the person straight back in, and their drafts stay theirs
  if (!ended) return window.alert("Couldn't sign out. Try again.");
  // an unsaved card edit is this person's: the next sign-in in this tab must not find it
  window.location.assign("/auth/gate");
}
