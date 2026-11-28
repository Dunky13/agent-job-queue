# Homepage prototypes handoff

Five throwaway homepage explorations, so a direction can be chosen before the live homepage in `site/` changes.

## Result

- `prototypes/homepage/index.html` links the five variants. Each is one self-contained HTML file that reuses the screenshots in `site/img` by relative path.
- **A, Take a number:** a deli-counter ticket dispenser in a warm light theme. The visitor takes a ticket and watches counters serve it under a parallel limit of 1 to 4.
- **B, Departures:** a split-flap departure board in matte dark. A Fixed, Learn or Adaptive control changes the board's status column.
- **C, Editorial:** a long-read essay in a light serif. One live figure compares heavy jobs with and without the queue.
- **D, Control panel:** a lab instrument in enamel. It has a host-load dial, a parallel limit knob, an agents fader, a mode lever and a paper-tape event log.
- **E, The Bouncer (whacky):** "Club Localhost", a risograph poster where a bouncer holds heavy jobs behind a velvet rope. Start now is a VIP pass.
- `prototypes/` sits outside `site/`, which is the only directory Pages publishes, so none of this goes live.

## Evidence

- All ten loads (five pages at 1440 and 390 px wide) had no console errors, no broken images and no horizontal scroll.
- Hero, full-page and mobile screenshots were reviewed by eye. Contrast and keyboard paths were not tool-audited.

## Limits

- The simulations use illustrative job names and numbers, and say so on the page. Their admission rules are toys, not the real scheduler.
- Google Fonts need network access. Each page has a fallback stack.

## Next steps

1. Pick a direction, or parts of several.
2. Port it into `site/index.html` and `site/style.css`, keeping `download.js` and the existing metadata.
3. Delete `prototypes/homepage/` once the chosen direction ships.
