# Factory UI

Run `npm ci`, then `npm run dev` to develop or `npm run build` to build the app.
Run `npm run check` for formatting and lint checks.

Set `FACTORY_GATE_URL` to the gate service URL. Outside Vercel, a loopback HTTP
URL (`127.0.0.1` or `[::1]`) works with the standalone Gate without an OIDC
token. Remote Gate requests require HTTPS and a Vercel OIDC token. To enable public previews of
explicitly shared artifacts, set `FACTORY_PUBLIC_ORIGIN` to the app's canonical
HTTPS origin (for example, `https://factory.example.com`).

## Asset licenses

- `src/assets/Geist-SemiBold.ttf` and `src/assets/GeistMono-Medium.ttf`: SIL Open Font License 1.1; see `src/assets/OFL.txt`.
- `public/icons/factory.svg`, its `public/icons/factory-180.png` derivative, and the original inline Factory and agent graphics in `src/lib/og-mark.tsx` and `src/components/factory/Agent.tsx`: original work of this project, MIT like the rest of the repository (see the root LICENSE).
- Geist served by the Google Fonts stylesheet is also SIL Open Font License 1.1.
