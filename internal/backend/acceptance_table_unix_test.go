//go:build !windows

package backend

// fixtureListsProcesses is true where the platform's resource backend reads a
// process table the sampler can share between groups.
const fixtureListsProcesses = true

// Listing is the platform's real process table, counted.
func (b *admissionFixtureBackend) Listing() (func(pgid int) []Object, error) {
	b.mu.Lock()
	b.listings++
	b.mu.Unlock()
	return resourceProcessTable()
}
