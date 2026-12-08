# RC6: stream failure isolation and diagnostic correctness

RC5 field logs showed two sessions, 24 remaining streams, 62 aggregate destination errors, and 2,097,459 server-side bytes retired without cumulative ACK. They do not prove a destination outage or a session leak. RC5 counted both copy workers' errors after a single stream termination.

RC6 classifies the initiating TCP bridge failure once, distinguishes destination I/O errors, dial errors, stream errors and cancellations, and joins both workers. Stream-local semantic errors (invalid acknowledgement, credit or FIN) reset only that stream. Structurally invalid packets still fail parsing before applying frames. The server logs protocol stream resets separately. Loopback and in-memory regression tests exercise these cases.

Scanner validation canonicalizes duplicates before enforcing the 100-unique-endpoint limit. The live four-worker limit and pacing remain unchanged; offline inventory accepts larger lists. No range expansion or additional network probes are enabled. All rate, byte, congestion and physical admission ceilings remain unchanged. No throughput improvement is claimed from these correctness fixes. Use independently authorized infrastructure for performance qualification. No ITOM integration or new bulk carrier is included.
