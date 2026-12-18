//go:build !linux

package remote

func (c *controller) hostFirewallNotice(int) string { return "" }
