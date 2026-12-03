# Homepage redesign handoff

The public homepage in `site/` now uses prototype G (timeline first), which the owner chose from the eight in pull request 111.

## Result

- `site/index.html`, `site/style.css` and the new `site/home.js` hold the page. `site/download.js` is unchanged.
- The hero is a timeline with an "Everyone at once" or "Taking turns" switch. A take-a-number queue board follows. Both are illustrative and say so. The real scheduler is not involved.
- Kept from the old page and not in G: learned workloads, the Adaptive screenshot, when not to queue, the version note on the download button, and the docs, releases and license links.
- The `agents install` command now shows the required `--runner`. "Job slots" and "concurrency" became the glossary words.
- Fonts (Bagel Fat One and Bricolage Grotesque, SIL Open Font License 1.1) are served from `site/fonts`, because the site must not load from third parties.
- `site/404.html` uses the new style. The page has one light color scheme. The old dark theme is gone.
- Without JavaScript the two demos are hidden and the rest of the page works.

## Evidence

- `go test ./internal/site/ ./internal/pages/`, `npm run lint:web` and `npm run test:web` pass.
- Chromium, served locally: axe (WCAG A and AA plus best practice) finds nothing and there is no sideways scroll at 1440, 768, 390 and 320 px, and at 200% text at 1024, 390 and 320 px. No third-party requests. No animations run with reduced motion.
- A test `latest.json` switches the button to the DMG and adds the version. Pausing stops all movement.

## Limits

- Not tested in Safari or Firefox or with a screen reader.
- `og.png` still shows the menu-bar window, not the new design.
- GitHub Pages updates only with the next release delivery, see [Verified delivery through GitHub Pages](../pages-delivery.md).

## Next steps

1. Merge, then the next release delivery publishes the page.
2. Close pull request 111 without merging, or merge it to keep the prototypes as a record.
