# Handoff: remove Graphify

Graphify is no longer used for this repository. Use `rg` and focused source reads.

Two read-only questions about this code were answered three times with a fresh graph
and three times without one. With the graph, agents used about 6% more input tokens
and cost about 11% more. The sample is small, but it gives no reason to keep the tool.

`graphify-out/README.md` is removed. `.gitignore` still ignores `graphify-out/`, so
graphs left in existing checkouts stay untracked and can be deleted.
