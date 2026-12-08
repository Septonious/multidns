# Owned-network DNS inventory

Select **NS only** to inventory networks you administer. This mode accepts
individual IP endpoints and CIDR prefixes (IPv4 or IPv6). The existing range
iterator merges overlapping prefixes, and the admission preflight counts
unique addresses without expanding enormous IPv6 ranges. A scan supports up
to 8192 distinct addresses, at most four concurrent workers, and the existing
shared 10-query-per-second pacing. A /24 contains 256 address positions; verify
your authorized scope before running the scan. Use a known NS probe zone
under your administration. This checks ordinary DNS NS and A responses,
not tunnel capacity or whether a resolver can relay the MultiDNS protocol.

Detailed capability/E2E checks still require up to 100 explicit unique
authorized endpoints. The offline inventory counts arbitrary CIDR sizes and
overlaps without DNS requests. No changes to the transport or its pacing.
