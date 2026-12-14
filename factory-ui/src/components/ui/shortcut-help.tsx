type Key = [keys: string, description: string];
export type Shortcut = [string, Key[]];
// Keys TopNav handles on every page.
const ANYWHERE: Shortcut = ["Anywhere", [["t", "paper / dark theme"]]];
export function ShortcutHelp({
  groups,
  onClose,
}: {
  groups: Shortcut[];
  onClose: () => void;
}) {
  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: esc closes via the page key handler
    // biome-ignore lint/a11y/noStaticElementInteractions: backdrop click closes
    <div className="kx-help" onClick={onClose}>
      <div role="dialog" aria-label="Keyboard shortcuts">
        {[...groups, ANYWHERE].map(([h, ks]) => (
          <HelpGroup key={h} h={h} ks={ks} />
        ))}
      </div>
    </div>
  );
}
function HelpGroup({ h, ks }: { h: string; ks: Key[] }) {
  return (
    <>
      <h3>{h}</h3>
      {ks.map(([k, d]) => (
        <KeyRow key={k + d} k={k} d={d} />
      ))}
    </>
  );
}
function KeyRow({ k, d }: { k: string; d: string }) {
  return (
    <>
      <span>
        {k.split(" ").map((x, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: keys are positional
          <span key={i}>
            {i ? " " : ""}
            <kbd>{x}</kbd>
          </span>
        ))}
      </span>
      <span>{d}</span>
    </>
  );
}
