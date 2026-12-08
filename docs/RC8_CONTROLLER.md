# RC8 feedback correctness

RC6 field observations: 0.30 Mbps upload, 2.20 Mbps download, 49/77/76 ms idle/download/upload RTT. At capture 259,883 of 262,144 pending upload bytes were unsent; no expired ranges or credit-blocked streams. These are point-in-time measurements, not phase-aligned sink goodput.

RC8 prevents repeated global reductions based on the same correlated set of adverse samples. Old evidence still holds growth during the existing correlation window. Fresh correlated evidence is required for another reduction. A fresh below-target RTT sample cannot cause another path delay cut solely because the previous smoothed estimate remains high; it cannot increase the path rate while that estimate is elevated. Loss and active cooldown handling, the hard gate, byte reservations, request ceilings, thresholds, race mode, and pacing intervals are unchanged.

Fake-clock tests establish that old evidence cannot trigger a second reduction or premature growth, and that fresh correlated delay still reduces admission. These tests are correctness checks, not evidence of faster field throughput.

The configured 500 physical transactions/s and 124 envelope payload bytes imply an ideal upper bound of 0.496 Mbps before stream framing and other overhead. A 1.5 Mbps upload guarantee cannot be obtained under that configuration. For ITOM bulk transfer, the recommended architecture uses an independently authorized conventional TLS connection to the application-owned endpoint, with application-layer receipts and bounded queues; ordinary DNS remains resolution/health infrastructure. No new bulk carrier is implemented in this revision. Do not treat reduced feedback double-counting as proof of capacity or permission to exceed an operator's traffic budget.
