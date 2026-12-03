# Homepage redesign handoff

The public homepage in `site/` now uses prototype G (timeline first), which the owner chose from the eight in pull request 111.

## Result

- `site/index.html`, `site/style.css` and the new `site/home.js` hold the page. `site/download.js` now also gives the header and bottom Download buttons the DMG link (`data-dmg`).
- The hero is a timeline with an "Everyone at once" or "Taking turns" switch. A take-a-number queue board follows. Both are illustrative and say so. The real scheduler is not involved.
- Kept from the old page and not in G: learned workloads, the Adaptive screenshot, when not to queue, the version note (now in the download card, so the hero stays as in G), the `#features`, `#cli` and `#main` anchors, and the docs, releases and license links.
- The `agents install` command now shows the required `--runner`. The prefix is shown as `agent-heavy --`, because the CLI rejects `agent-heavy npm ...`. "Job slots" and "concurrency" are gone from the page.
- Fonts (Bagel Fat One and Bricolage Grotesque, SIL Open Font License 1.1) are served from `site/fonts`, because the site must not load from third parties.
- `site/404.html` uses the new style. The page has one light color scheme. The old dark theme is gone.
- The demos, the mode pictures and the "Take a number" link start hidden and `site/home.js` shows them. Without JavaScript, or when that script hangs, fails to load or fails while starting, they stay hidden and the rest of the page works, including links to a section. When it is slow they appear late and the page gets longer; a reader on a linked section keeps their place.

## Evidence

- `go test ./internal/site/ ./internal/pages/`, `npm run lint:web` and `npm run test:web` pass. New: tests of the timeline schedule (`internal/site/home.test.mjs`) and of the files `style.css` names.
- Chromium, served locally: axe (WCAG A and AA plus best practice) finds nothing and there is no sideways scroll at 1440, 768, 390 and 320 px, and at 200% text at 1024, 390 and 320 px. No text is cut off in the poster, board, modes or download card at 200% text from 320 to 1440 px. No third-party requests. No animations run with reduced motion.
- A test `latest.json` switches the button to the DMG and adds the version. Pausing stops all movement.

## Limits

- The code that shows the demos has browser checks but no automated test.
- At 320 px with 200% text a few long words break across two lines.
- Not tested in Safari or Firefox or with a screen reader.
- `og.png` still shows the menu-bar window, not the new design.
- GitHub Pages updates only with the next release delivery, see [Verified delivery through GitHub Pages](../pages-delivery.md).

## Next steps

1. Merge, then the next release delivery publishes the page.
2. Close pull request 111 without merging, or merge it to keep the prototypes as a record.
