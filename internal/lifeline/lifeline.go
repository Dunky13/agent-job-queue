// Package lifeline ties a helper process to the menu bar app that supervises it.
//
// The app starts each helper in its own session, so a crash or force quit would
// otherwise leave it running. The app passes the read end of a pipe as file
// descriptor 3 and names it in AGENT_QUEUE_LIFELINE=3, and keeps the write end.
// When the app dies the kernel closes the write end, the helper reads EOF and
// terminates itself through its ordinary SIGTERM shutdown path.
package lifeline

// Env names the descriptor the app inherited to the helper. Only the exact
// value "3" is honored.
const Env = "AGENT_QUEUE_LIFELINE"
