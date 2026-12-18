//go:build !linux

package remote

import "errors"

func procBirth(int) (string, error) { return "", errors.New("Could not establish process identity") }
