// Package wintest runs Windows test code as a standard user. The hosted runners are elevated, so a primitive that
// only works for an administrator would pass CI and then fail for the people who use the queue. Its code is
// Windows-only, so other platforms see an empty package, and only tests import it.
package wintest
