# Tervon TCP Bridge 1.0.2-TDP

Branch: work/tdp. Base: aa7c2cbd2a17a64fb6c423bd7abd9ac8050fb799.

Approved first milestone: retain the active backend connection when the QUIC/UDP path fails, resume over TCP, and verify the complete payload by checksum. A short pause is acceptable.

This commit adds a bounded replay buffer for one stream direction and tests cumulative acknowledgments and resumption from a later offset. The two directions will need separate state. The current HTTP/2 handler ties the backend connection to the request context, so the TDP implementation will need to keep the backend alive across path changes and bind resumption to the authenticated client.

Package check: go test -race ./tdp and go vet ./tdp on Linux amd64, Go 1.23.12, passed on the staged sources. QUIC, TCP transport integration and the network acceptance test are pending. Packet manipulation is outside this milestone.

## Experimental scope and receive-side replay

Approved experiments: TCP/QUIC session continuity, optional cover traffic, and optional packet desynchronization. Test the hybrid alone first. Once the two options exist, compare the same workload with neither option, each option alone, and both together. Record transfer completion and checksum, failover pause, successful connections, and overhead. Decide which variants to retain after measurement.

Added a receive cursor for one stream direction. It skips already delivered bytes, rejects gaps, and acknowledges the exact count written to the destination after a partial write. Package checks on Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed. Network failover, cover traffic and packet desynchronization are pending.

## Versioned stream frames

Added prototype/tdp/frame.go and frame_test.go. Frame version 1 uses a 12-byte header: version (1 byte), kind (1 byte), big-endian payload length (2 bytes), and big-endian logical stream offset (8 bytes). DATA carries up to 32 KiB. ACK carries the next committed offset and has no payload. Reject unsupported versions and malformed headers before allocating a payload. A partial transport write invalidates the current path.

Package checks on Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed. The frame version check does not negotiate session capabilities. Authenticated session attachment, TCP/QUIC integration and failover acceptance remain pending.

## Session ownership and backend lifetime

TDP stands for Tervon Dual-path Protocol. Added prototype/tdp/session.go and session_test.go on work/tdp, based on dffc8164fc761badc83325203b2b2e409e545c0c. A session owns one backend TCP connection and admits one attachment for the fingerprint provided by the verified mTLS peer. Detach preserves the backend, a stale detach cannot release a newer attachment, and explicit session close closes the backend. The loopback test uses synthetic fingerprints and exercises the same accepted TCP connection before and after detach.

Homeserver, Go 1.25.5 linux/amd64: go test -race -count=1 ./... and go vet ./... PASS. SHA-256 session.go: 505e58cc217cedba015b4c34f56e64bacd04ae2e7ed0bc7e9aef4f4515d16019. SHA-256 session_test.go: c8241838dff305c02a3c7277d7f29c4f3b2e297ad78af130814bb1214055eaf8. Both hashes were matched before committing.

The package requires adapters to authenticate the peer and finish backend I/O before detaching. Session discovery, expiry, transport integration and real QUIC-to-TCP acceptance remain pending.

## Bounded session registry

Added prototype/tdp/registry.go and registry_test.go to work/tdp, based on 73c6a414d43ba19b53367eea04736dd297ab4f4d. The registry allocates random session IDs, limits registered sessions, resumes only for the matching peer fingerprint, and releases expired detached sessions. Adapters must call Reap periodically and finish backend I/O before detaching.

Homeserver, Go 1.25.5 linux/amd64: go test -race -count=1 ./... and go vet ./... PASS. Verified SHA-256 of registry.go: 04d03b3ae25d008bc90b9032e430ce2136cbd190e2b7b7c127575ea973a9a885. Verified SHA-256 of registry_test.go: a04ad562522c6370e089e06daf3708d8ca45fd0b3afb12e579f849da321deced. Next: integrate the TCP and QUIC paths with verified mTLS identity and test real failover.

## Verified mTLS identity for session open and resume

Added prototype/tdp/mtls.go and prototype/tdp_mtls_test.go on work/tdp, based on 662b9412b5b3dc8ea88fd5b7efcde62c7dacec44. Registry adapters derive the client fingerprint from the verified TLS leaf. A loopback HTTPS test exercises real TLS 1.3 handshakes, rejects a different trusted client certificate, and verifies that the original identity resumes the existing backend. The first run failed when the test set a read deadline after closing net.Pipe. Moving the deadline before End fixed the test.

Homeserver: go test -race -count=1 ./... and go vet ./... PASS. Recovered archive SHA-256 verified for mtls.go (48c1d76708c945778e8f5e303936694c377bc0eb1445e4b39a4a2c1beff2f09c) and tdp_mtls_test.go (81808fbe97149fdb5fa2f9418c71f48ad65ceec194e411830ab152847d2bb64a). TCP/QUIC adapter integration and end-to-end failover remain pending.

## Transfer state across path attachments

Branch work/tdp, base e51d31d4a986c609bfdb3d4cd2d771a83fa47eae. Added transfer.go and transfer_test.go and linked the transfer state to session.go. DATA and ACK processing now share a send window and receive cursor across attachments. The test drops an ACK, reattaches, replays the pending frame and checks the destination receives the payload exactly once.

Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed. This exercises the stream state without real TCP/QUIC path switching. Transport adapters and network acceptance remain pending.

## Experimental TCP path negotiation

Branch work/tdp, base bc19ea0ac83b4380d127a65777adb20f5ee760e1. Added tcp_path.go and tcp_path_test.go. Client and server negotiate TDP v1 via TLS ALPN. The server requires a verified peer certificate, checks authorization on open and resume, uses a service-scoped registry, and bounds negotiation with a context deadline. OPEN dials the configured backend. RESUME submits the session ID and reattaches to the original backend. No CLI integration or production listener is enabled by this change.

Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed. A TLS 1.3 test over net.Pipe verifies one backend dial across OPEN and RESUME. Frame pumping, QUIC and real network failover acceptance remain pending.

## DATA and ACK exchange on an attached path

Branch work/tdp, base 679c2e5893e5e90a209a9a722976a6a7b34cd3cb. Added framed_path.go and extended tcp_path_test.go. FramedPath queues outbound DATA before writing, reads and applies DATA/ACK, and can resend the pending window on another negotiated path. Its caller serializes operations and manages deadlines and attachment cleanup.

Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed. The test uses two TLS 1.3 exchanges over net.Pipe, drops the first ACK, verifies byte-exact single delivery to an in-memory sink upon replay, and checks the ACK clears the send window. The original backend is retained. Production pumping, QUIC and actual network failover remain pending.

## Shared session negotiation for transport adapters

Branch work/tdp, base 1a098e5c8c4d17542345e360da23c7431db6ed66. Added prototype/tdp/path.go and adapted tcp_path.go. The shared protocol takes a bidirectional stream plus verified TLS state and applies the same ALPN, authorization, OPEN/RESUME and rollback logic. The TCP adapter owns its TLS handshake and negotiation deadline. This establishes the integration point for a QUIC stream.

Linux amd64, Go 1.23.12: go test -race -count=1 ./tdp and go vet ./tdp passed, including the existing mTLS resume and DATA replay test. No QUIC dependency was added. QUIC adapter, continuous pumping and network failover acceptance remain pending.

## QUIC transport adapter and loopback handoff

Branch work/tdp, base 661741188081e016b836fe41103da1df69fff136. Pinned quic-go v0.54.1 to retain the existing Go 1.23 baseline. Added quic_path.go, go.sum and dependency metadata in go.mod, and extended tcp_path_test.go. The QUIC adapter uses the shared TDP negotiation over a bidirectional stream with verified TLS state and rejects early data. The loopback test opens TDP over real UDP/QUIC, delivers DATA, closes the QUIC connection before ACK, and explicitly reattaches over real TCP/mTLS. Replay delivers the bytes once, ACK clears the sender window, and the backend dial count stays one.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp, go vet ./tdp and go mod verify passed. The backend fixture is net.Pipe. The test performs a deliberate connection close and explicit resume. Automatic detection of silent UDP loss, continuous duplex pumping, production integration and network acceptance remain pending.

## Silent UDP loss in loopback handoff test

Branch work/tdp, base 04c689a689093f9e73d419bcb306f4c56353d263. Updated tcp_path_test.go. After DATA delivery, the QUIC case drops datagrams in both directions at the server socket wrapper. The server queues an ACK and the client observes a read timeout while the transport is still open. The test then closes the failed path, explicitly detaches and resumes over TCP, and checks single delivery, release of the replay window and one backend dial.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The test controls the deadline and recovery. Continuous duplex forwarding, automatic recovery in the Bridge runtime and production acceptance remain pending.

## Client fallback runner

Branch work/tdp, base 22d4fd3c9278de89be0a89edf85634ce4ed01253. Added fallback.go and fallback_test.go, and annotated transport read/write failures in framed_path.go. After a QUIC path I/O failure, the runner releases the first path, calls authenticated TCP resume with the same ID, and replays buffered data before continuing. Protocol violations and caller cancellation do not initiate fallback. The caller supplies the path runner, deadlines, and transport setup. Server-side detachment and handling the race with TCP resume are still the responsibility of the runtime adapter.

Linux amd64, Go 1.23.12: go test -race -count=5 ./tdp and go vet ./tdp passed. Runner tests use an injected wire failure. The existing real-socket packet-loss test still performs explicit handoff. Runtime wiring and continuous duplex failover acceptance remain pending.

## Client fallback runner on real sockets

Branch work/tdp, base ab3023ec9c135c3a0e986828f2c0de67461704f5. Updated tcp_path_test.go to exercise RunWithTCPFallback with real QUIC/UDP and TCP/mTLS sockets. The QUIC case blocks UDP after DATA delivery, observes an ACK read timeout and lets the runner initiate TCP RESUME and replay. The test verifies the same session ID, exactly-once delivery to the sink, acknowledgment of replayed data and a single backend dial. The test still supplies the read deadline and explicitly detaches server state on first path cleanup. The backend fixture is net.Pipe.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. Continuous bidirectional forwarding and independent server-side path failure handling are still pending.

## Authenticated QUIC round-trip probe

Branch work/tdp, base 0ab4e9b476cc921ae8595c976f4f3070c0899d77. Added PROBE to the QUIC path handshake, using a dedicated stream, existing mTLS route authorization and a bounded deadline. The probe does not claim a session or dial a backend. The real-socket test probes immediately before opening the QUIC session and verifies only one backend dial across the test.

Homeserver: go test -race -count=1 ./..., go test -race -count=10 ./tdp, go vet ./..., go mod verify and git diff --check passed. All four source SHA-256 hashes matched before committing.
- path.go: 65184619a0b13f9ab85e08530626fbb7459b7b61cfcf9ed6ae04542a101b4cf1
- tcp_path.go: 5ce758733a28747b38d19dacb5f825a3be371d2973914e926caa03fffbbc2d01
- tcp_path_test.go: 0e5267b93617149424caa5d212d0f9886b46cb199bae2e1755773654810316e4
- quic_path.go: fa07155d08134a43c2e9efced323ecc5013b6c1203d422fe7616022454f86f74

The test exercises a healthy QUIC probe before OPEN. Probing after recovery while TCP remains attached and coordinated TCP-to-QUIC migration are pending.

## QUIC recovery probe while TCP remains attached

Branch work/tdp, base f77597ef83e09e35b7a0ea9d191d8c21471a655e. Extended tcp_path_test.go to restore UDP after TCP fallback, perform a real authenticated QUIC PROBE on a new connection, verify the original TCP attachment remains active, and send and acknowledge another DATA frame over TCP. The complete received payload is checked and the backend dial count remains one. An initial build failure due to an undefined test identifier was fixed by using the fingerprint of the test certificate.

Homeserver: git diff --check, go test -race -count=1 ./..., go test -race -count=10 ./tdp and go vet ./... passed. Verified source SHA-256: 8e4a4b471efe94a3029ea9fa84b3bc68080babdd3aa1b0f48a2e83e241d4c529. Coordinated migration of the active session back to QUIC remains pending.

## Coordinated release before resuming over another transport

Branch work/tdp, base d60347772da1730251f834570bd234e31f470fc9. Added RELEASE and RELEASED control frames, RequestRelease and Registry.ConfirmRelease. The server releases the current attachment before writing confirmation, and rejects a stale attachment without releasing the newer one. Detachment preserves the backend and transfer state. Both sides must stop concurrent path I/O before the handshake, and the client must set a deadline.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The release test exchanges control frames over net.Pipe and verifies that resume keeps the original backend. The TCP-to-QUIC return still needs runtime dispatch, quiescing, and the real-socket round-trip test.

## Full transport handoff exercised on loopback sockets

Branch work/tdp, base 217c861d11d3379fabbcd22a606a7763ad55d5f0. Extended tcp_path_test.go. The test drops UDP, continues on TCP, restores UDP and probes a new QUIC connection while TCP remains attached. After another TCP DATA/ACK exchange the test drives RELEASE/RELEASED over TCP, resumes the same ID on the probed QUIC connection, and transfers fresh DATA/ACK there. The sink receives the expected concatenated payload exactly once, and backend identity and one dial are verified. Data goes to a test buffer; the backend fixture is net.Pipe.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The test orchestrates return-to-QUIC and includes only upload payload with ACKs in the reverse direction. Continuous bidirectional forwarding and automatic return in the runtime remain pending.

## Transport monitoring hooks

Branch work/tdp, base 49d38060ccdce696d242e8732037a60c86c6aa5e. Added optional Registry path observer. Successful negotiated attachments emit an opening event tagged tcp or quic_udp. A previous transport on an opening event marks a successful switch and its direction. Detach and End emit the individual attachment lifetime. Same-transport resume is an opening without a switch. Probes and failed negotiation do not emit successful openings. Events omit peer fingerprints, session IDs, addresses and payload. Lifetimes measure TDP attachments, excluding TLS setup and the detached grace period.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The real-socket handoff test verifies both switch directions and one lifetime event per attachment. Metrics aggregation/export and AI Processor 1.0.3 consumption and control of padding/jitter are separate, pending integrations.

## Observed reasons for transport closure

Branch work/tdp, base 70ba6f3172da83612ebc71d8c24058420b71dd2c. Added PathEvent.Reason, reason-aware registry detach/end, and framed I/O failure classification. Frame reads, frame writes, and writes to the receiving sink are distinguished, preserving the original error for errors.Is/errors.As. An adapter explicitly waiting for an ACK can report ack_timeout; a generic read timeout does not infer UDP blocking. Planned RELEASE and ordinary End have separate reasons. Opening events carry no reason. No raw errors or peer identifiers are added to telemetry events.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. Tests cover I/O classification and closure events across the loopback transport cycle, where the test supplies the ACK-timeout observation. Runtime reporting, ACK-wait duration and pending-byte measurements, exporter, and AI Processor integration remain pending.

## Process-local transport statistics snapshot

Branch work/tdp, base 4b36fcfc1a15cc4e7d391c4119104ffcc450eb89. Added path_stats.go and path_stats_test.go. PathStats.Observe consumes registry path events. Snapshot provides separate TCP and QUIC/UDP opens and closes, total and maximum lifetime of closed paths, bounded reason counts and directional switch totals. Unknown reason values are folded into unknown. Snapshots copy the reason maps. Individual lifetimes are still available through close events.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. Unit test validates both switch directions, excludes same-transport reopen from switch counts, and verifies reasons, durations and snapshot isolation. This package is ready to be wired to the registry observer. CLI/runtime wiring, metrics export and AI Processor remain pending.

## Registry-backed transport counters

Branch work/tdp, base 89db832e1c2852978c2e3a27f0864169001dada9. Wired PathStats into the registry and exposed Registry.PathStatsSnapshot(). Successful path negotiation and path closure update process-local statistics with or without a custom observer. The optional observer still receives individual lifetime and reason events outside the registry lock. PROBE and failed negotiation do not increment opens.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The real-socket loopback test checks separate open/close totals and lifetimes, both switch directions and closure reasons for QUIC-to-TCP-to-QUIC. TCP-only reattachment does not count as a switch. The CLI, exporter and AI Processor do not yet consume the snapshot.

## Optional TDP metrics in the local Bridge snapshot

Branch work/tdp, base 4d20393b2f11334284211cc5d82a5e53fb258a90. Added an optional tdp object to /metrics/v1, configured via telemetry.Registry.SetTDPRegistry. It exports separate TCP and QUIC/UDP open and close totals, closure reasons, lifetime totals and maxima in seconds, and both switch directions. Without a configured TDP registry the object is omitted and the existing schema identifier stays unchanged.

Homeserver: git diff --check, go test -race -count=1 ./..., go vet ./... and go mod verify passed. Tests verify the optional JSON object and conversion of nonzero lifetimes and counters. All three source SHA-256 hashes matched before committing:
- metrics.go: e7dfa80fda0a5200e025d24bf2581881341959b0d5005c08230caffa97c3043d
- tdp_metrics.go: 84ba3715c271ba3888d4b07302a8305063920f23cbacb77cf42993d6e7909b19
- tdp_metrics_test.go: 4ecbb08a564da28fd02a822b9adfa4f14c320b9cc86c5037439449199e6b4f24

Bridge runtime wiring and AI Processor consumption remain pending.

## Inbound frame loop for an attached TDP path

Branch work/tdp, base f05ab9ad8413a2a5be33e6c7f65bd42840aa8cff. Added inbound_path.go and inbound_path_test.go. ServeInboundPath forwards DATA to the backend, confirms delivery, applies incoming ACKs and handles RELEASE. It detaches on transport failure and ends a session on terminal backend write failure. The test checks backend delivery and ACK, retention of the same connection through RELEASE, and the planned-handoff metric.

Homeserver: git diff --check, go test -race -count=1 ./..., go test -race -count=10 ./tdp, go vet ./... and go mod verify passed. Verified source SHA-256:
- inbound_path.go: c4ac2b61c4deeb568f995dc3ec6ca407ca00ce03d05fc2983c783d339bee59e3
- inbound_path_test.go: 47424df8b423732586331dfe7b909f7480cc1511720a55aa2d17cd4f85690d99

Backend-to-client forwarding, continuous duplex operation and CLI wiring remain pending.

## Bound outbound reads by available replay space

Branch work/tdp, base e5c941398ef6a64211702f9140bec51c288c58df. Added outbound_frame.go and outbound_frame_test.go. Transfer.ReadOutbound reads at most the available replay capacity and frame size and retains bytes before returning DATA. A full window does not consume the source. A partial ACK frees space, and bytes returned alongside EOF are retained at their original offset.

Homeserver: git diff --check, go test -race -count=1 ./..., go test -race -count=10 ./tdp, go vet ./... and go mod verify passed. Verified source SHA-256:
- outbound_frame.go: 736bea74d227831f2486861a5ece63c98b43fe308986ac4391114b39c9563b39
- outbound_frame_test.go: 9f97e34b28bb36b60cff506f220748332b50e3dc41cba45d65f6cb9f9f42f404

Concurrent duplex pumping, backend EOF handling at the protocol level, and CLI wiring remain pending.

## Reliable one-direction stream completion

Branch work/tdp, base 26546e2487ecd8b34bbbd3ecc724049e6868a93f. Added FIN and FIN_ACK control frames. The receiver validates the final offset before half-closing the destination, handles duplicate FIN without another CloseWrite, and can still send in the reverse direction. A subsequent path replays pending DATA and unacknowledged FIN in order. The inbound loop writes both ACK types.

Homeserver: git diff --check, go test -race -count=1 ./..., go test -race -count=10 ./tdp, go vet ./... and go mod verify passed. Verified source SHA-256:
- finish.go: 7b52deedbb4449042daec951eeb0902eab8eed641dcb1e4cdfe6efbd6d9c5e57
- finish_test.go: c441f6d4c0b257f1596a52ac62a3511fee8f572884793f436c20e350a47d5b47
- frame.go: 9ee5244cd808dd526f55949d2dbb697fd0b28b154b2838d1a13a6a48097e033e
- framed_path.go: 38f0fcfd54d20ff2ccf9a412ee40d7ea905cb457efd71db178420234a25004bd
- inbound_path.go: 69aaa5f1b3f905c20d3b7c3e91a852cd2aaaf920314b798e832487e73ee9085e
- outbound_frame.go: c2f3efe2d41b5dde7b30232d1aa5d6bec16ad268152a8f2542ed569f1722df91
- transfer.go: a189c9047f7a433d77a3ff373b2be4b94e5d1473c3ce23ede13c051c578fc084

The test simulates a lost FIN_ACK. Automatic FIN emission by the duplex runtime, CLI wiring and full network acceptance remain pending.

## Outbound path framing and source EOF

Branch work/tdp, base ca4396307a1aad9942d34ed28c9a4d04fe617665. Added outbound_path.go and outbound_path_test.go. FramedPath.ForwardNext reads bounded outbound DATA, queues it for replay and sends it. On EOF it records the final offset before writing the last DATA and sends FIN afterwards. If that write fails, another path can replay both. An empty source sends FIN at offset zero.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. Tests use in-memory streams. ForwardNext is a serialized operation; a continuous duplex loop, network acceptance and CLI wiring remain pending.

## TCP backend response after TDP FIN

Branch work/tdp, base bf0a1cdc1ddaeda7ec22d3ff0e8116957a9c488a. Added tcp_half_close_test.go. A real loopback TCP backend reads the request to EOF after a TDP FIN. It then writes a response and half-closes its own write side. TDP delivers the response in multiple frames and confirms both directional FINs. The same registered backend/socket stays in use. The TDP frame wire in this test is an in-memory buffer and data flow is sequential.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. Continuous duplex forwarding and CLI wiring remain pending.

## Continuous bidirectional forwarding on an attached path

Branch work/tdp, base b455e98f2953097afd5d48f480a35856020fb8b4. Added duplex.go and duplex_test.go. RunDuplex owns transfer state and forwards DATA, cumulative ACK and FIN in both directions with a single wire writer. Source reads are bounded by replay capacity. On path exit it interrupts pending I/O, joins workers and retains any bytes concurrently consumed from the local connection. The caller retains the local connection for a possible resume and discards the old wire.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The loopback test simultaneously transfers 32768 bytes in each direction with 257-byte replay windows over real TCP sockets, compares both directions byte-for-byte and completes the FIN exchange. The test uses an already negotiated-path abstraction with plain TCP as its wire. RELEASE dispatch, integration in the authenticated transport runtime, duplex migration acceptance and CLI wiring remain pending.

## Server duplex attachment lifecycle

Branch work/tdp, base 9691dad3852a4d8099a006b2e49ec46a75b4bb0f. Added Registry.ServeDuplexPath for negotiated server attachments. The server handles RELEASE after the duplex workers have stopped and bounds the confirmation write. Transport failure detaches while retaining the backend; normal FIN completion and terminal backend writes end the session. During cleanup, interrupted local reads with timeout preserve any returned bytes.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The test uses net.Pipe for failed and released paths with a real loopback TCP backend and verifies that both resumes retain the same backend socket. Authenticated listener and client orchestration, full duplex migration acceptance, and CLI wiring remain pending.

## Authenticated TCP duplex loopback

Base 63a231e5ecbb31060d1d9136a0746be93e12d7cc, branch work/tdp. Reused the TDP test TLS fixture and added mtls_duplex_test.go. The test negotiates the TCP path over TLS 1.3 with verified client credentials and drives the same server and client duplex functions over real loopback sockets. Both payloads exceed the 257-byte replay windows and are verified byte for byte. FIN completes in both directions and the registry reports a normal TCP close.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. This test covers one authenticated TCP path. Duplex handoff across QUIC and TCP and CLI wiring remain pending.

## Authenticated QUIC duplex loopback

Branch work/tdp, base cc8136bb072d3d162fbdc1871e28dcfdfee2a697. Extended mtls_duplex_test.go to exercise authenticated QUIC over a real loopback UDP socket in addition to TCP. Both cases run the same simultaneous request and reply with 257-byte replay windows, compare both payloads, finish both directions via FIN, and check normal closure in the relevant transport statistics.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. This tests each transport individually. Duplex transport migration and CLI wiring remain pending.

## Duplex session resumes on TCP after UDP loss

Branch work/tdp, base 25b4038989f9f51fde9ab74bf97e6c8eb91dc2fd. Added duplex_migration_test.go using real loopback sockets and verified mTLS. The test forwards payload in both directions on QUIC, blackholes UDP, applies test-controlled deadlines, awaits server detachment, and resumes the same session over TCP. It transfers more data in both directions, compares bytes, checks EOF without trailing bytes and asserts one backend dial and one QUIC-to-TCP switch.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed. The test controls deadlines and TCP resume and uses traffic checkpoints before and after loss. Automatic duplex switching, return to QUIC in the duplex loop and CLI integration remain pending.

## Duplex return to QUIC after UDP recovery

Branch work/tdp, base 20e80af47f514d74f4e15f7570e73404fb3d58ac. Extended duplex_migration_test.go to restore UDP, probe the recovered QUIC connection while the TCP attachment is still transferring both directions, release TCP using RELEASE/RELEASED and resume the original session over QUIC. All payload checkpoints compare bytes in both directions. The backend is dialed once, both switch counters increment once, and the TCP close is classified as planned handoff.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The test coordinates quiescence and migration at explicit traffic checkpoints. Automatic switching during ongoing traffic, production acceptance and CLI integration remain pending.

## Client release handled by the duplex loop

Branch work/tdp, base 1804ffefa26af2b660891d3b6804c52c183390ea. RunDuplexWithRelease accepts a handoff signal. The loop stops requesting new source reads, finishes the in-flight write, sends RELEASE and keeps reading frames until RELEASED. Workers stop before returning ErrPathReleased; pending DATA stays in the same Transfer for replay. The duplex migration test now signals release through this interface in place of manually stopping the loop and writing and reading handoff frames.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The test verifies both directions across QUIC-to-TCP-to-QUIC and one backend dial. The test still supplies the trigger, probe and negotiation; automated runtime scheduling and CLI integration remain pending.

## Repeated QUIC recovery probes on a TCP session

Branch work/tdp, base bf84089a310ebb9f150948211155d80d18465255. Added WaitQUICRecovery with caller-supplied retry interval and per-attempt deadline. It retries dial and authenticated PROBE without claiming the session, closes failed connections and returns the probed connection for possible resume. The loopback migration test injects a failed first dial, retries on real QUIC and checks that TCP still carries data in both directions before the release signal.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The test still orchestrates migration and supplies the timing. Automatic live-session coordination and CLI wiring remain pending.

## Automatic TCP release and QUIC resume after probe

Branch work/tdp, base 5b86dccee14fe257c63ad8eaa8b0269bf290daba. Added RunTCPUntilQUIC to run TCP duplex I/O concurrently with retrying QUIC recovery probes. On successful PROBE it signals the duplex loop to release TCP, waits for RELEASED, then sends RESUME over the probed connection using the original session ID. On TCP completion without release it cancels probing and closes any acquired QUIC connection.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. Real-loopback duplex test keeps traffic on TCP while candidate dials fail, restores UDP, and verifies automatic return to QUIC, exact bytes in both directions and one backend dial. The test still drives initial detection and TCP fallback and supplies timing. CLI, repeated outage policy and continuous-load migration acceptance remain pending.

## Client-initiated TCP resume after duplex QUIC failure

Branch work/tdp, base 016d7ee70b2a3f574ff22284b04533ef3d5b5464. Added RunQUICUntilTCP to run an attached QUIC stream, detect transport I/O failure, and negotiate a TCP resume with the original session ID under a bounded context. Both client transition helpers now initiate RESUME in the duplex loopback test. That test verifies both payload directions and a single backend dial across the full cycle.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The test still supplies the failure deadlines, serializes server detach and TCP accept, and starts the duplex stages individually. Runtime detection policy, repeated outages, continuous-load acceptance and CLI wiring remain pending.

## Unified duplex client session loop

Branch work/tdp, base 51328be7e8398b89ef081e7d29bb885ddc46263a. ClientPaths.RunClientSession owns the sequence of duplex stages and reuses the same session ID, local connection and Transfer. It alternates the existing QUIC failure and TCP recovery helpers while transitions succeed. Superseded recovered QUIC connections are closed; successful completion returns the final recovered connection to the caller so peer completion can precede shutdown.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The real-socket test now starts one client loop and verifies both payload directions and one backend dial across the full cycle. It covers one outage and uses injected deadlines and server sequencing. Repeated-loss testing, runtime server detection and CLI wiring remain pending.

## QUIC idle timeout drives the loopback handoff

Branch work/tdp, base fd49ab9937224b90cff9e7e59dafdb32e3197e5d. Removed test-triggered QUIC stream I/O deadlines from duplex_migration_test.go. The fixture configures quic-go with a 500 ms idle timeout and 100 ms keepalive. Dropping UDP now lets QUIC itself detect inactivity. The test asserts the server receives the QUIC idle-timeout error and verifies the client loop resumes on TCP and returns to QUIC with identical payloads and one backend dial.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The timings are test-only; the server fixture still sequences TCP accept after QUIC detach. Independent listener ordering, repeated-loss testing and CLI wiring remain pending.

## Resume waits for the active attachment to release

Branch work/tdp, base 0667ae8a382145b92c65b5d0cef6aa1d1a0a4f82. The authenticated RESUME handshake now waits for the current attachment to detach or end within its negotiation context. The registry does not replace an active path and rejects a different fingerprint. The direct Resume method remains nonblocking. Per-attachment notification is published under the registry lock; waiting does not hold that lock.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The deadline test verifies that an active path remains usable after a resume attempt times out. The loopback test now accepts TCP without waiting on the test channel for QUIC detachment and checks both transport transitions and byte integrity. Repeated-loss acceptance and CLI integration remain pending.

## Repeated UDP loss in one duplex session

Branch work/tdp, base 2f9f607bd1a8cc986ba75ac0777cce80a8d32fce. The loopback test now runs two UDP blackholes through independent TCP and QUIC listeners and a single client session. It verifies byte integrity at checkpoints on each transport, two switches per direction, two planned TCP releases, FIN/EOF, and one backend dial.

Linux amd64, Go 1.23.12: go test -race -count=15 ./tdp and go vet ./tdp passed. The fixture controls outage timing and checks payload at transport checkpoints. Continuous-load acceptance and CLI integration remain pending.

## Continuous duplex load across repeated UDP outages

Base e48c5cc49df4a48e7bb4e4fe6a09d3c8ac7105c9. Loopback mTLS test continuously writes in both directions across two UDP outages, checks full SHA-256 digests and retains one backend. Initial runs exposed release write timeouts and exceeded the original test deadline. The server now waits for the in-flight frame write before leaving the duplex loop on RELEASE, so cleanup does not invalidate an active TLS write. The fixture paces continuous writers and allows a 20-second test deadline.

Linux amd64, Go 1.23.12: go test -race -count=10 ./tdp and go vet ./tdp passed on the final fixture. CLI integration and isolated CLI acceptance remain pending.

## Experimental CLI modes and isolated acceptance

Branch work/tdp, base 2e4d6b08d575e48ae3ec9d210d80ce9502548b2e. Added opt-in tdp-server and tdp-client in prototype/cmd/bridge/main.go and tdp.go. The server binds TCP and UDP to the same configured port, serves one service and backend, and enforces verified mTLS plus the service's configured certificate fingerprints. Configure listen, service, one entry in routes, authorized, max_streams, cert_file, key_file and ca_file. Optional metrics_listen uses the existing loopback-only listener and reports the TDP registry. The client configures listen, remote_address (host:port), server_name, max_local_connections, cert_file, key_file and ca_file. It opens new sessions on QUIC. HTTP/2 modes retain their existing behavior.

The CLI uses a 64 KiB replay window, 3 s QUIC idle detection with 500 ms keepalive, a 20 s detach grace period, and bounded handshake and recovery attempts. These are experimental defaults. There is no production deployment or release in this step.

Linux amd64, Go 1.23.12: go test -race -count=1 ./..., go vet ./..., go mod verify, go build -buildvcs=false and tests/homeserver/tdp-cli-accept.py passed. The test runs separate client/server binaries and a loopback proxy that drops only UDP. It verifies continuous TCP echo through QUIC-to-TCP-to-QUIC, full SHA-256 equality, one backend dial and both switch counters on /metrics/v1. The recorded final run delivered 4767744 bytes. The executor did not permit creating a network namespace; the test used loopback and ephemeral fixture ports. Homeserver namespace repeat is pending.

To repeat on a host with namespace privileges, build from prototype with go build -o /absolute/path/bridge-tdp ./cmd/bridge, then run unshare --net -- sh -c 'ip link set lo up && exec python3 "$1" "$2"' sh /absolute/path/to/tests/homeserver/tdp-cli-accept.py /absolute/path/bridge-tdp.

## Homeserver CLI acceptance in isolated network namespace

The operator built commit d07f30ca62948589717f405e6ed30b357cb790b8 with Go 1.25.5 on Linux amd64 and ran the CLI harness under unshare --net with loopback enabled. TDP_CLI_ACCEPTANCE=PASS. One backend dial, 4694016 echo bytes and matching SHA-256 2c3275274c842eca4e46b748accd74dcb19813806a802379fba5ff001f76751c. The local metrics endpoint reported quic_to_tcp_total=1, tcp_to_quic_total=1, two QUIC attachments and one TCP attachment. The injected loss caused a QUIC idle timeout; the final QUIC path closed normally. This is isolated CLI acceptance; no production rollout was performed.

## Diagnostic checks with simultaneous path loss

These diagnostic checks interpreted X as simultaneous path loss. The operator subsequently clarified that X(TCP) and X(QUIC) each remove only the named transport. Three isolated loopback checks used the CLI binary built for d07f30c (the current base changes documentation only), an echo backend, and local TCP/UDP proxies:

- UDP blocked before OPEN, TCP proxy available: application EOF after the QUIC dial deadline, zero backend dials and no TDP attachment.
- Active TCP after QUIC fallout, UDP still blocked: aborting the TCP proxy connection produced application EOF, one backend dial and no recovery.
- Active QUIC, TCP proxy listener removed, then UDP blackholed: QUIC fallout attempted TCP, received connection refused, and produced application EOF with one backend dial.

The checks reproduce three terminal outcomes on the current client. They do not constitute a pass of the requested full sequence. No production services or configuration were changed.

## Single-transport outage in CLI acceptance

With X(TCP) the TCP proxy listener was removed while QUIC was carrying data. The test required another 65536 echo bytes with one QUIC attachment and zero TCP attachments. It then restored TCP, applied X(QUIC), observed fallback to TCP and returned to QUIC. Loopback run: X_TCP_ACTIVE_QUIC=PASS and TDP_CLI_ACCEPTANCE=PASS, 4849664 echo bytes, matching SHA-256 25de55f6eae6e2f648a19043e898bcf4036e57b56ead0938c9082abedf1608b1, one backend dial and one switch in each direction. Starting a fresh session on TCP when QUIC is unavailable remains unsupported and was reproduced separately.

## 1.0.2-TDP build verification

Source: `work/tdp` at `5a1b8106235aa6a39259583daff73be9b46dd640`. Built with Go 1.23.12, CGO disabled, for Linux amd64 and Android arm64. The Android executable is packaged as `libtervonbridge.so` (AArch64 PIE, Android linker).

Module verification, the full Go race suite, and go vet passed. The isolated Linux CLI acceptance test passed QUIC → TCP → QUIC with one backend dial and a matching SHA-256 for 4,685,824 bytes.

Build SHA-256:
- Linux amd64: `feaf9dc95ef01d077215029ad5c942feb9a0f2e10635c52368eb46faa712c41d`.
- Android arm64: `658cbf7cdd14d77ebc9956d7e84dc3be398c38fabb8dea9621c663ec7b415bfc`.

Android device acceptance and TDP configuration in TervonVPN remain pending. These are build artifacts.

## Rebuild on working M6 server and Android sources

Use the latest working source for each target as the base for future changes. This candidate overlays the TDP package, opt-in CLI modes and TDP telemetry onto the two operator-supplied staged source trees (input archive SHA-256 `89de6bde6a9b8b714bc4cce695d426db17b30800a7bd43ce44d75df86305865d`). The Registrar and normal HTTP/2 modes retain their existing operation.

Both source trees passed the full Go race suite and go vet. In ordinary server mode the isolated real-process policy test passed route and ACL reload, exact digest acknowledgment, rejection cases and restoration. The Linux TDP test passed QUIC → TCP → QUIC, with one backend dial and matching SHA-256 over 4,743,168 echoed bytes. The Android ARM64 PIE uses the Android linker. Android device testing remains pending.

Candidate SHA-256:
- Linux amd64: `7a958da2083c61c711f4a2466428c7f269bfb8d75d814d69cf70a4c7adc9d717`.
- Android arm64: `40f4baa7efa113eed396229daa3752b6b15de881bb04e4b12f7b2b73aa0c5e0d`.

This entry records candidate verification. The combined source trees are staged locally. No release assets or production services were changed. The separate experimental tdp-server mode still uses a single static route and ACL. Dynamic M6 updates were verified in ordinary server mode.

## Homeserver M6 cutover

The operator reported CUTOVER=PASS after verifying the running Linux candidate hash and a fresh exact M6 policy ACK (`689992c5423c8b08675951b1cff16a88c01fd836530ee984cf793593a3bb7dc6`). The operator then reconnected Bridge on the rebuilt Android APK and confirmed it worked. This verifies the live M6 reconnect. Android TDP transport switching remains untested.

## Android client integration candidate

Prepared patches against the operator's current Android source snapshot and the rebuilt Android M6 core. TDP is opt-in and uses the discovered bridge host and TLS identity, an explicitly configured TDP listener port, and a selected VPN profile whose port matches the configured static backend port. Local client metrics record authenticated TCP and QUIC attachments, completed transitions, observed close reasons and lifetime aggregates. The app displays those metrics in a dedicated transport card.

Full Go race suite and go vet passed. Isolated Linux QUIC → TCP → QUIC test of the modified client passed with both client switch counters, observed read error and planned handoff, positive lifetimes, one backend dial and byte-exact echo over 4,669,440 bytes. Android ARM64 core built (SHA-256 `a671167c143553597e7a683852fc7243b53177430655b11e99290fb43fcc2fee`). Android application compilation and device acceptance remain pending. The patches are delivered for application against the operator's source; this commit records the journal only.

## Live Android TDP failover

The operator dropped inbound UDP on the test listener (18444) for ten seconds. The temporary rule counted 152 dropped datagrams. Android telemetry showed six QUIC-to-TCP and six TCP-to-QUIC switches, six planned TCP closures, four active QUIC attachments and no active TCP attachments after recovery. The operator reported that the existing download resumed after a pause of about five seconds. Live transport switch and download resumption passed. Final file checksum and precise failover duration were not measured in this run.

## TDP client traffic monitoring

The client counts payload bytes at the local TCP socket, outside transport replay. The application patch restores the traffic graph and reads active TDP path counts in the topology card. Go race tests, go vet and isolated Linux migration passed: client upload and download totals both matched 4,644,864 echo bytes, SHA-256 matched, and there was one backend dial. Android ARM64 candidate SHA-256 `494b0fe881982f6d1dfd472d1bba226a998adc1aeeaca885a7f6b05f7f0f98b0`. APK and device verification are pending. The code changes remain in local patches. Live server unchanged, pending production TDP route selection and shared Registrar policy integration.

## Combined HTTP/2 and TDP candidate

Approved topology: preserve the M6 HTTP/2 listener, add a separate TDP TCP/UDP listener to the same server process and share the Registrar RuntimePolicy. A routed OPEN carries the selected VPN profile port. The server resolves it against the certificate ACL and verified backend list. Resume uses the authenticated session and its existing backend. Android no longer prompts for a separate backend port. Linux amd64 and Android ARM64 were built from the staged working bases. Go race tests and vet passed. The combined isolated check confirmed exact policy reload ACK during a transfer, QUIC to TCP and back, exact client counters and SHA-256 for 4,808,704 bytes via one backend dial, and rejection of an unknown route. The earlier combined run exposed a TCP adapter that rejected dynamic routing; the corrected build passed. App compilation, live deployment and retirement of the temporary container remain pending. This commit contains the journal only; source changes are supplied in patches.

## Android TDP path failure diagnostics

The operator observed about 20 seconds of YouTube buffering and a rise in local-write failure counters. Available Android logs did not identify whether those failures coincided with the pause. The diagnostic Android candidate logs allowlisted codes at failed TDP path closure and classifies local write failures as closed, reset, timeout or other. It does not print raw error text or change reconnection behavior or timeouts. Go race tests, vet and local error mapping passed. The isolated combined Linux run logged the QUIC path error and preserved QUIC → TCP → QUIC with exact counters and matching SHA-256 over 4,710,400 bytes. Android ARM64 built (SHA-256 `728579f9ec05d9105250b2671a3eaa12acde7cea1a15ee2802689f888de9d747`). APK and device verification are pending. The implementation is supplied as patches. Server unchanged.
