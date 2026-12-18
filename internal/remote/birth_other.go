//go:build !linux

package remote

// platformBirth is the build-selected birth: ps's text where there is no /proc.
func (c *controller) platformBirth(pid int) (string, error) { return c.psBirth(pid) }
