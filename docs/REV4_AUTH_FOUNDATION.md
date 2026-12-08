# Rev4 authentication foundation — stage 1

Imported the donor identity, handshake and envelope primitives, including their tests, without enabling them in the historical DNS runtime. Donor: 6a2f379a8d656d54ef6e3951102d2b3132b83561. Historical control remains 1ee0ff4414529847d19643b51d68b879c37582a6. No protocol selection, admission, pacing, traffic-budget, profile, or production server changes at this stage.

The donor primitives still use Rev3 derivation labels. They are NOT a Rev4 wire protocol; a separate revision-specific transcript/key domain and integrated ownership/lifetime tests are required before enabling them. There is deliberately no silent fallback. The build workflow and artifacts at this stage are preparation/controls, not RC10.
