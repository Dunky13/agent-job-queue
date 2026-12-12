// Package fixtures holds the Go-generated API fixtures that the Swift, dashboard
// and browser tests read, so the dashboard preview can serve the same JSON.
package fixtures

import "embed"

//go:embed *.json
var Files embed.FS
