# MultiDNS 4.2.4-rc6

RC6 is a field candidate. It preserves the Rev4.2 wire format, authentication,
replay checks and separate 15 Mbps payload ceilings. An authenticated DNS
session provides no payload confidentiality. Use end-to-end TLS for private
data. ITOM integration and production signing are separate release steps.

## RC5 observations

Each row spans the first and last samples with at least three simultaneous
uploads in one export. The rate is the difference in acknowledged session
payload divided by elapsed time. Write timeout percentages use the summed
changes in write timeouts and write requests over the same interval.
The estimates include other apps that used the VPN. The four traces do not
contain Speedtest's stop event or an independent measure of carrier capacity.

| Network | Active group layout at export | Interval in session seconds | Upload Mbps | Write timeouts |
| --- | --- | --- | ---: | ---: |
| Cellular | 38 singles | 43.96–59.96 | 5.72 | 1.70% |
| Cellular | 19 pairs | 47.10–67.10 | 5.88 | 1.48% |
| Wi-Fi | 17 pairs | 45.01–81.01 | 10.95 | 0.38% |
| Wi-Fi | 38 singles | 44.09–78.09 | 10.07 | 0.69% |

The Wi-Fi pairs export still had an active upload and contained 34 grouped
endpoints among 38 tracked. The other Wi-Fi trace went from 44.87 MB
acknowledged at 78.1 seconds to 47.57 MB at 82.1 seconds. Active uploads
fell from three to zero. The remaining samples through 100.8 seconds
showed no further bulk upload. This rules out a display-only explanation
for the entire tail. It cannot locate all those bytes in one queue.

The cellular captures had similar throughput and higher write timeout
fractions than Wi-Fi. Pairing alone did not close the gap. These four runs
cannot establish that any specific network component imposed a rate limit.

## Changes and accounting

- The Android bridge requests a bounded send buffer before connecting to the
  in-process proxy. The proxy now sets its receive bound before returning
  SOCKS success. TCP flow control propagates back to the sender. Normal EOF
  drains accepted data. Cancellation clears outstanding proxy accounting.
  The kernel may adjust or decline a buffer request.
- The dashboard uses elapsed time between distinct engine samples. Its
  decimal MB totals cover the entire tunnel session. Received payload counts
  bytes read from the tunnel. Acknowledged payload counts contiguous writes
  accepted by the peer. Neither counts raw DNS overhead or retries. Remote
  application delivery requires a separate application-level acknowledgment.
  Different upload and download durations can produce very different totals.
- `proxy_upload_pending_bytes` covers bytes already read into the pipelined
  proxy upload until ordered acknowledgment or teardown. It excludes other
  applications, native and kernel queues, direct routes and built-in speed
  tests. These pending bytes are excluded from acknowledged totals.
- Each path uses measured baseline and variation to set its delay allowance.
  Conservative bounds derived from the absolute RTT guard keep outliers
  from indefinitely raising the threshold. `tx_delay_target_ms` in detailed
  diagnostics reports this allowance. The mobile profile no longer applies
  a fixed added delay, bearer multiplier or manual worker settings.
- Android keeps group membership and routing. The old protocol selector,
  V1 XOR option, parameter discovery calls, scheduling selector and numeric
  tuning fields are retired. Saved V1 profiles require replacement credentials.
  The server drops the legacy mode flag. The mandatory Rev4.2 framing remains
  unchanged for interoperability. Historical test fixtures remain in source.

## Before ITOM integration

Run independent upload and download tests and a download followed immediately
by upload on the same handset and server. Compare RC5 and RC6 with the same
network, groups and test durations. Record the session time at application
completion, then continue sampling the queue and acknowledged bytes for 20
seconds. Check delivery at the receiver. A test ending abruptly must not
leave a growing pending counter after all proxy streams close.

Use repeated paired trials to check sustained 10 Mbps in each direction,
the independent 15 Mbps ceilings, loaded RTT and jitter. Keep handover,
cancellation, stopped app, old-server compatibility and per-user isolation
in the release checks. A local benchmark alone cannot qualify cellular use.
