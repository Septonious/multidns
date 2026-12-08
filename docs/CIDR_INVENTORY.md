# Owned-network DNS inventory

Use the CLI with `-checks NS` to inventory networks you administer. This mode accepts
individual IP endpoints and CIDR prefixes (IPv4 or IPv6). The existing range
iterator merges overlapping prefixes, and the admission preflight counts
unique addresses without expanding enormous IPv6 ranges. A scan supports up
to 1,048,576 distinct addresses, at most four concurrent workers, and the existing
shared 10-query-per-second pacing. A /24 contains 256 address positions; verify
your authorized scope before running the scan. Use a known NS probe zone
under your administration. This checks ordinary DNS NS and A responses,
not tunnel capacity or whether a resolver can relay the MultiDNS protocol.

E2E scans accept the same target syntax without the inventory endpoint cap.
Controlled fixture checks accept up to 100 explicit endpoints. The offline inventory counts arbitrary CIDR sizes and
overlaps without DNS requests. No changes to the transport or its pacing.
