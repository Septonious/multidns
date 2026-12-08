# Rev3 standalone staging guide

This is a fixed-service authenticated UDP diagnostic, not a production VPN.
Do not use it to carry confidential application data without application-layer
encryption. Use only a test server and clients under your authorization.
A real Android device test is required after CI before promoting the candidate.

The qualification workflow supplies Linux AMD64/ARM64 server, client, and
loopback echo executables, the separate diagnostic APK, a source commit record,
and checksums, **only if the automated gates pass**. Verify SHA256SUMS before use.
The current diagnostic package is not compatible with earlier TLS or DNS builds.

For a local test on the Linux host:

```sh
umask 077
openssl rand -hex 16 > user-key.txt
printf '{"12345678":"%s"}\n' "$(cat user-key.txt)" > users.json
chmod 600 user-key.txt users.json
./multidns-rev3-echo-linux-amd64 -listen 127.0.0.1:8444
```

In another terminal:

```sh
./multidns-rev3-server-linux-amd64 -listen 127.0.0.1:8443 \
  -service 127.0.0.1:8444 -users users.json
```

Wait for the server's READY message after the 31-second restart quarantine.
In a third terminal:

```sh
./multidns-rev3-client-linux-amd64 -endpoint 127.0.0.1:8443 \
  -user 12345678 -key-file user-key.txt -count 100 -size 64
```

For a controlled device test, bind the relay to an address reachable from the
authorized test device, explicitly restrict the allowed source prefixes and
host firewall to that device/test network, and retain the fixed loopback
backend. Transfer the generated test credential privately. Never include it in
logs, screenshots, public issue reports, or packet payloads.

Install the separate org.multidns.direct APK. Enter the authorized server
address, port, user ID, credential, probe count and size. Record delivered
echo count, loss, p50/p95/p99 and server counters for idle runs. Repeat for
64 and 1200-byte payloads, Wi-Fi and cellular, with synchronized clocks.
This Android screen is a bounded sequential echo test, not a throughput test.
Do not infer sustained capacity or one-way throughput from it. The isolated
paced echo CI test is also not a real cellular measurement.

Remaining gates: device installation and lifecycle validation, independent
upload/download and duplex workloads, matched direct baseline, prolonged
loss/reordering/idle/restart qualification, and clock rollback review.
ITOM integration remains explicitly deferred.
