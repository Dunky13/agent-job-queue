//go:build unix

package backend

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
)

// A Finder copy can take over an existing managed location without deleting or
// moving either app. Relocation uses the fully drained lifecycle: outstanding
// callers and workers keep their original executable until they finish.
type managedRelocation struct {
	previous  appservices.Installation
	old, next managedBundleIdentity
}

func (install *installer) planManagedRelocation(ctx context.Context, previous *appservices.Installation) (*managedRelocation, error) {
	if install.unregisterServices {
		return nil, errors.New("Open the new Agent Queue app from Applications to continue setup at its new location")
	}
	if err := appservices.ValidateApp(install.home, previous.App); err != nil {
		return nil, err
	}
	old := *install
	old.app = previous.App
	// A retained publication must be completed by its exact candidate first.
	if err := old.managedBackupAccess(); err != nil {
		return nil, err
	}
	if err := old.managedVerify(ctx, previous.App); err != nil {
		return nil, err
	}
	source, err := managedCaptureBundle(previous.App)
	if err != nil {
		return nil, err
	}
	completed, err := installReadInfo(filepath.Join(install.root, "build-info.json"))
	if err != nil || !source.Build.Equal(completed) {
		return nil, errors.New("The recorded app differs from the completed installation; finish its exact pending setup before changing locations")
	}
	target, err := managedCaptureBundle(install.app)
	if err != nil {
		return nil, err
	}
	if !target.Build.Equal(install.identity) {
		return nil, errors.New("The new app changed from the selected installation build")
	}
	return &managedRelocation{previous: *previous, old: source, next: target}, nil
}

func (install *installer) requireManagedRelocation(ctx context.Context, relocation *managedRelocation) error {
	if relocation == nil {
		return nil
	}
	previous, err := appservices.Load(install.home)
	if err != nil {
		return err
	}
	if previous == nil || *previous != relocation.previous {
		return errors.New("The recorded application changed during relocation; no further service was changed")
	}
	for app, expected := range map[string]managedBundleIdentity{previous.App: relocation.old, install.app: relocation.next} {
		if err := managedRequireBundle(app, expected); err != nil {
			return err
		}
		if err := install.managedVerify(ctx, app); err != nil {
			return err
		}
	}
	return nil
}

func (p *managedPlan) serviceApp(target string) string {
	if p.relocation != nil {
		return p.relocation.previous.App
	}
	return target
}
