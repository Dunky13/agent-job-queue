package backend

import (
	"errors"
	"os"
)

func bootIdentityText() (string, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", errors.New("Cannot establish process identity; shared slot retained")
	}
	return string(raw), nil
}
