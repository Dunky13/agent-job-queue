# Resource controller stalled on a full learning registry

## Result

- `NewProfileStore` creates `runs_family`, `envelopes_family` and `learning_retained_family` on every writable open, so existing databases get them at the next controller start. No table, row or API shape changes.
- The eviction query is unchanged and now lives in `profileEvictionQuery`, so the test explains the query the product runs.

## Cause

With 8192 registered families, registering a new one first evicts the oldest family without history. The three `NOT EXISTS` checks filter on `family` alone, but no index on those tables starts with `family`, so each check scanned a whole index for each member. The controller held its write transaction meanwhile, published no status, and scheduling fell back to the fixed limit ("Resource controller is unavailable").

## Evidence

- Copy of an affected database (8192 members, 4096 runs, 2048 envelopes, 8192 retained): one eviction took 31.4 s on a loaded Mac, and 0.05 s with the indexes. Creating them took 0.19 s.
- The affected installation (build 643) had published no status for 26 minutes. After the indexes were added to its database and the controller restarted, it reported "Resource predictions are ready" within 10 s. The backlog may also have ended before that restart, so the timing on the copy is the evidence for the speedup.
- `TestProfileOpenIndexesEvictionInAnExistingDatabase` drops the indexes, reopens the store and checks the query plan. It fails without the schema change.

## Remaining work

- None required for the stall. The review measured two older costs on the same path, left alone here:
  - `profileGroupSimilar` reloads the whole group for each new family. With all 8192 families in one group, a batch of 128 held the write transaction for about 6 s.
  - When almost every family has history, new families evict each other and the work repeats on every collection (about 0.2 s for 20 families).
- A controller that is inside a long history write does not react to SIGTERM; the supervisor's forced stop covers that.
