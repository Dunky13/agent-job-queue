# Moving several waiting jobs at once

## Result

- **CLI and daemon:** `agent-heavy next|last JOB_ID...` accepts several IDs. The daemon operations `next` and `last` take `ids` for that; one ID is sent as before. `queueorder.PlanEnds` plans the block, each lane is planned on its own, and all priority changes are one transaction. If any job no longer waits, nothing moves.
- **Order:** the moved jobs keep the order they already had, whatever order the IDs are given in.
- **Older daemon:** it refuses `ids` without moving anything, and the CLI adds the hint to update and restart the queue.
- **Mac app:** waiting rows have a checkbox while more than one job waits. A bar below the lists offers **Move to top**, **Move to end** and **Clear**. It is one command and one refresh for any number of jobs. The selection stays when the move fails, and a job that starts leaves it.

## Not included

- The Windows app, the phone dashboard and the menu bar panel have no selection. The CLI is there for the app to call; the phone API would need a new route. The Linux app has it since [wp10-linux-bulk-move](wp10-linux-bulk-move.md).
- A single **Run next** takes as long as before: a command, then a status read.
