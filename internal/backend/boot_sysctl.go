//go:build unix && !linux

package backend

func bootIdentityText() (string, error) {
	return identityCommand("/usr/sbin/sysctl", "-n", "kern.bootsessionuuid")
}
