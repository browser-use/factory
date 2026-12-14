// WebAuthn options and answers as JSON, for browsers without PublicKeyCredential.parse*FromJSON / toJSON.

type Json = Record<string, unknown>;

export const fromB64url = (s: string) => {
  const b = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(b, (c) => c.charCodeAt(0));
};

export const toB64url = (buf: ArrayBuffer | ArrayBufferView | null) => {
  if (!buf) return null;
  const bytes =
    buf instanceof ArrayBuffer
      ? new Uint8Array(buf)
      : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
  return btoa(String.fromCharCode(...bytes))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
};

const withIds = (list: unknown) =>
  Array.isArray(list)
    ? (list.map((c: Json) => ({
        ...c,
        id: fromB64url(c.id as string),
      })) as unknown as PublicKeyCredentialDescriptor[])
    : undefined;

type PKC = typeof PublicKeyCredential & {
  parseCreationOptionsFromJSON?: (
    o: Json,
  ) => PublicKeyCredentialCreationOptions;
  parseRequestOptionsFromJSON?: (o: Json) => PublicKeyCredentialRequestOptions;
};

export function creationOptions(o: Json): PublicKeyCredentialCreationOptions {
  const P = PublicKeyCredential as PKC;
  if (P.parseCreationOptionsFromJSON) return P.parseCreationOptionsFromJSON(o);
  const user = o.user as Json;
  return {
    ...(o as unknown as PublicKeyCredentialCreationOptions),
    challenge: fromB64url(o.challenge as string),
    user: {
      ...(user as unknown as PublicKeyCredentialUserEntity),
      id: fromB64url(user.id as string),
    },
    excludeCredentials: withIds(o.excludeCredentials),
  };
}

export function requestOptions(o: Json): PublicKeyCredentialRequestOptions {
  const P = PublicKeyCredential as PKC;
  if (P.parseRequestOptionsFromJSON) return P.parseRequestOptionsFromJSON(o);
  return {
    ...(o as unknown as PublicKeyCredentialRequestOptions),
    challenge: fromB64url(o.challenge as string),
    allowCredentials: withIds(o.allowCredentials),
  };
}

/** The credential as JSON, in the shape go-webauthn parses. */
export function credentialJSON(c: PublicKeyCredential): Json {
  const own = (c as PublicKeyCredential & { toJSON?: () => Json }).toJSON;
  if (own) return own.call(c);
  const r = c.response as AuthenticatorResponse & {
    attestationObject?: ArrayBuffer;
    authenticatorData?: ArrayBuffer;
    signature?: ArrayBuffer;
    userHandle?: ArrayBuffer | null;
    getTransports?: () => string[];
  };
  const response: Json = { clientDataJSON: toB64url(r.clientDataJSON) };
  if (r.attestationObject) {
    response.attestationObject = toB64url(r.attestationObject);
    response.transports = r.getTransports?.() ?? [];
  } else {
    response.authenticatorData = toB64url(r.authenticatorData ?? null);
    response.signature = toB64url(r.signature ?? null);
    response.userHandle = toB64url(r.userHandle ?? null);
  }
  return {
    id: c.id,
    rawId: toB64url(c.rawId),
    type: c.type,
    authenticatorAttachment: c.authenticatorAttachment ?? undefined,
    clientExtensionResults: c.getClientExtensionResults(),
    response,
  };
}
