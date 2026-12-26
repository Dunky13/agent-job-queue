//go:build windows

package backend

// fixtureListsProcesses is false on Windows: a group is a Job Object read
// directly, so there is no process table to share.
const fixtureListsProcesses = false
