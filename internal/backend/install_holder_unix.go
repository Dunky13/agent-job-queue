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

// installLinuxChain is the Linux chain: the helpers are the package's files, and the app is the executable the
// Linux app (WP9) records for itself. After an upgrade replaced the files the running processes' links read
// " (deleted)", which is accepted for these recorded paths alone.
func installLinuxChain(app string) installHolderChain {
	return installHolderChain{
		app:       app,
		heavy:     filepath.Join(installLinuxPackageBin, "agent-heavy"),
		remote:    filepath.Join(installLinuxPackageBin, "agent-remote"),
		deletedOK: true,
	}
}
