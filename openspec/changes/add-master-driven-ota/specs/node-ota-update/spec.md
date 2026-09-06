## ADDED Requirements

### Requirement: A node accepts an authenticated firmware update order

A node SHALL begin an update only in response to an authenticated request naming the
image location, its SHA-256 digest, its length, and the board profile it was built
for. An unauthenticated request SHALL NOT start an update.

#### Scenario: A node receives an authenticated update order

- **WHEN** an authenticated update request names an image for this node
- **THEN** the node begins the update procedure for that image

#### Scenario: Unauthenticated order is refused

- **WHEN** an update is requested without valid credentials
- **THEN** no update begins and no image bytes are transferred

### Requirement: The order is acknowledged before the update runs

A node SHALL answer an update request immediately, distinguishing acceptance from
each refusal reason, without waiting for the transfer to complete.

#### Scenario: Caller learns the order was accepted

- **WHEN** a node accepts an update order
- **THEN** the caller receives acceptance while the update is still in progress

#### Scenario: Repeat order while updating

- **WHEN** a node receives an update order for the digest it is already downloading
- **THEN** the in-progress download continues uninterrupted and no second download
  starts

#### Scenario: Order for the running firmware

- **WHEN** a node receives an update order whose digest matches the firmware it is
  running
- **THEN** the node performs no update and reports that it is already running it

### Requirement: A node refuses an image built for a different board

Before transferring any image bytes, a node SHALL compare the board profile in the
update order against its own compiled-in board profile and SHALL abort the update
on mismatch. A node SHALL additionally reject an image whose embedded descriptor does
not match its own chip target.

#### Scenario: Wrong board profile

- **WHEN** a node built for `esp32s3-amped` receives an update order naming board
  `esp32s3-hifi`
- **THEN** the node aborts before opening the image URL
- **AND** reports the failure reason as a board mismatch

#### Scenario: Wrong chip target

- **WHEN** a node receives an image whose embedded descriptor names a different chip
  target
- **THEN** the node aborts the update and leaves its boot partition unchanged

### Requirement: A node verifies image integrity before committing

A node SHALL write the image only to the OTA slot it is not currently running from,
SHALL compute the SHA-256 of the received bytes, and SHALL make the new slot bootable
only if both that digest and the received byte count match the values in the update
order.

#### Scenario: Digest mismatch

- **WHEN** the received image's SHA-256 differs from the digest in the command
- **THEN** the node does not change its boot partition
- **AND** reports the failure reason as a digest mismatch

#### Scenario: Truncated transfer

- **WHEN** the connection closes before the stated image length has been received
- **THEN** the node does not change its boot partition and reports a failure

#### Scenario: Running firmware is never overwritten

- **WHEN** an update fails at any stage
- **THEN** the node continues running the firmware it was running before the update
  began

### Requirement: A node does not interrupt playback to update

A node that is playing audio SHALL reject an update order and report the reason. A node
that begins playing while an update is downloading SHALL complete the download but
SHALL defer the reboot until playback stops or until a bounded wait elapses.

#### Scenario: Update requested during playback

- **WHEN** a node that is playing receives an update order
- **THEN** the node does not download the image
- **AND** reports the failure reason as playing

#### Scenario: Playback starts mid-download

- **WHEN** playback begins while an image is downloading
- **THEN** the download completes and the node enters a pending-reboot state without
  rebooting

#### Scenario: Deferred reboot applies when idle

- **WHEN** a node is in the pending-reboot state and playback stops
- **THEN** the node reboots into the newly installed image

### Requirement: A node transferring firmware does not starve the audio path

The transfer SHALL run at a lower scheduling priority than the audio and control
paths and SHALL be paced rather than consuming the link as fast as it allows.

#### Scenario: Transfer alongside a stream

- **WHEN** an image is downloading on a node that is also receiving an audio stream
- **THEN** the audio path continues to meet its deadlines

### Requirement: A node that cannot rejoin the network after an update rolls back

A newly installed image SHALL be treated as unverified until the node has associated
to Wi-Fi, obtained an IP address, and re-registered its mDNS advert. If the node
resets before reaching that point, it SHALL boot the previously installed firmware
instead.

#### Scenario: New firmware cannot join Wi-Fi

- **WHEN** a node boots newly installed firmware that never obtains an IP address
- **AND** the node subsequently resets
- **THEN** the bootloader starts the previously installed firmware
- **AND** the node returns to the network advertising its previous version

#### Scenario: New firmware rejoins successfully

- **WHEN** newly installed firmware associates, obtains an IP and registers its mDNS
  advert
- **THEN** the image is marked valid and subsequent resets keep booting it

#### Scenario: Recovery needs no physical access

- **WHEN** an update is rolled back
- **THEN** the node is reachable and controllable over the network without any USB
  connection

### Requirement: A node reports update progress and outcome

A node SHALL report its current update phase and, while transferring, its progress,
through the existing `STATUS` telemetry. A failed update SHALL report a
machine-readable reason distinguishing at least board mismatch, digest mismatch,
transfer failure, insufficient space, and playing.

#### Scenario: Progress is observable

- **WHEN** a node is downloading an image
- **THEN** its `STATUS` reports the downloading phase and a progress value

#### Scenario: Failure reason is observable

- **WHEN** an update fails
- **THEN** the node's `STATUS` reports the failed phase together with the reason

### Requirement: The extended STATUS payload stays backward compatible

The `STATUS` extension carrying update phase and progress SHALL be appended after the
existing fields, and decoders SHALL treat the previous payload length as a valid
minimum, reading the new fields only when present.

#### Scenario: New master, old node

- **WHEN** a master that understands the extended payload receives a shorter `STATUS`
  from older firmware
- **THEN** it decodes the fields that are present and reports the update phase as
  unknown

#### Scenario: Old master, new node

- **WHEN** a master that predates the extension receives the longer `STATUS`
- **THEN** it decodes the fields it knows and ignores the trailing bytes
