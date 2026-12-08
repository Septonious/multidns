# RC9: administrative resolver policy audit

The operator-provided CIDR inventory is not embedded in source or used for automatic network probes. Use the existing host-management inventory to identify deployed DNS instances, review their effective configuration, and import controlled observations for remediation. A prefix is a scope filter, not evidence that an address is a managed resolver.

The Linux scanner supports an offline audit:
```sh
multidns-scanner-linux-amd64 -audit-scope managed-cidrs.txt -audit-evidence evidence.jsonl > remediation.jsonl
```
The scope file contains whitespace-separated CIDRs. Evidence is one JSON object per IP, from operator-reviewed host policy and controlled ordinary DNS checks. Example (documentation-only addresses):
```json
{"asset_id":"resolver-01","endpoint":"192.0.2.10","recursion_policy":"restricted","policy_reviewed":true,"fixture_validated":true,"outside_acl":true,"allowed_client":"known_answer","external_udp":"refused","external_tcp":"refused"}
```
Observation values: known_answer, refused, timeout, other, not_tested. Policy values: restricted, disabled, public, unknown. Use a known-answer record outside the resolver's authoritative zones, validate the fixture independently, and record observations only from the actual allowed/outside-ACL sources. An RA flag or an arbitrary answer alone is insufficient. Report verified restriction only when policy and relevant controlled observations agree. A timeout is inconclusive. The audit does not authenticate evidence, verify source authorization, or prove that every possible client is denied; the administrator must supply accurate records. Unknown/duplicate/out-of-scope records are rejected; output before an input error is partial and must not be used as a complete report.

For BIND, review effective views, allow-recursion, allow-query-cache, and listener/source ACLs. Use recursion no for authoritative-only services. For Unbound, review effective access-control entries, including IPv6 and more-specific rules. Validate configuration before reload and check legitimate clients afterward. Do not blanket-disable recursion on intentionally public services without an approved service policy.
References: https://bind9.readthedocs.io/en/latest/reference.html and https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html .

RC9 adds no E2E range discovery, changes no detailed-probe caps, and performs no additional network traffic in offline audit mode. Existing NS inventory and transport settings remain unchanged. No throughput improvement is claimed; the 1.5 Mbps upload requirement remains unresolved. The Android app version is aligned with Linux but offline evidence import is CLI-only.
