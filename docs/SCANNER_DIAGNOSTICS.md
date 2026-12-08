# Scanner diagnostics and v2 development checkpoint

Status: scanner development candidate; active network carrier remains v0.3.8. The new wire and physical-admission packages are experimental, not yet integrated with live client/server sessions.

## Field evidence (December 7)
15 UDP resolver endpoints, EDNS 1232, sequential tests with three passes required at each size and stop-on-first-failure. Short name: 14/15 passed 1024-byte TXT; one passed only 64 bytes. Long name: 13/15 passed 896-byte TXT, one passed only 512 and one only 64. Truncation on the larger response tiers is not equivalent to reachability failure. These were raw TXT character strings, not encoded transport payload. Do not equate this evidence to sustainable capacity or an authorization to exceed any operator limit. No real endpoints, probe token, or credentials retained here.

## Controlled diagnostic fixture
Use an explicitly authorized resolver list (at most 100 exact IP endpoints, no range expansion in detailed mode). At most four workers and paced diagnostics. Set the diagnostic zone to an operator-controlled test zone with known records:
- txt.<zone> TXT "multidns-probe-v1"
- *.fresh.<zone> TXT "multidns-probe-v1" (ensure wildcard matching is valid for test names)
- size-512, size-768, size-896, size-1024 TXT: one TXT RR each, split into strings <=255 bytes, deterministic repeating uppercase A through Z with the indicated total length.
- missing.<zone> must return NXDOMAIN, not a wildcard answer.
- NS probe zone should have ordinary NS records with resolvable A records.
- E2E uses the existing independently authenticated MultiDNS echo, not a test of arbitrary proxied application connectivity.

The DPI label is a long-name integrity observation only, not a means to identify or bypass a filtering system. RND tests a fresh name, not definitive evidence of upstream cache behavior. EDNS reports verified TXT bytes, not maximum UDP datagram size or safe transfer goodput. Results can be pass, fail or untested; a timeout alone does not establish a policy or permanent incompatibility. No fixture means fixture-dependent checks are untested. UDP/TCP badges indicate a validated DNS reply on that transport, not proof of tunnel functionality.

CLI options: --checks NS,TXT,RND,DPI,EDNS,NXD,E2E, --diagnostic-zone YOUR_ZONE, --workers 4. Android runs the authenticated E2E check and lists verified resolvers. The CLI retains the controlled fixture checks. An E2E-only scan accepts mixed IPs and CIDRs.

## Remaining v2 work
The authenticated packet envelope has a full 16-byte AEAD tag; 6-byte header. Session handshake, direction-specific key derivation, rekey, logical frames, stream reliability/multiplexing, actual DNS I/O, adaptive scheduling, backpressure, live integration and field qualification remain outstanding. The new admission gate enforces explicit global and per-path budgets and is not an adaptive multipath implementation. No performance gain asserted. Never deploy the standalone wire component without complete negotiated key lifecycle and security review.
