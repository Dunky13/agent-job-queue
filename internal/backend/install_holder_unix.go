//go:build unix

package backend

import "path/filepath"

// samePath compares a process's executable with a recorded path; Unix paths are case sensitive.
func samePath(actual, recorded string) bool { return actual == recorded }

// installBundleChain is the macOS chain for an app bundle.
func installBundleChain(app string) installHolderChain {
	return installHolderChain{
		app:    filepath.Join(app, "Contents/MacOS/AgentQueue"),
		heavy:  filepath.Join(app, "Contents/MacOS/agent-heavy"),
		remote: filepath.Join(app, "Contents/MacOS/agent-remote"),
	}
}

// installAppOwnsHolder checks one lock holder against the macOS bundle's chain. helper is the file name of
// the holder's program: agent-heavy or agent-remote.
func installAppOwnsHolder(app, helper string, pid int) error {
	return installBundleChain(app).owns(helper, pid)
}

// installLinuxPackageBin is where the packages place agent-heavy and agent-remote (ADR 0016).
const installLinuxPackageBin = "/usr/bin"

// installLinuxBin is the directory the Linux chain names its files in. It is the package directory except in
// a test, which points it at a private one holding the programs it runs.
var installLinuxBin = installLinuxPackageBin

// installLinuxChain is the Linux chain: the helpers are the package's files, and the app is the executable the
// Linux app (WP9) records for itself. After an upgrade replaced the files the running processes' links read
// " (deleted)", which is accepted for these recorded paths alone.
func installLinuxChain(app string) installHolderChain {
	return installHolderChain{
		app:       app,
		heavy:     filepath.Join(installLinuxBin, "agent-heavy"),
		remote:    filepath.Join(installLinuxBin, "agent-remote"),
		deletedOK: true,
	}
}

// installLinuxAppExecutable is the Linux app's file in the packages (ADR 0016): the Rust crate in linux/ is named
// agent-queue, and a test keeps the two in step. Setup records it as the app of the chain.
const installLinuxAppExecutable = installLinuxPackageBin + "/agent-queue"

// installLinuxAppOwnsHolder checks one lock holder against the Linux chain for the app executable setup
// recorded, or the packaged one when none was. Go's `install` still runs on macOS only; the Linux setup work
// package (WP11) calls this where the macOS path calls installAppOwnsHolder.
func installLinuxAppOwnsHolder(app, helper string, pid int) error {
	if app == "" {
		app = filepath.Join(installLinuxBin, "agent-queue")
	}
	return installLinuxChain(app).owns(helper, pid)
}
