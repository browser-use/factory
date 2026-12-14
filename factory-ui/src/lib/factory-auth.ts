export const gateApi = "/api/gate";
const frontDeskEndpoint = "/admin/factory/front-desk";
export const legacyAdminProxy = "/api/admin-proxy";
export const legacyFrontDeskApi = legacyAdminProxy + frontDeskEndpoint;

const movedRoutes = [
  [/^\/admin(\/issues(?:\/[^/]+(?:\/(?:status|severity))?)?)$/, "$1"],
  [/^\/admin\/factory(\/(?:now|issue-flow|overview|shipped))$/, "$1"],
] as const;

export function factoryApiUrl(endpoint: string) {
  if (endpoint.startsWith(`${frontDeskEndpoint}/`))
    return `${gateApi}/fd${endpoint.slice(frontDeskEndpoint.length)}`;
  const queryStart = endpoint.indexOf("?");
  const path = queryStart < 0 ? endpoint : endpoint.slice(0, queryStart);
  const query = queryStart < 0 ? "" : endpoint.slice(queryStart);
  for (const [pattern, replacement] of movedRoutes) {
    if (pattern.test(path))
      return `${gateApi}/fd${path.replace(pattern, replacement)}${query}`;
  }
  return null;
}

export function factoryFileUrl(endpoint: string) {
  return factoryApiUrl(endpoint) ?? `${gateApi}/unavailable`;
}

export function factoryLinkedUrl(url: string) {
  const origin =
    typeof window === "undefined" ? undefined : window.location.origin;
  const path =
    origin && url.startsWith(`${origin}/`) ? url.slice(origin.length) : url;
  return path.startsWith(`${legacyAdminProxy}/`)
    ? factoryFileUrl(path.slice(legacyAdminProxy.length))
    : url;
}
