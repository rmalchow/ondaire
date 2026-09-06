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

### Requirement: The master records each node's firmware identity

The master SHALL parse the `ver` and `board` TXT keys into the discovered peer record
and SHALL expose both through its node-facing API. A node advertising neither key
SHALL remain fully usable, with its firmware identity reported as unknown.

#### Scenario: Identity is surfaced

- **WHEN** the master has discovered a node advertising `ver` and `board`
- **THEN** the node's API representation reports both values

#### Scenario: Legacy node without the keys

- **WHEN** the master discovers a node whose advert carries neither `ver` nor `board`
- **THEN** the node is discovered, assignable and playable as before
- **AND** its firmware version and board are reported as unknown rather than as an
  error
