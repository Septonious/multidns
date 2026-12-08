# RC7 — managed DNS inventory and scanner lifecycle

Ordinary NS/A health checks support IPv4/IPv6 CIDRs and explicit endpoints on networks the operator administers. Select NS only. Offline inventory counts overlapping addresses exactly without materializing every address. Live managed NS inventory is bounded to 1,048,576 distinct address/port targets per job; four workers and the existing shared 100 ms request interval remain. Large live jobs can take a long time. Detailed checks including E2E retain the 100-unique-explicit-endpoint bound. No higher live probe rate or unrestricted scanning is enabled.

RC7 validates resume offsets, serializes callbacks, checks cancellation during enumeration, distinguishes ordinary DNS replies from tunnel verification and restores counters from persisted rows on resume. The displayed result preview excludes rows without RTT; exports remain independently filtered.

The transport wire format and traffic budgets are unchanged. RC7 does not include a new ITOM carrier or a verified upload improvement. The RC6 field test established a substantial unsent queue under the current capacity limits, so the 1.5 Mbps upload objective remains unresolved. This is a scanner correctness and persistence revision, not a bulk performance release.
