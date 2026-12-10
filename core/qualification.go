package core

// resolverSettings returns the effective per-resolver settings for addr: a
// background-qualified entry when one has been published, otherwise the static
// profile value. Reads are lock-free -- the overlay map is immutable once
// stored (copy-on-write), so no reader ever observes a half-written map. Until
// qualification publishes anything the overlay is nil and this is exactly
// c.Profile.ResolverSettings[addr], so routing a reader through here is a no-op
// until the first learned value lands.
func (c *Client) resolverSettings(addr string) ResolverSettings {
	if m := c.qualified.Load(); m != nil {
		if s, ok := (*m)[addr]; ok {
			return s
		}
	}
	return c.Profile.ResolverSettings[addr]
}
