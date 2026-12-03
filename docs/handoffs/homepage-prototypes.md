# Homepage prototypes handoff

Eight throwaway homepage explorations in two rounds, so a direction can be chosen before the live homepage in `site/` changes.

## Result

- `prototypes/homepage/index.html` links all variants. Each is one self-contained HTML file that reuses the screenshots in `site/img` by relative path.
- **A, Take a number:** a deli-counter ticket dispenser in a warm light theme. The visitor takes a ticket and watches counters serve it under a parallel limit of 1 to 4.
- **B, Departures:** a split-flap departure board in matte dark. A Fixed, Learn or Adaptive control changes the board's status column.
- **C, Editorial:** a long-read essay in a light serif. One live figure compares heavy jobs with and without the queue.
- **D, Control panel:** a lab instrument in enamel. It has a host-load dial, a parallel limit knob, an agents fader, a mode lever and a paper-tape event log.
- **E, The Bouncer (whacky):** "Club Localhost", a risograph poster where a bouncer holds heavy jobs behind a velvet rope. Start now is a VIP pass.
- **Round 1 feedback:** the owner likes A's queue visual, C's timeline and E's style. The page styles of A and C, all of B, and E's bouncer are out. D was neutral.
- **F, Queue first:** E's style. The live queue is the hero, from thinking agents to line, counters and done. The timeline follows.
- **G, Timeline first:** E's style. The timeline is the hero with an "Everyone at once" or "Taking turns" switch. The queue board follows.
- **H, Live link:** E's style. One simulation drives the queue board and a live timeline side by side, with a queue on or off switch.
- `prototypes/` sits outside `site/`, which is the only directory Pages publishes, so none of this goes live.

## Evidence

- All pages load at 1440 and 390 px wide with no console errors, broken images or horizontal scroll.
- An axe audit (WCAG A and AA rules) at both widths finds nothing on A to H. It can flag F's tickets when it samples them mid-fade.
- A's header Download button had 2.74:1 contrast through round 1. It is fixed in round 2. C's red band followed the parallel limit and is now a fixed illustrative line.
- For F, G and H, pausing gave two identical frames three seconds apart and no running animations, and reduced motion left no running animations.
- Independent Standards and Spec reviews ran on round 2, then one re-review. The leftovers from that re-review were fixed and tested, but not reviewed again.
- **Modern web guidance:** F, G and H were checked against Google's Modern Web Guidance. A to E were not. Covered: motion is opt in, text can grow to 200% without sideways scroll at 390 px, no primary content is hidden on phones, and controls have names, states and focus rings in high contrast modes.
- Not followed on purpose in F, G and H: one-of-two switches are buttons instead of radio inputs, charts have text summaries instead of data tables, there is no dark mode, and H's waiting tails still animate their width. With web fonts blocked, text still shifts (about 60 px lower down on G). `font-size-adjust` was tried and made the fit worse, so sized stand-in fonts are used.
- Large text on a phone hides G's in-chart "Overloaded" label, because it would cover the graph. The legend names the line.
- No screen-reader, Safari or Firefox pass was done. H still animates the width of its waiting tails. Round 1 full-page screenshots were viewed for D and E only.

## Limits

- The simulations use illustrative job names and numbers, and each page says so. Their admission rules are toys, not the real scheduler.
- Google Fonts need network access. Each page has a fallback stack.

## Found along the way

- `site/index.html` tells people to run `agent-heavy agents install`. The command needs `--runner codex` or `--runner claude` (see README) and fails without it. The prototypes are corrected; the live page is not.

## Next steps

1. Pick a direction, or parts of several.
2. Port it into `site/index.html` and `site/style.css`, keeping `download.js` and the existing metadata.
3. Delete `prototypes/homepage/` once the chosen direction ships.
