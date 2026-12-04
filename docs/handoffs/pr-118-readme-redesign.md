# PR 118: README redesign

## Result

The README leads with an animated SVG banner in the homepage palette, Download and guide buttons, a short pitch, the Mac queue screenshot and the four everyday tasks (install, connect agents, queue heavy commands, manage jobs), then links to guides. It chose prototype B of five, without the phone dashboard, which is being reworked.

Reference sections moved verbatim into [install](../install.md), [agents](../agents.md), [usage](../usage.md), [drain](../drain.md), [phone access](../phone-access.md) and [operations](../operations.md); CI and branch protection moved into [CONTRIBUTING](../../CONTRIBUTING.md). Phone access is linked from operations, not from the README.

## How the styling works

GitHub strips `<style>`, `style=`, `class` and inline `<svg>` from README HTML but keeps `align`, `width`, `height`, `valign` and `<picture>`. All styling therefore lives in `docs/images/readme/*.svg`, loaded as images. Images get no scripts, external fetches or clickable links, so the banner embeds Bagel Fat One and the app icon as data URIs and the buttons are separate SVGs wrapped in links. The banner header uses `foreignObject` (HTML and CSS inside SVG); the timeline uses plain SVG revealed by one CSS animation, with the full timeline drawn faintly underneath so still frames and reduced motion read. Regenerate with `python3 scripts/generate-readme-art.py`.

## Evidence

- github.com in Chromium renders the banner, font, icon and animation in light and dark themes.
- A paragraph check of the old README against the new README, docs and CONTRIBUTING finds every block except the intended rewrites.
- Every relative link and anchor in changed Markdown resolves; `check-source` passed.
- Independent Standards and Spec reviews found no blocking issues.

## Remaining

1. Safari and the GitHub mobile app rendering of the `foreignObject` header are unverified. If either drops the title or icon, replace that block in `hero()` with plain `<text>` and `<image>` elements.
2. On phone widths the timeline labels are small. A `<picture>` with a `media="(max-width: 600px)"` source pointing at a taller mobile banner would help; GitHub keeps the attribute, but the GitHub app's behaviour is unverified.
3. When the phone dashboard rework lands, decide whether the README should show it again and link [phone access](../phone-access.md) from the Guides list.
