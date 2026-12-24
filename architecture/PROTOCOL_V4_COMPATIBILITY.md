# TickFire wire v3/v4 compatibility matrix (M7-06)

Status: experimental branch `m7/event-batch-pilot` / TickFire `v1/event-batch-pilot`.
v3 remains the default and is byte-compatible with v0.5.1; v4 is opt-in per
session and negotiated from AUTH + WELCOME capabilities.

## Supported combinations

| Client | Server | Negotiation result | Event wire | ACK wire | Notes |
|---|---|---|---|---|---|
| Old v0.5.1 v3 client | New pilot server (flags off) | v3 WELCOME, no caps | single `MsgEvent` | single `MsgEventAck` | v3 bytes/timing unchanged |
| Old v0.5.1 v3 client | New pilot server (flags on) | v3 WELCOME, no caps | single `MsgEvent` | single `MsgEventAck` | mixed v3/v4 sessions coexist |
| v4 client | New pilot server (`-event-batch` off) | v3 WELCOME | single `MsgEvent` | single `MsgEventAck` | client downgrades from WELCOME |
| v4 client | New pilot server (`-event-batch`, `-event-ack-batch` off) | v4 WELCOME, `CapEventBatch` | `MsgEventBatch` | one single ACK per event | event-batch-only mode |
| v4 client | New pilot server (both flags on) | v4 WELCOME, `CapEventBatch\|CapEventAckBatch` | `MsgEventBatch` (single fallback for 1173–1174 B bodies) | one `MsgEventAckBatch` per arriving batch (single ACK for single event datagrams) | dual-batch mode; explicit seq list |
| New v4 client | Old v0.5.1 server (v4 AUTH silently dropped) | timeout after 45 ticks → v3 AUTH retry with same ticket/nonce | single `MsgEvent` | single `MsgEventAck` | measured fallback elapsed exported by `get_go_protocol_info()`; no new ticket consumed |
| New v4 client | Server replying `REJECT_VERSION` | immediate one v3 AUTH retry with same ticket/nonce | v3 flow | single | reason `reject_version`, elapsed recorded |
| New v4 client | Server replying any other reject (`BAD_TICKET`, `EXPIRED`, `REPLAY`, `WRONG_ZONE`, `DUPLICATE`, `FULL`, `PROTOCOL_ERR`, `RATE_LIMIT`, `REALM`) | no protocol retry | — | — | forwarded to NetClient as admission failure |
| New v4 client | Server with delayed WELCOME after the 45-tick fallback | actual WELCOME version/caps decide (`v4` accepted if v4 caps present) | per WELCOME | per WELCOME | late v4 WELCOME supported |
| New v4 client | No WELCOME before `AUTH_TIMEOUT_TICKS` (600 ticks / 10 s) | final timeout → close + `connection_failed` | — | — | no infinite retry |

## Client/implementation support

| Component | v3 default | v4 event batch only | v4 event + ACK batch |
|---|---|---|---|
| TickFire server `cmd` flags | default off | `-event-batch` | `-event-batch -event-ack-batch` |
| TickFire `zone.Config` | defaults false | `EventBatchEnabled: true` | plus `EventAckBatchEnabled: true` |
| Eldmark `cmd/go-zone` | default | `-event-batch` | plus `-event-ack-batch` |
| Eldmark `cmd/m7-loadbot` | default / no flags | `-event-batch` | `-event-batch -ack-batch` |
| Eldmark Godot `GoZoneTransport` | `preferred_protocol_version = V3` | server advertises `CapEventBatch` only | server advertises both; `--go-event-batch` / `ClientConfig.go_event_batch` opts into v4 request |
| TickFire minimal-zone/projectile examples | v3 unchanged | not required (framework generic) | not required |

## Timing constants

- `AUTH_V4_FALLBACK_TICKS = 45` ticks (~0.75 s at 60 Hz) for silent old servers.
- `AUTH_RETRANSMIT_TICKS = 120`, `AUTH_TIMEOUT_TICKS = 600` (10 s) final deadline.
- Loadbot fallback wait: 1.5 s on v4 AUTH before retrying v3 with same ticket.
- v3/v4 header remains 26 bytes; v4 WELCOME appends exactly one capability byte;
  v3 WELCOME has no capability byte.

## Verification references

- Godot unit tests: `godot-client/tests/test_go_event_batch.gd`
  (`test_auth_fallback_matrix`, batch/ACK/dedup counters, v3/v4 wire tests).
- TickFire real-UDP mixed/retransmit: `zone/event_batch_udp_test.go`; handshake
  idempotency: `examples/minimal-zone/handshake_duplicate_after_ready_test.go`,
  `zone/m7_06_test.go`.
- Real old v0.5.1 server (`aa989b8` build) probe: `G/old_server_fallback/`
  evidence (preferred=4 → wire=3, event_batch=false, SPAWN ok, fallback elapsed
  in protocol info).
- Real Nakama/PostgreSQL CI: v3 chain preserved; L2c runs a separate v4
  dual-batch zone + two real UDP clients before restart and reads both v3/v4
  profiles/quests back after restart (`scripts/m7_real_nakama_e2e.sh`).
