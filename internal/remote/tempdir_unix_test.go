//go:build unix

package remote

// shortTemporaryRoot keeps socket paths under the platform limit.
const shortTemporaryRoot = "/tmp"
