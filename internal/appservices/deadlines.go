package appservices

import "time"

const (
	// Read-only status never waits for asynchronous native shutdown.
	NativeStatusTimeout = 5 * time.Second
	// The bridge owns a 30-second completion bound plus process-start margin.
	NativeCommandTimeout = 35 * time.Second
	// A phone restart can unregister and register, query status four times,
	// and spend 30 seconds on owned-process shutdown and readiness.
	ControllerLifecycleTimeout = 2*NativeCommandTimeout + 4*NativeStatusTimeout + 30*time.Second
	ControllerCommandTimeout   = ControllerLifecycleTimeout + 5*time.Second

	// The Windows firewall step of `agent-remote enable`, `disable` and `configure`, which the controller adds to its own deadline
	// (firewallStep) because the person's answer is not part of the lifecycle's: a read of the rule before, the administrator prompt,
	// the elevated run and a read after it that has no deadline of the caller's. The app's limits for those commands are these,
	// added up (windows/AgentQueue.Core/Cli/QueueCommand.cs, whose numbers a Go test ties to them).
	FirewallReadTimeout     = time.Minute
	FirewallElevatedTimeout = 2 * time.Minute
	// FirewallPromptAllowance is how long the app lets the person take over the prompt before it ends the controller and says so. Go
	// itself waits for the answer for as long as Windows shows the prompt; this is the app's own limit, not a Windows number.
	FirewallPromptAllowance = 3 * time.Minute
	// What happens before the lifecycle's own deadline starts, for `configure`, `enable` and `disable`: the process starts; `configure`
	// hashes the password with bcrypt cost 14 (about 1.1 s measured on a fast desktop core, so 15 s allows a core more than ten times
	// slower); and the command waits for control.lock, at most 5 s (lock in internal/remote).
	RemoteStartAllowance = 5 * time.Second
	RemoteHashAllowance  = 15 * time.Second
	RemoteLockWait       = 5 * time.Second
	// RemoteChangeTimeout is the worst case of those three commands from the app's side: what comes before the lifecycle, the lifecycle,
	// the step's two reads, the prompt and the elevated run.
	RemoteChangeTimeout = RemoteStartAllowance + RemoteHashAllowance + RemoteLockWait + ControllerLifecycleTimeout + 2*FirewallReadTimeout + FirewallPromptAllowance + FirewallElevatedTimeout
	// RemoteCheckTimeout is `status --check-firewall`: one read of the rule, and a margin.
	RemoteCheckTimeout = FirewallReadTimeout + 15*time.Second
)
