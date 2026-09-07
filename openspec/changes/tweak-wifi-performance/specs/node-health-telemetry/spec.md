## ADDED Requirements

### Requirement: ESP32 nodes report Wi-Fi and resource health in STATUS
Each ESP32 playback node SHALL include connected-STA RSSI, free heap headroom, FreeRTOS CPU idle percentage, and last reset reason in its 1 Hz STATUS message to the master, using a backward-compatible STATUS payload extension (v1 payload unchanged, v2 fields appended).

#### Scenario: Node reports current health alongside existing telemetry
- **WHEN** an ESP32 node sends its periodic STATUS message
- **THEN** the payload includes RSSI (dBm), free heap (KB), CPU idle (%), and reset reason, in addition to the existing v1 fields

#### Scenario: Node not associated to an AP
- **WHEN** the node's Wi-Fi RSSI cannot be read because it is not currently associated
- **THEN** the node reports RSSI as 0 (unknown) rather than a stale or garbage value

### Requirement: Master decodes STATUS from both v1 and v2 nodes
The master SHALL decode STATUS payloads of at least the v1 minimum length, treating the v2 health fields as present only when the payload is long enough to contain them, so nodes and masters of mixed firmware/software versions continue to interoperate.

#### Scenario: v1 (103-byte) STATUS from an older node
- **WHEN** the master receives a 103-byte STATUS payload
- **THEN** it decodes all v1 fields correctly and leaves RSSI, free heap, CPU idle, and reset reason at their zero-value defaults

#### Scenario: v2 (108-byte) STATUS from a current node
- **WHEN** the master receives a 108-byte STATUS payload
- **THEN** it decodes all v1 fields plus RSSI, free heap, CPU idle, and reset reason

### Requirement: Health telemetry is surfaced per-node in the web UI
The web UI SHALL display each Wi-Fi node's signal strength, free heap, and CPU idle percentage as rolling-average health tiles, and SHALL flag the node's last reset reason when it indicates a crash (panic, watchdog, or brownout), consistent with the existing per-node health-tile pattern.

#### Scenario: Wi-Fi node with degraded signal
- **WHEN** a node's rolling-average RSSI drops below the configured warning/danger thresholds
- **THEN** its signal tile is rendered in the corresponding warn/bad state

#### Scenario: Wired or local player reporting no health telemetry
- **WHEN** a player's RSSI, free heap, and CPU idle fields are all zero (wired/local player, or a v1 node)
- **THEN** the UI does not render the Wi-Fi health tiles for that player

#### Scenario: Node rebooted from a crash
- **WHEN** a node's last reset reason is panic, watchdog (task/interrupt), or brownout
- **THEN** the UI shows a "last reset" tile identifying the crash-like reason
