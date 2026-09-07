## ADDED Requirements

### Requirement: Jitter buffer capacity matches the configurable buffer range
The ESP32 player's jitter buffer capacity SHALL be large enough to hold the maximum configurable `bufferMs` value, so that a group configured near the top of the allowed range does not silently degrade into a drop/re-anchor loop.

#### Scenario: Node with PSRAM configured near the maximum buffer
- **WHEN** a node with PSRAM available is armed with a `bufferMs` at or near the configured maximum (2000 ms)
- **THEN** the jitter buffer has sufficient capacity to hold that many frames without evicting frames that are still due for playout

#### Scenario: No-PSRAM bench board falls back to reduced capacity
- **WHEN** a node has no PSRAM available for the jitter buffer
- **THEN** it falls back to a smaller internal-SRAM buffer sized for the low-latency wired path, and logs the effective capacity at startup

#### Scenario: Configured buffer exceeds actual jitter capacity
- **WHEN** a node is armed with a `bufferMs` value larger than its actual (possibly fallback) jitter buffer capacity
- **THEN** the node logs a warning identifying the mismatch
