package core

// poolConcurrencyBudget sizes the aggregate from configured per-resolver
// worker counts. Runtime admission can reduce concurrency as paths change.
func poolConcurrencyBudget(p Profile) (dataSum, readSum int) {
	for _, addr := range p.ResolverPool() {
		s := p.ResolverSettings[addr]
		tx, rx := 64, 48
		if s.TXWorkers > 0 {
			tx = max(2, s.TXWorkers)
		}
		if s.RXWorkers > 0 {
			rx = max(2, s.RXWorkers)
		}
		dataSum += tx
		readSum += rx
	}
	return dataSum, readSum
}

// transmitLimitLocked bounds concurrent upload exchanges across the whole pool,
// mirroring receiveLimitLocked for reads. Upload concurrency may grow with pool
// capacity (cap(dataSlots)), while writeGuard cuts it on sustained aggregate
// upload ACK-RTT excess -- a shared-upstream bottleneck that the independent
// per-path controllers cannot individually observe. Until the guard has made an
// adjustment (limit == 0) the full hard budget is allowed; the guard only ever
// reduces from there and recovers gradually, so it cannot by itself flood.
// Fields are owned by Client.adaptiveMu.
func (c *Client) transmitLimitLocked() int {
	hard := cap(c.dataSlots)
	if c.Profile.ProtocolVersion != 4 || !c.Profile.Adaptive || c.writeGuard.limit == 0 {
		return hard
	}
	return min(hard, c.writeGuard.limit)
}
