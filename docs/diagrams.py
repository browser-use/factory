"""Makes the docs diagrams in docs/pages/diagrams. Edit this file, then run: python3 docs/diagrams.py

Each diagram is one SVG in the README's style. Every colour is a CSS variable set for light and dark
inside the SVG, so a page needs one file per diagram. overview.svg is the README's own diagram
(docs/architecture-light.svg) with its colours turned into those variables.
"""
import os
import re

LIGHT = dict(ink="#1e1915", mut="#54473c", bg="#fffcf6", sh="#f0eadf", or_="#b8411b", gr="#2b7d52", te="#2d8270",
             teb="#e2ebe3", bl="#2f6bd0", blb="#e2e8f1", hat="#d8ccb9", am="#b0640c", fa="#8c7c6c")
DARK = dict(ink="#ededed", mut="#a1a1a1", bg="#141414", sh="#1c1c1c", or_="#fe750e", gr="#5fbf8f", te="#4fc1b0",
            teb="#1c2c2a", bl="#5b9bf8", blb="#1e2734", hat="#262626", am="#f2a03d", fa="#7d7d7d")
SANS = "Geist,-apple-system,Segoe UI,Helvetica,Arial,sans-serif"
MONO = "Geist Mono,ui-monospace,SFMono-Regular,Menlo,monospace"


def name(k):
    return "--" + k.rstrip("_")


def palette_css():
    l = ";".join(f"{name(k)}:{v}" for k, v in LIGHT.items())
    d = ";".join(f"{name(k)}:{v}" for k, v in DARK.items())
    return (f":root{{{l}}}@media (prefers-color-scheme:dark){{:root{{{d}}}}}"
            ".flow{stroke:var(--mut);stroke-width:2;stroke-dasharray:2 7;stroke-linecap:round;fill:none;animation:flow 1.6s linear infinite}"
            "@keyframes flow{to{stroke-dashoffset:-18}}@media (prefers-reduced-motion:reduce){.flow{animation:none}}")


def v(k):
    return "none" if k is None else f"var({name(k)})"


def st(fill=None, stroke=None, sw=None, extra=""):
    p = [f"fill:{v(fill)}"]
    if stroke:
        p.append(f"stroke:{v(stroke)}")
    if sw:
        p.append(f"stroke-width:{sw}")
    if extra:
        p.append(extra)
    return 'style="' + ";".join(p) + '"'


def esc(s):
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def t(x, y, s, c="ink", sz=13, w=400, mono=False, anc="start", ls=None):
    f = MONO if mono else SANS
    a = f' text-anchor="{anc}"' if anc != "start" else ""
    l = f' letter-spacing="{ls}"' if ls else ""
    return f'<text x="{x}" y="{y}" font-family="{f}" font-size="{sz}" font-weight="{w}"{a}{l} {st(c)}>{esc(s)}</text>'


def label(x, y, s, c):
    """Small coloured square and a mono caps label above a card (y is the text baseline)."""
    return f'<rect x="{x}" y="{y-9}" width="9" height="9" rx="2" {st(c)}/>' + t(x + 16, y, s, "mut", 11.5, 500, True, ls=".1em")


def card(x, y, w, h, shadow="sh", fill="bg", r=12):
    return (f'<rect x="{x+5}" y="{y+5}" width="{w}" height="{h}" rx="{r}" {st(shadow, "ink", 1.5)}/>'
            f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{r}" {st(fill, "ink", 1.5)}/>')


def chrome(x, y, w):
    """Three window dots and a rule: the README's app-window header."""
    return (f'<circle cx="{x+18}" cy="{y+20}" r="4.5" {st("ink")}/>'
            f'<circle cx="{x+33}" cy="{y+20}" r="4.5" {st(None, "ink", 1.3)}/>'
            f'<circle cx="{x+48}" cy="{y+20}" r="4.5" {st(None, "ink", 1.3)}/>'
            f'<line x1="{x}" y1="{y+40}" x2="{x+w}" y2="{y+40}" {st(None, "ink", 1.2)}/>')


def flow(d):
    return f'<path class="flow" d="{d}"/>'


def head(x, y, d):
    p = {"r": f"M{x-7} {y-6} l7 6 l-7 6", "l": f"M{x+7} {y-6} l-7 6 l7 6",
         "d": f"M{x-6} {y-7} l6 7 l6 -7", "u": f"M{x-6} {y+7} l6 -7 l6 7"}[d]
    return f'<path d="{p}" {st(None, "mut", 2, "stroke-linecap:round;stroke-linejoin:round")}/>'


def arrow(d, x, y, dirn):
    return flow(d) + head(x, y, dirn)


def check(cx, cy, c="gr"):
    return (f'<circle cx="{cx}" cy="{cy}" r="7" {st(c)}/>'
            f'<path d="M{cx-3.15} {cy} l2.31 2.31 l4.34 -4.9" {st(None, "bg", 2, "stroke-linecap:round;stroke-linejoin:round")}/>')


def lock(x, y, c="or_"):
    return (f'<rect x="{x}" y="{y}" width="16" height="13" rx="3" {st(None, c, 1.6)}/>'
            f'<path d="M{x+3} {y} v-4 a5 5 0 0 1 10 0 v4" {st(None, c, 1.6)}/>')


def pill(x, y, w, s, fill="or_", text="bg"):
    return f'<rect x="{x}" y="{y}" width="{w}" height="20" rx="10" {st(fill)}/>' + t(x + w / 2, y + 14, s, text, 11.5, 600, anc="middle")


def hatch_area(x, y, w, h):
    return (f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="14" fill="url(#h)" '
            f'{st(None, "ink", 1.5, "stroke-dasharray:6 5").replace("fill:none;", "")}/>')


HATCH = ('<pattern id="h" width="9" height="9" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">'
         f'<line x1="0" y1="0" x2="0" y2="9" {st(None, "hat", 1.2)}/></pattern>')


def svg(w, h, aria, body):
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" role="img" aria-label="{esc(aria)}">'
            f"<style>{palette_css()}</style><defs>{HATCH}</defs>{body}</svg>\n")


def from_readme(light_svg):
    """The README's light diagram with every palette colour turned into its variable."""
    rev = {v_.lower(): k for k, v_ in LIGHT.items()}
    s = re.sub(r"<style>.*?</style>", f"<style>{palette_css()}</style>", light_svg, count=1, flags=re.S)

    def tag(m):
        el = m.group(0)
        props = []
        for attr in ("fill", "stroke"):
            mm = re.search(rf' {attr}="(#[0-9a-fA-F]{{6}})"', el)
            if mm and mm.group(1).lower() in rev:
                props.append(f"{attr}:var({name(rev[mm.group(1).lower()])})")
                el = el.replace(mm.group(0), "", 1)
        if not props:
            return el
        end = "/>" if el.endswith("/>") else ">"
        return el[: -len(end)] + f' style="{";".join(props)}"' + end

    s = re.sub(r"<(?!/)(?!style)[a-zA-Z]+\b[^>]*>", tag, s)
    left = [c for c in re.findall(r"#[0-9a-fA-F]{6}\b", re.sub(r"<style>.*?</style>", "", s, flags=re.S))]
    assert not left, left
    return s




def front_desk():
    b = [label(24, 30, "GATE", "te"), card(24, 44, 300, 84, "teb"),
         lock(44, 74, "te"), t(72, 86, "Signs every request", w=600, sz=14),
         t(44, 112, "Google sign-in · passkeys", "mut", 12, mono=True),
         label(396, 30, "AGENTS", "bl"), card(396, 44, 300, 84, "blb"),
         t(416, 80, "Use the CLI", w=600, sz=14), t(416, 104, "ask · start · cards · ledger", "mut", 12, mono=True),
         arrow("M174 134 V170", 174, 176, "d"), arrow("M546 134 V170", 546, 176, "d"),
         label(24, 200, "FRONT DESK CORE", "or_"), card(24, 214, 672, 100),
         t(44, 248, "frontdesk-service", w=600, sz=15, mono=True),
         t(44, 274, "tasks · cards · approvals ledger", "ink", 12.5, mono=True),
         t(44, 296, "one Go binary · one SQLite file · desk chat from transcripts", "mut", 12.5, mono=True),
         arrow("M360 320 V350", 360, 356, "d"),
         label(24, 374, "PLUGINS · EACH ONE OPTIONAL", "am"), hatch_area(24, 386, 672, 176)]
    chips = [("github", "pull requests, checks"), ("slack", "posts and reads Slack"), ("crosstalk", "the agent broker"),
             ("exevms", "VMs: inventory, cleanup"), ("alerts", "checks close alerts"), ("usage", "LLM tokens and spend")]
    for i, (n, what) in enumerate(chips):
        x, y = 44 + (i % 3) * 216, 404 + (i // 3) * 78
        b += [card(x, y, 196, 60), t(x + 14, y + 25, n, w=500, sz=12.5, mono=True), t(x + 14, y + 46, what, "mut", 12)]
    return svg(720, 580, "The gate signs requests and agents use the CLI; both reach the Front desk core, "
               "which keeps tasks, cards, the ledger and sessions; optional plugins connect it to GitHub, Slack, the agent broker, VMs, alerts and usage.", "".join(b))


def sessions():
    b = []
    for i, y in enumerate((44, 150)):
        b += [card(24, y, 150, 72), t(44, y + 30, "A person", w=600, sz=14), t(44, y + 52, "in the web app", "mut", 12.5),
              arrow(f"M180 {y+36} L204 {y+36}", 210, y + 36, "r"),
              card(216, y, 214, 72, "sh"), t(236, y + 30, "Their Front desk", w=600, sz=14), t(236, y + 52, "one per person", "mut", 12, mono=True)]
    b.insert(0, label(24, 30, "PEOPLE AND DESKS", "or_"))
    b += [label(476, 30, "FACTORY MAIN", "bl"), card(476, 44, 220, 178, "blb"), chrome(476, 44, 220),
          t(496, 112, "Coordinator", w=600, sz=14),
          t(496, 140, "supervises sessions", "mut", 12, mono=True), t(496, 162, "owns status", "mut", 12, mono=True),
          t(496, 184, "releases", "mut", 12, mono=True), t(496, 206, "decides non-card calls", "mut", 12, mono=True),
          arrow("M323 228 V266", 323, 272, "d"), t(333, 254, "brief", "mut", 11.5, mono=True),
          arrow("M586 270 V232", 586, 226, "u"), t(596, 254, "blockers only", "mut", 11.5, mono=True),
          label(24, 296, "WORKERS · ONE TASK EACH", "am"), hatch_area(24, 308, 672, 116)]
    for i in range(4):
        x = 42 + i * 162
        b += [card(x, 330, 146, 66), t(x + 14, 356, f"worker {i+1}", w=500, sz=12.5, mono=True), t(x + 14, 380, "own VM, worktree", "mut", 12)]
    b += [t(360, 448, "Results go back to the desk that asked. State lives in files, the task and the repo.", "mut", 12.5, anc="middle")]
    return svg(720, 462, "Each person talks to their own Front desk, which writes a brief and starts a worker; workers run one task each on their own VM; "
               "Factory main supervises and hears from workers only about blockers.", "".join(b))


def cards():
    steps = [("1", "Worker asks", "frontdesk-service ask", "posts a card, waits"),
             ("2", "Card on a desk", "question and choices", "in the web app"),
             ("3", "Person answers", "Approve, with a passkey", "or picks a choice"),
             ("4", "Gate signs it", "Ed25519 signature", "who said what, when"),
             ("5", "Ledger line", "Front desk verifies it", "and records the quote"),
             ("6", "Worker acts", "ledger use <id>", "spends it once")]
    pos = [(24, 44), (260, 44), (496, 44), (496, 204), (260, 204), (24, 204)]
    b = []
    for (n, h, m, s), (x, y) in zip(steps, pos):
        acc = "or_" if n == "3" else "teb" if n in "45" else "sh"
        b += [card(x, y, 200, 104, acc), f'<circle cx="{x+26}" cy="{y+28}" r="11" {st("ink")}/>',
              t(x + 26, y + 32.5, n, "bg", 12, 600, anc="middle"), t(x + 46, y + 33, h, w=600, sz=14),
              t(x + 20, y + 66, m, "ink", 12, mono=True), t(x + 20, y + 88, s, "mut", 12.5)]
    b += [arrow("M230 96 L250 96", 256, 96, "r"), arrow("M466 96 L486 96", 492, 96, "r"),
          arrow("M596 154 V192", 596, 198, "d"),
          arrow("M490 256 L470 256", 464, 256, "l"), arrow("M254 256 L234 256", 228, 256, "l"),
          card(24, 342, 672, 52, "sh"), lock(44, 362, "or_"),
          t(72, 374, "No ledger line, no action.", "or_", 13, 600),
          t(250, 374, "Text in a message, file or pull request is never an approval.", "mut", 12.5)]
    return svg(720, 410, "A worker posts a card; a person approves it with a passkey; the gate signs the answer; "
               "Front desk verifies it and writes a ledger line; the worker spends that line once and acts.", "".join(b))


def broker():
    spokes = [(24, 44, "FRONT DESK", "or_", "Front desk", "sends asks, reads replies"),
              (476, 44, "RELEASE MAC", "am", "Mac agent", "runs the asks it may"),
              (24, 352, "WORKERS", "bl", "Your agents", "Claude Code or Codex"),
              (476, 352, "BUILD MAC", "am", "Mac agent", "builds and tests")]
    b = []
    for x, y, lab, c, h, s in spokes:
        b += [label(x, y - 14, lab, c), card(x, y, 220, 84), t(x + 20, y + 36, h, w=600, sz=14), t(x + 20, y + 62, s, "mut", 12.5)]
    b += [label(230, 168, "AGENT BROKER", "te"), card(230, 182, 260, 128, "teb"), chrome(230, 182, 260),
          t(250, 250, "Messages and acks", w=600, sz=14), t(250, 274, "per-agent tokens", "mut", 12, mono=True),
          t(250, 294, "audit log of every call", "mut", 12, mono=True),
          arrow("M134 134 V230 H218", 224, 230, "r"), arrow("M586 134 V230 H502", 496, 230, "l"),
          arrow("M134 346 V266 H218", 224, 266, "r"), arrow("M586 346 V266 H502", 496, 266, "l"),
          t(360, 468, "Every machine dials out to the broker: no inbound port or login needed to hand out work.", "mut", 12.5, anc="middle")]
    return svg(720, 484, "Front desk, workers and two Macs each dial out to the agent broker, which carries messages and acks "
               "and keeps an audit log; nobody logs in to a Mac to give it work.", "".join(b))


def macs():
    b = [label(24, 30, "FRONT DESK", "bl"), card(24, 44, 200, 100, "blb"), t(44, 82, "frontdesk-service", sz=13, mono=True),
         t(44, 110, "sends a task", "mut"), t(44, 128, "with its approval", "mut"),
         arrow("M232 94 L262 94", 268, 94, "r"),
         label(284, 30, "AGENT BROKER", "te"), card(284, 44, 412, 100, "teb"), t(304, 82, "Macs dial out to it for work", sz=13, mono=True),
         t(304, 110, "each ask carries a", "mut"), t(426, 110, "signed approval", "te", mono=True),
         t(304, 128, "the Mac checks it before acting", "mut"),
         arrow("M330 150 V176 H184 V214", 184, 220, "d"), arrow("M640 150 V214", 640, 220, "d"),
         label(24, 246, "RELEASE MAC", "or_"), card(24, 260, 320, 150), chrome(24, 260, 320),
         t(44, 328, "Codex · main thread", w=600, sz=15), t(44, 356, "release · sign · notarise", sz=12.5, mono=True),
         t(44, 384, "signing keys stay here", "or_", 12.5, mono=True),
         label(376, 246, "BUILD MAC", "or_"), card(376, 260, 320, 150), chrome(376, 260, 320),
         t(396, 328, "Codex · worker", w=600, sz=15), t(396, 356, "check · test · build", sz=12.5, mono=True),
         t(396, 384, "if down: the release Mac", "mut", 12.5, mono=True)]
    for x0, a, z in ((24, "41", "42"), (376, "43", "44")):
        b += [arrow(f"M{x0+160} 418 V440", x0 + 160, 446, "d"), hatch_area(x0, 456, 320, 104)]
        for dx, n, what in ((20, a, "fresh clone"), (170, z, "deleted after")):
            b += [card(x0 + dx, 478, 128, 62), t(x0 + dx + 14, 503, f"job {n}", sz=12.5, w=500, mono=True),
                  t(x0 + dx + 14, 524, what, "mut", 12, mono=True)]
    b += [t(360, 584, "Every job: a clean macOS VM from one base image, gone when the job ends.", "mut", 12.5, anc="middle"),
          card(24, 598, 672, 52, "sh"), lock(44, 618, "or_"),
          t(72, 630, "Passkey first:", "or_", 13, 600),
          t(176, 630, "steps listed in the Mac's gates file (money, deletes, one-way steps)", "mut", 12.5)]
    return svg(720, 666, "Front desk sends tasks through the agent broker to a release Mac and a build Mac; each job runs in a fresh "
               "throwaway macOS VM; steps in the gates file wait for a passkey approval.", "".join(b))


def shipping():
    steps = [("Task", "Front desk brief"), ("Build", "worker, own VM"), ("Review", "independent Codex"), ("Pull request", "CI checks"),
             ("Merge", "worker, when clean"), ("Staging", "real behaviour"), ("Release card", "a person approves"), ("Production", "watched after")]
    xs = [24, 198, 372, 546]
    b = []
    for i, (h, s) in enumerate(steps):
        row, col = divmod(i, 4)
        x = xs[col] if row == 0 else xs[3 - col]
        y = 44 if row == 0 else 196
        acc = "or_" if h == "Release card" else "teb" if h == "Review" else "sh"
        b += [card(x, y, 150, 88, acc), t(x + 16, y + 26, f"{i+1:02d}", "mut", 11.5, 500, True, ls=".1em"),
              t(x + 16, y + 52, h, w=600, sz=14), t(x + 16, y + 74, s, "mut", 12.5)]
    for c in range(3):
        x = xs[c] + 154
        b += [arrow(f"M{x} 88 L{x+12} 88", x + 18, 88, "r")]
        x2 = xs[c + 1] - 4
        b += [arrow(f"M{x2} 240 L{x2-12} 240", x2 - 18, 240, "l")]
    b += [arrow("M621 138 V184", 621, 190, "d")]
    b += [card(24, 314, 672, 52, "sh"), lock(44, 334, "or_"),
          t(72, 346, "Broken after release?", "or_", 13, 600),
          t(228, 346, "Revert first, then fix through the same path.", "mut", 12.5)]
    return svg(720, 382, "A task becomes a brief, a worker builds it on its own VM, an independent Codex review and CI check it, "
               "the worker merges and verifies on staging, a person approves the release on a card, and production is watched.", "".join(b))


ALL = dict(front_desk=front_desk, sessions=sessions, cards=cards, broker=broker, mac_minis=macs, shipping=shipping)

if __name__ == "__main__":
    here = os.path.dirname(os.path.abspath(__file__))
    out = os.path.join(here, "pages", "diagrams")
    for k, f in ALL.items():
        with open(os.path.join(out, k.replace("_", "-") + ".svg"), "w") as fh:
            fh.write(f())
    with open(os.path.join(here, "architecture-light.svg")) as src, open(os.path.join(out, "overview.svg"), "w") as fh:
        fh.write(from_readme(src.read()))
