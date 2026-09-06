## ADDED Requirements

### Requirement: The minimum signal threshold is a per-node setting

A node SHALL expose a configurable minimum-RSSI threshold, persisted with the rest of
its configuration, range-validated, and readable and writable over the same
transports as every other setting. The threshold SHALL have a reserved value that
disables the roaming behaviour entirely.

#### Scenario: Threshold is persisted

- **WHEN** the threshold is set and the node restarts
- **THEN** the node uses the configured value

#### Scenario: Out-of-range value is rejected

- **WHEN** a threshold outside the valid range is submitted
- **THEN** validation fails with a reason and nothing is persisted

#### Scenario: Roaming can be switched off

- **WHEN** the threshold is set to the disabled value
- **THEN** the node performs no signal monitoring and never roams

### Requirement: A node monitors its connected signal against the threshold

A node SHALL detect when the connected access point's averaged signal falls below the
configured threshold, and SHALL continue detecting subsequent crossings for as long as
it remains connected.

#### Scenario: Threshold crossing is detected

- **WHEN** the connected access point's averaged signal falls below the threshold
- **THEN** the node begins its roaming evaluation

#### Scenario: Detection survives the first event

- **WHEN** a threshold crossing has already been detected and acted upon, and the
  signal recovers and later falls below the threshold again
- **THEN** the node detects the second crossing as it did the first

### Requirement: A node relocates only to a meaningfully better access point

On detecting a threshold crossing, a node SHALL scan for access points advertising its
configured SSID and SHALL re-associate only with a candidate whose signal exceeds the
current access point's by a hysteresis margin. The margin SHALL exceed normal signal
fluctuation.

#### Scenario: A clearly better access point exists

- **WHEN** the scan finds an access point on the same SSID that is better than the
  current one by more than the margin
- **THEN** the node re-associates with it

#### Scenario: Only marginally different access points exist

- **WHEN** the scan finds access points whose signal differs from the current one by
  less than the margin
- **THEN** the node remains associated with its current access point

#### Scenario: No repeated switching between similar access points

- **WHEN** two access points have similar signal strength and their measured ordering
  fluctuates
- **THEN** the node does not re-associate on each fluctuation

### Requirement: A node never disconnects itself from the only access point in range

A signal below the threshold SHALL NOT by itself cause a node to leave its current
access point. A node SHALL remain associated unless it has identified a better
candidate.

#### Scenario: Weak signal, no alternative

- **WHEN** the connected signal is below the threshold and the scan finds no better
  access point on the same SSID
- **THEN** the node remains connected and continues operating

#### Scenario: Weak signal does not cause an outage

- **WHEN** a node in a distant location has only one reachable access point, below
  the threshold
- **THEN** the node stays on the network

### Requirement: Roaming does not needlessly interrupt playback

A node SHALL defer scanning and re-association while it is playing audio, unless its
audio path is already failing. A node SHALL limit how frequently it scans.

#### Scenario: Playing with a mediocre signal

- **WHEN** the signal falls below the threshold while the node is playing and the
  audio path is not failing
- **THEN** the node defers the scan and the re-association

#### Scenario: Playing with a failing audio path

- **WHEN** the signal is poor enough that the node's audio path is already failing
- **THEN** the node is permitted to scan and roam despite playing

#### Scenario: Deferred roam happens later

- **WHEN** a roam was deferred because the node was playing, and playback stops while
  the signal is still below the threshold
- **THEN** the node performs the roaming evaluation

#### Scenario: Scanning is rate-limited

- **WHEN** the signal hovers around the threshold, crossing it repeatedly
- **THEN** the node does not scan on every crossing

### Requirement: The association floor is not set by the roaming threshold

The minimum-RSSI setting SHALL control only the roaming trigger. It SHALL NOT be
applied as a floor below which the node refuses to associate.

#### Scenario: A node can still join a weak network

- **WHEN** the only reachable access point is weaker than the configured threshold
- **THEN** the node associates with it normally

#### Scenario: No fallback to the provisioning portal

- **WHEN** a node with a configured threshold boots where all access points are weaker
  than that threshold
- **THEN** the node joins the network rather than opening the captive portal
