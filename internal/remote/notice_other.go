//go:build !linux

package remote

func (c *controller) hostFirewallNotice(*Settings) string { return "" }
