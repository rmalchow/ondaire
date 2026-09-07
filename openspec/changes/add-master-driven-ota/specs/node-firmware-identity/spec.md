## ADDED Requirements

### Requirement: Playback nodes advertise their firmware version

Every playback node SHALL advertise the version of the firmware it is currently
running in the `ver` TXT key of its mDNS service advert. ESP32 nodes SHALL take that
value from the running application's embedded descriptor, not from a separately
maintained constant.

#### Scenario: Node advertises its running version

- **WHEN** an ESP32 playback node registers its `_ondaire._tcp` mDNS service
- **THEN** the advert includes a `ver` TXT key holding the running application's
  version string

#### Scenario: Version survives an update

- **WHEN** a node reboots into a different firmware version
- **THEN** its next mDNS advert carries the new version, without any stored
  configuration having been changed

### Requirement: Playback nodes advertise their board profile

An ESP32 playback node SHALL advertise the board profile it was built for in the
`board` TXT key of its mDNS advert. The value SHALL be the build-system board
identifier (for example `esp32s3-amped`), which is the key used to select a firmware
image — not the node's display name and not its human-facing board label.

#### Scenario: Board profile is advertised

- **WHEN** a node built for the `esp32s3-amped` profile registers its mDNS service
- **THEN** the advert includes `board=esp32s3-amped`

#### Scenario: Board profile is distinct from the display name

- **WHEN** an operator renames a node
- **THEN** the `board` TXT value is unchanged

### Requirement: Playback nodes advertise that they can be updated over the air

A playback node whose firmware implements the update order SHALL advertise the `ota`
TXT key with the value `1` in its `_ondaire._tcp` service advert. Firmware that does
not implement the update order SHALL NOT advertise the key. The key SHALL be a
positive declaration of capability: absence, an empty value, or any other value SHALL
mean not updatable.

#### Scenario: Capable node declares itself

- **WHEN** a node running firmware that implements the update order registers its
  mDNS service
- **THEN** the advert includes `ota=1`

#### Scenario: Pre-OTA firmware declares nothing

- **WHEN** a node runs firmware predating the update order
- **THEN** its advert carries no `ota` key

#### Scenario: Capability is not inferred from the version

- **WHEN** a node advertises `ver` and `board` but no `ota` key
- **THEN** it is treated as not updatable, regardless of what version it names

### Requirement: The master records each node's firmware identity

The master SHALL parse the `ver`, `board` and `ota` TXT keys into the discovered peer
record and SHALL expose all three through its node-facing API. A node not advertising
them SHALL remain fully usable, with its firmware identity reported as unknown and its
update capability as absent.

#### Scenario: Identity is surfaced

- **WHEN** the master has discovered a node advertising `ver`, `board` and `ota=1`
- **THEN** the node's API representation reports the version, the board profile, and
  that the node can be updated over the air

#### Scenario: Legacy node without the keys

- **WHEN** the master discovers a node whose advert carries none of `ver`, `board` or
  `ota`
- **THEN** the node is discovered, assignable and playable as before
- **AND** its firmware version and board are reported as unknown rather than as an
  error
- **AND** it is reported as not updatable
