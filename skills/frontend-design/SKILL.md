---
name: frontend-design
description: Design or reshape frontend interfaces around the user's task, with deliberate composition, clear content order, and screenshot review. Preserve an existing brand unless the user requests a new identity.
license: Complete terms in LICENSE.txt
model: inherit
connectors: []
---

# Frontend Design

**Modification notice:** This file was modified from the original Anthropic frontend-design skill.

Design the useful part first.
The interface must answer the reader's main question before it asks for more attention.
Visual character comes from the subject, content, and brand.
Decoration cannot replace a clear layout.

## Start with the reader's task

Inspect the current interface, real content, project rules, and existing design system.
Identify the reader, main question, and next useful action from the available context.
Ask only when a missing fact changes the design materially.
Do not ask the user to repeat choices they already made.

Choose the opening from the task:

- A comparison opens with comparable results and useful controls.
- A tool opens with the working input or output.
- An article opens with its title and useful text.
- A product page opens with the product and its value.
- A portfolio opens with the work.

Do not add a large hero merely because the surface is a website.
For a benchmark, show actual results in the first desktop and phone screens.
Keep dataset context close to the results.
Move long methods, audit records, and secondary downloads below the comparison or into clear disclosures.
Keep any limitation that changes the score's meaning visible beside that score.

## Plan the smallest complete design change

Before editing, state the content order and sketch the first screen.
Use real labels and representative content in the sketch.
Name the primary visual element and explain how it helps the reader.
Keep a compact plan for type, color, spacing, and responsive behavior.
Reuse existing tokens and components when their behavior fits.

Preserve the user's visual choices and the current brand unless the request changes them.
Do not replace established fonts or colors merely to make the page look different.
For a new identity, choose type and color from the subject and audience.
Avoid choosing a palette from the product category alone.

Review the plan before building.
Remove anything that delays the reader's task without adding useful context.
Do not force novelty into familiar controls or comparison structures.

## Build a clear visual hierarchy

Use alignment, type scale, spacing, and contrast to make the important content clear.
Give related data a shared grid.
Align comparable values and use tabular numerals for scores.
Use bars only when their lengths encode real values on a common scale.
Never draw fake progress, sample telemetry, or decorative loading shapes.

Keep incomplete, pending, historical, and synthetic results distinct.
Do not give an incomplete run a final rank.
Keep source data unchanged during a visual redesign unless the task also requires data changes.

Use cards when the content forms separate objects or actions.
Do not place every paragraph in a card.
Avoid nested cards, repeated icon tiles, unnecessary labels, and decorative dividers.
Use the product's existing icon family.
Use real images when they help the subject; omit images when the content already carries the page.

Choose a small type scale with clear differences between headings, values, and supporting text.
Keep body text readable and line lengths comfortable.
Use boldness in one useful place instead of making every section compete.
Keep motion brief and tied to a meaningful action or change.
Respect reduced motion and keep content visible without entrance animations.

## Write for use

Use plain verbs, sentence case, and specific labels.
Remove repeated explanations and introductory claims that the content already proves.
Let each label perform one job.
Explain a status once, then provide detail on demand.
Keep essential evidence limits visible without repeating the full method in every row.

## Review the rendered result

Inspect actual desktop and phone screenshots together after the full design change.
Do not judge the design from source code or token checks alone.
Check the reader's task before checking decoration:

- Does the first screen contain useful content?
- Can the reader find and compare the main values immediately?
- Do the layout and labels preserve the meaning of the data?
- Does the phone layout preserve the same priority?
- Do focus, keyboard controls, disclosures, and responsive states work?
- Does text meet contrast requirements without losing hierarchy?
- Does any element consume space without helping the task?

Collect visible defects in one review pass and fix them together.
Confirm the fixes in one final pass.
Do not claim visual approval from automated checks alone.
Report the actual change, tested behavior, and any remaining limit.
