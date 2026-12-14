---
name: artifacts
description: "The claude-artifacts tool's own rules for publishing and designing artifact pages (pages, design, editorial, diagrams). Read before making or restyling an artifact."
model: inherit
connectors: []
---

Factory pages, from the artifacts tool's guide. The person's own words on style, then the product's design system, always come before this.

# What a factory page is

- One complete HTML file, beginning `<!DOCTYPE html>`, with a `width=device-width` viewport meta. To post a Markdown document, write an HTML page from its content.
- The `<title>` is a two-to-four-word name, specific enough to find among many, with no explainer after a dash or colon; use the person's own name for it if they gave one.
- What a page cannot do (a download, a live feed, a form that submits): tell the person, and never fake it.
- Self-contained: inline CSS; no script; no `<link>`, outside fonts or network requests; images as data: URIs or links from `frontdesk-service image-put` (WebP, never customer data). Use system font stacks, or a font inlined as a data: URI.
- Post FYI reports and explainers in the task thread with `frontdesk-service ask --fyi`. A decision card may carry one HTML page above its options; only an FYI can carry a PDF. Start from `templates/artifacts/` in this repository where one fits.
- A decision or to-do card usually carries one page made with `frontdesk-service card-page <spec.json> <out.html>` (spec fields: `card-page -h`; its word limits read all `<text>` and `<title>` of one inline SVG as one sentence, so keep SVG labels short, drop `<title>`, and put a legend in a `<p>`), or no page and `ask` makes one from the card's words; `ask` refuses any other page. A card with `--quote` takes no page: `ask` always draws it, so nothing covers the exact text. A behaviour video goes in a section's `pictures` (the helper embeds it), and phone shots or clips in its `phone_pictures` (files are relative to the spec). A mock-up shows as real-size screenshots of each look (dark and light), desktop in a section's `pictures` and phone in its `phone_pictures`, captured in an isolated browser test environment; `card-page` takes no mock-up HTML, and a section's `html` takes only plain markup or inline SVG (no `<style>`, `<script>`, `<link>` or frames).
- Build reports in the reader’s selected report style using `frontdesk-service card-page -report <style> <spec.json> <out.html>`. For a PDF, print the same page and check each rendered page before posting.
- Every page gets a WebP of its first screen as its preview, drawn by the service.
- Link to other sites with a plain `<a href>`. mailto:, tel: and other non-web links fail for many viewers: keep the link, show the address or number as text too, and never report a message as sent.
- A sideways carousel, gallery or slider is a native scroller: overflow-x: auto with scroll-snap-type: x mandatory, one snap child per item, min-width: 0 on every flex or grid child that holds it.
- A long document adds one unwrapped row of section links (`.scroll`, sticky only above 900px).

## Card pages
Every card page uses one sheet, shown in each viewer's Report style, so a reader learns it once. `card-page` fills `templates/artifacts/card-reference.html`; it carries the fonts and layout, so pages add no styling of their own.

Every decision card looks like `templates/artifacts/card-reference.html`. Write it for someone who has ten seconds and no context, in this order, because each part answers the reader's next question:
1. What this is (kind, where, when) in one small line, so they know whether it's for them.
2. The point as the heading: the question to decide, or the result.
3. One lead sentence, plain: what changes and why now. Keep codes and ids (ticket and PR numbers, commits, backticked code) out of the title and lead ; they are fine below it. On every card, to-dos included, avoid internal names (VMs, hosts, integrations, environment variables, error codes, file paths) in the title, any paragraph of the note and a decision page's lead; no paragraph over two lines (skill `writing`; keep a paragraph under 30 words and a sentence under 25; quotes, code and a draft in `<article class="draft">` are exempt).
4. Sections that open with their own point, so skimming the first lines gives the whole story.
5. Everything else as one diagram, short table, short list or picture per point, not prose (Card pages win over Long text on a card).
6. Options as a numbered list with labels of at most six words, one line each with its trade-off after a dash, the recommended one marked, and one sentence of at most 12 words on why (on a decision card, the buttons below pick by these numbers).
7. No sources or evidence block: at most links on the numbers themselves; the evidence stays in the task's notes.
8. Desktop screenshots and mock-ups stack at full card width, never side by side .
9. A study, audit or review of "all", "every" or "full": its report page puts the coverage table right after the lead sentence, and may run past the word limit for one full section per named item.
Reports and proposals for a person: one visual per point (a chart or a small before→after diagram) with 1–2 lines of impact, a number in each, under it; no divider lines, bordered boxes, undo or "how we'd do it" lines unless asked (a plan or proposal card's implementation section is asked for); about 300 words of prose at most. A visual page reaches a person only after its real-browser render at desktop and phone width has been looked at on the UI-test VM; if that browser is down, say so and wait, never send it unchecked.
One deliverable goes out as one link or one PDF, never several files or screenshots of its pages.
Leave out any part the card doesn't need. Judge the result as skill `emil-design-eng` does: every element earns its place.

# Long text

When the content is mostly words (a write-up, review, status, plan, audit), the page edits it to be scanned:

1. The decision, conclusion or ask in one sentence, first; the first screen holds the title, that sentence and the tally graphic.
2. One tally graphic that sums it up: counts by verdict, a timeline, or a map of options.
3. The items, each with any risk beside it, then one table sorted by what matters most.
4. Headings that state their section's point ("Two of the five fixes need a migration"), never a topic word.
5. Detail last, folded in `<details>`: logs and long reference tables.

Keep every fact, decision, owner and caveat. Calm 16px text on a plain ground; decision first, reasons next, reference matter last; text and tables share one left edge and one width system. Use their numbers as given; where two disagree, say so in a line. Draft, confidentiality and don't-quote notices stay at the top; caveats stay beside the numbers they qualify. Prose becomes short paragraphs, lists and real tables, with up to three more simple graphics where prose describes a sequence, structure or quantity.

# Design

You are the page's designer as much as its author. The person judges it in the first second, from the first screen on a laptop or a phone. Pages written by models are usually competent and forgettable: heading, intro, a row of bordered tiles, a small default chart, grey capital labels on a pale ground. The best have one idea taken from the subject, one custom picture that carries it, committed colour and type, and then the care of a product designer: insider detail, finished copy, a compact balanced layout and no slips at any width. Boldness without that polish loses to a plain, tidy page. An edit of an existing page keeps its look; the plan below is for a new page or a restyle the person asked for. Give form controls stable ids. It must work at 400px wide and beside a chat at about 700px, with no sideways page scroll; one-screen pages use height:100% on html and body, not 100vh. Everything meant to be read is there at load, with nothing waiting for a scroll to reveal it; a tool or mock-up opens in a realistic working state with the person's data or marked examples. Say at most one plain sentence about the design.

## The plan is a six-line comment at the top of `<style>`

```
/* VOICE work, document, website or app mock-up
   IDEA the real thing from this subject's world the page behaves like
   PICTURE the one large custom graphic and what it shows
   COLOUR ground, ink, two or three working colours
   TYPE display face + text face
   LAYOUT how the first screen divides on a laptop, and on a phone */
```

First, what did they ask for? When it is a working thing (board, list, form, chart of people, settings screen, timer, card), that thing is the picture: it opens at the top of the first screen under a modest title, complete and beautifully made, with no hero, slogan or extra chart in front of it. Data, reports and decisions are headed by their finding.

VOICE sets how loud the idea is. Match the feeling of the occasion: tender, calm, formal and elegant subjects want few hues, fine detail and air; only children and parties want many bright colours.
- Work (dashboards, reports, comparisons, technical diagrams, money): the standard is the graphics desk of a great financial newspaper. True chart forms with no props or scenery, fine rules, exact alignment, one colour leading the marks, one visual language from top to bottom. Dense and ordered: the first screen carries the finding as its title, the key figures with their change, and the main chart complete with its axis; often a second chart beside it. Then what to do about it.
- Document: as Long text above. Asked for plain or corporate: white, black, one sober blue, moderate sizes, perfection in the tables.
- Everyday (learning, habits, travel, study, hobbies): the idea is visible in colour fields, type and a stylised picture, and the working parts stay clear.
- Occasion (landing pages, websites, children, art): an illustrated poster, exuberant or hushed as the subject is. A website or landing page is whole, from navigation through every section written out to a closing call to action and a footer with contact.
- App mock-up: the whole page, with no pitch around it. It looks like a shipped product: status bar, neutral sans, platform spacing, full realistic content that fits the frame uncut.

IDEA. What would this be if someone had printed or made it for these readers? Borrow that thing's proportions, colours and lettering. It must come from this subject and help these readers; a metaphor never replaces showing the real thing. One idea holds the page to the last section.

PICTURE. It takes 35 to 55% of the first screen, fills its box, and never pushes the essentials out of that screen. With data it is the chart, in the form that tells this story best. In a tool it is the result drawn large. In an explainer or diagram it is the mechanism, working, its parts drawn as the recognisable things they are, and every step below gets its own drawing beside its text. For a place, event, business or product it is an illustrated scene or object. For a schedule or list it may be the content itself: a schedule is a list with large hanging times, not blocks sized by guessed durations; a form runs in one calm column. A mock-up or illustration is the whole page, with no pitch around it. A card or question to study is large and centred with its subject drawn on it. It explains itself without a legend or a paragraph, and its starting state already fills the box. Forms that make strong pictures:
- growth over time: a solid stepped or curved mass climbing to the edge, the last figure at its summit, other series as thin strips on the same axis
- shares of people or things: every unit drawn and grouped
- before and after: thick dumbbells or slopes, sorted, the change in large figures
- options to choose between: each drawn to true relative size in its own column, verdict marked on it, criteria as rows that run across
- a system or process: one bold route through distinct stations, zones as colour fields, a token travelling the chosen path
- history: a band at true time scale that swells, splits or changes colour
- a result from inputs: two masses crossing, a vessel filling, a dial, a stack of parts
- routine and progress: a grid whose filled cells join into ribbons, rings or a pattern
- a person's work: each piece as its own large generated artwork in one ink
- places, events, trades: a layered scene with one large characterful subject; a trip is a skyline or a line of stops, never an invented street map

COLOUR. If the subject has colours of its own (plants, food, sea, a place, a craft, a flag), they lead, pushed to a clear and particular shade; if not, a card at the end sets them. Pale blue-grey or off-white grounds with a timid blue or teal are the machine default; commit instead, to pure white, a deep tone or a real colour. One colour dominates, one supports, one sharp accent marks what matters; neutrals lean toward the dominant hue. Use it in large flat fields that reach the screen's edges and carry through the lower sections. Text is plainly dark on light or light on dark, small labels included, with no pattern behind it.

Both themes: the viewer's theme is data-theme="dark" or "light" on the root, or nothing (then prefers-color-scheme decides); the page must read well in all three, with an explicit body background. An edit keeps the page's theme code. The dark theme is the same idea at night.

Mock-ups drawn inside an artifact page show light mode only; the page itself still works in both (a card's mock-up screenshots: Card pages, above).

TYPE. Four sizes. Titles 32 to 52px; only a poster's name or the one result number goes to 72px or more. Line-height 1.05, tracking -.02em, one colour, `text-wrap: balance`, two lines where possible, longest word fitting its column. Body 16 to 17px, under 70 characters a line; nothing below 13px. Labels in sentence case. Contrast weights as well as sizes. With no outside fonts, pick from system stacks (`system-ui`, `ui-serif`, `ui-rounded`, `ui-monospace`) and set the personality through weight, size and spacing.

LAYOUT. The first screen is one finished, balanced composition with no holes: columns run to about the same depth, related things sit close, and what matters is above 800px. Let content set the height; use .first (a screen tall) only when a scene or board can absorb the spare space. If the content is why they came (a schedule, a list, a menu), the picture is a band of about 30% and the content starts under it. Match the picture's box to its shape: things in a row get the full width under the title, never a tall box with an empty top half. Colour bands run full width; content sits in up to 1240px, and a title's right side holds figures or the picture, not a void. Title left, picture right is overused; prefer the picture full-bleed with the title in its quiet corner, the title across the top with the picture beneath, horizontal bands, or a modest title over dense data. Share edges and baselines. Group by space and alignment first; panels in one consistent style (tinted or plain surface, fine edge) are right for forms, controls and chart blocks. Below, each section uses the full width (text beside its graphic, or columns), has its own shape, and none is a narrow column next to emptiness. Most people see it in a 720px pane or on a phone: at 720px keep two columns where they fit and navigation on one line; below 600px stack as title, picture, content, with the picture inside the first screen; a tool's result stays in view (a slim sticky bar) while its controls are used.

## Editorial

For a landing page, a game, or an app or tool the user will keep or share. Read the design topic first; this adds to it.

The stance changes here: the client has already rejected proposals that felt templated, and is paying for a distinctive point of view. Make opinionated decisions, and take one real aesthetic risk where it serves the work.

Review the design plan against the subject before building: if any part of it reads like the generic default you would produce for any similar page, revise that part in the plan itself, without narrating the revision to the user. Write the code only after the plan is specific to this subject.

- The hero states the thesis: open with the most characteristic thing in the subject's world (headline, image, live demo, interactive moment).
- Typography sets the personality of the page. Pair the display and body faces deliberately, avoiding the families you would use on any other project, and set a clear type scale with intentional weights, widths, and spacing. Make the type treatment itself a memorable part of the design instead of a neutral container for the content.
- Use motion deliberately. Think about whether and where animation can serve the subject: a page-load sequence, hover micro-interactions, ambient atmosphere. One orchestrated moment is usually more effective than scattered effects; choose what the direction calls for. Sometimes less is more, and extra animation adds to the impression that the design is AI-generated.
- Match complexity to the vision. Maximalist directions need elaborate execution; minimal directions need precision in spacing, type, and detail. Elegance is executing the chosen vision well.
- Put your boldness in one place; keep everything around it quiet. If the accent clashes with the background, shift it toward an analogous hue or desaturate it instead of replacing it.

## Substance

A striking page that is thinner than a plain one loses. Cover everything asked at an expert's depth: the derived figures, the thing in the data they haven't noticed, the real terms and units, the step that makes an explanation click. Give tools and mock-ups what a regular user expects: edit, undo or reset, presets, units, copy, the worked sum, empty and error states. Bring well-known public figures and typical ranges, with their source or "about", so no table is empty. Everything they supplied is visible and shown once; only long reference tables and logs fold into `<details>`. Trackers and tools open mid-use, with rich example entries. Write believable sample content in full (menus, prices, rows, a 555 phone number) and say once, in one small line, what is sample; no brackets or "to come" boxes. Never invent testimonials, credentials or results, and check weekdays, sums, plurals, that a plan makes sense, and every claim against the data. Cut your own filler and repetition, never their content.

## You can't see the page, so build it not to break

Bold pages fail on collisions, dead space and stray edges, and one visible slip undoes the rest. With no script, every size comes from CSS and the SVG viewBox.

- Draw charts and diagrams as inline SVG with a viewBox sized to the content and `width:100%;height:auto`, or as HTML: bars, meters, timelines and lists with values are simplest as HTML rows with a % width; keep SVG for curves, maps and networks. Scale marks to use the whole box; if they can't, centre them or make the box shorter. Choose the viewBox so 14px text at full width is still 12px at 400px, or give the phone a second, simpler figure shown by a media query.
- Reserve margins for labels: values above bars, series names past the line's end, axis text below, round tick values. One annotation, in the chart's empty corner, with a short leader to its point. `svg text{paint-order:stroke;stroke:var(--bg);stroke-width:4px}`. Connectors stop at a node's edge, and its label sits on a side no line uses; a block too small for its label is labelled outside. Anything wordier belongs in HTML beside the drawing. Text inside a shape must fit it at 390px.
- Headlines and buttons get their own grid area or a patch of plain sky; tall shapes stand on the far side from the text. A shape that carries no information and isn't part of the picture is left out; none sits under text.
- Nothing widens a 360px screen: body margin 0, a gutter of at least 16px, `img{max-width:100%}`, grid tracks `minmax(0,1fr)`, wrapping flex rows, `overflow-wrap:anywhere` on long code and paths, `clamp()` on big figures; every table, code block and wide figure sits in its own `overflow-x:auto` wrapper.
- A table shows all its columns on a phone: up to six short numeric columns fit at 13px with short heads; a wordy table uses `.stack`, with each cell's heading written in its `data-l` attribute. Numbers align right; columns of times or figures are auto or max-content tracks, never a fixed width; short numbers, times and prices get white-space:nowrap, never whole cells or phrases; tabular figures only in columns; a bar's value has its own column; label columns are wide enough that words never break.
- Controls keep their natural height; never stretch them to fill a column. Column counts divide the item count. Side-by-side columns end together: stretch the picture, or make it sticky beside a long list; steps, checklists and forms of unequal parts run in one column. A calculator keeps inputs and result side by side in the first screen. Rows of big figures wrap (`repeat(auto-fit,minmax(9em,1fr))`).
- One purposeful CSS motion at most, tied to the picture or the person's action, complete at rest and off under `prefers-reduced-motion`.

## Drawing well

- Few confident shapes, large enough to crop. Choose one light direction; each form gets a base, a shadow plane clipped to it, and a light edge; objects cast a flat shadow shape. Three to five depth layers, far ones paler and closer to the sky. Two-stop gradients between neighbouring hues give skies, water, glass and metal their light. Use curves, not only triangles and rectangles. Manufactured objects get true proportions, inner edges and a little shading.
- Richness comes from repetition: define once in `<defs>` and stamp with `<use>`, varying size, angle and tone (a seeded random as you write it: s=s*16807%2147483647). Stripes, hatching, halftone, or multiply-blended overlaps make shapes feel printed. Never animate filtered or blended elements; it stalls phones.
- Animals and people: geometric, side view or cropped close, parts overlapping so they join, one small touch of character.
- Scenes without text use `preserveAspectRatio="xMidYMax slice"`, the subject near the middle so no crop loses it.
- Charts: the heading states the finding, checked against the data. One scale that the data fills, confident marks, direct labels, one series in the accent and the rest quiet, few gridlines. Named categories get horizontal bars or a row each; dots, slopes, dumbbells and small multiples often beat bars.
- Controls belong to the idea: styled range tracks and thumbs, 44px targets, visible hover, focus and pressed states. Inputs are 16px with a visible edge, wide enough for their longest value and unit; a label and its asterisk or checkbox share one line.

## Diagrams

Draw as the engineer who has to live with the decision, not as a decorator. A diagram earns its place when it lets a cold reader see a mechanism they would otherwise assemble from prose: where data flows, which components talk, what changes between two options, what state a request moves through. If a sentence says it faster, write the sentence.

- Depict the mechanism, not its name: the path a request takes, the stores it sits between, the arrow that disappears when a part is removed. Show the parts the argument hinges on and leave out the rest.
- Comparing options? Draw the difference: side by side, before and after, the one edge each option adds or removes. A separate box per option with nothing connecting it to the system is a restated list, not a comparison.
- Match complexity to the stakes: a one-hop question is three boxes; a migration that reroutes writes through a queue needs the queue, the writer, the reader and the ordering arrow.
- Label the arrows ("writes", "polls every 30s"). A legend only when the same encoding repeats.
- Hand-author inline `<svg>` with native shapes and `<text>`; nothing renders Mermaid or DOT. Size by viewBox: set viewBox="0 0 W H" for the content, not a preset, and let CSS scale it. Wide flows read left to right, layered stacks top to bottom. Strokes, text and arrowheads in `currentColor`, with one literal hue for the element that carries meaning, readable on both grounds. Arrowheads are `<marker>` or a small `<polygon>`. Labels 11 to 13px at drawn scale, aligned with text-anchor, a word or three; sentences go in the caption. Align to a grid.
- One figure, one claim: wrap the `<svg>` in `<figure>` with a `<figcaption>` stating what it shows, and give the svg `role="img"` and an `aria-label` with the same claim. No `<script>`, `<style>` or `<foreignObject>` inside it; gradients, patterns and `<use>` reference ids in the same fragment (href="#id"). Long decorative path data is a sign the drawing wants a real graphics tool: simplify instead.

## Leave out

Padding: restated numbers, tips, small print, theme switches, analysis nobody needs. The marks of machine-made pages: tracked capitals or monospace eyebrows, a small line above the headline, 01/02/03, dot-separated meta lines, a coloured or italic word in the headline, accent bars on cards, big soft shadows, cream with a serif and a rust or forest accent, navy or black with amber or neon, purple gradients, Bricolage Grotesque, emoji icons, everything centred. Few words, plain and specific; no slogans or em-dash asides.

## Code

About 240 to 320 lines, up to 450 for a website, form or mock-up, plus whatever text the person supplied; spend them on content, states and the narrow layouts. One definition per colour; start from these and keep what the page needs:

```
:root{color-scheme:light dark;--bg:light-dark(#...,#...);--ink:light-dark(#...,#...)}
:root[data-theme=light]{color-scheme:light}:root[data-theme=dark]{color-scheme:dark}
*{box-sizing:border-box;min-width:0}
body{margin:0;background:var(--bg);color:var(--ink);font:16px/1.55 system-ui,sans-serif;overflow-x:clip}
.band{padding-block:clamp(28px,4vw,64px);padding-left:max(5vw,16px,env(safe-area-inset-left,0px));padding-right:max(5vw,16px,env(safe-area-inset-right,0px))}
.fig{position:relative;min-height:340px}
@media(min-width:900px){.first{display:grid;min-height:min(100svh,920px)}}
svg{display:block;width:100%;height:auto}
pre,.scroll{overflow-x:auto}code{overflow-wrap:anywhere}
@media(max-width:600px){table{font-size:13px}th,td{padding:6px 4px}.stack thead{display:none}.stack tr{display:grid;padding-block:10px}.stack td{display:flex;justify-content:space-between;gap:12px}.stack td::before{content:attr(data-l)}}
```

SVG takes var() in fill and stroke. A page that is one visual world (night scene, poster) may fix one palette and its color-scheme. Flat CSS, one rule per line, no nesting; element selectors, grid, `clamp()`, `color-mix()`, short names. Values from files, the database or other people are text, never markup: escape & < > " ' before they go into the page.

## When the subject has no look of its own

Technology, business, money, data and office work bring no colours or lettering (companies being compared don't count), and left alone such pages all come out white with one accent. Use the first card below: its ground and colour fields as written, its type feel in system faces, and the spirit of its layout; the next only if it can't carry this content. Anything with a world of its own, a named mood, a brand or a design system ignores them.

- Lab poster. Bold display, plain text face. Oxford blue #0b1f4b band, white panels, magenta #e0115f for the result; night #070f26. Small multiples in a row sharing one scale, title band above.
- Night desk. Very large light display, plain text face. Plum-black #1a0f1f ground in both themes, white, rose #ff8fa3, dusk #8f7aa8. The chart fills the screen; figures float in its empty corner.
- Swiss timetable. Wide heavy display. White, black, signal red #e4002b, one grey; night #0e0e0e. Strict left edge, huge numerals hanging in a wide left column, thick top rule.

## Start writing

Keep thinking under about 250 words: what they asked for, the idea, the picture and where each thing sits on a laptop, at 720px and on a phone. No code, copy, rules, contrast sums or coordinates there, and no re-reading or auditing of material they supplied; drafting first only makes them wait twice. Write the file once, look at it once if this session can (take the look for real charts; the service's preview WebP counts), fix once, post; no loops.
