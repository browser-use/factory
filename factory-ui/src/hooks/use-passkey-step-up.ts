import { passkeyLogin } from "@/lib/gate-passkey";

function needsPasskey(body: string) {
  if (body.trim() === "passkey_needed") return true;
  try {
    const { detail, code } = JSON.parse(body);
    return detail === "passkey_needed" || code === "passkey_needed";
  } catch {
    return false;
  }
}

export async function withPasskeyStepUp<Result>(
  send: () => Promise<Result>,
  touch = passkeyLogin,
) {
  try {
    const result = await send();
    if (
      !(result instanceof Response) ||
      result.status !== 403 ||
      !needsPasskey(await result.clone().text())
    )
      return result;
  } catch (error) {
    if (
      !(
        error instanceof Error &&
        "status" in error &&
        error.status === 403 &&
        needsPasskey(error.message)
      )
    )
      throw error;
  }
  await touch();
  return send();
}
