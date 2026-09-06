## ADDED Requirements

### Requirement: The operator can see which nodes are out of date

The master SHALL report, for each playback node, the firmware version it is running,
its board profile, and whether the store holds a newer image for that board.

#### Scenario: An update is available

- **WHEN** the store holds an image for a node's board whose version differs from the
  version the node reports
- **THEN** the node is reported as having an update available, naming that version

#### Scenario: No image for the board

- **WHEN** the store holds no image for a node's board profile
- **THEN** the node is reported as having no update available, and this is
  distinguishable from being up to date

#### Scenario: Node identity unknown

- **WHEN** a node reports neither a version nor a board profile
- **THEN** it is reported as not updatable rather than as out of date

### Requirement: The operator triggers updates explicitly

An update SHALL occur only in response to an explicit operator request. The master
SHALL NOT update a node on a schedule, at startup, or on discovering a newer image.

#### Scenario: Newer image appears

- **WHEN** a newer image is added to the store
- **THEN** no node is updated until an operator requests it

#### Scenario: Single node update

- **WHEN** the operator requests an update for one node
- **THEN** the master sends the update order to that node only

### Requirement: The master delivers the update order reliably enough to be inert on failure

The master SHALL make a bounded number of attempts to deliver an update order. If
delivery fails, no update SHALL occur and the node's reported firmware version SHALL
be unchanged.

#### Scenario: Order is lost

- **WHEN** every delivery attempt for an update order is lost
- **THEN** the node continues running its previous firmware
- **AND** the operator can issue the request again

### Requirement: The operator can observe an update in progress and its outcome

The master SHALL surface each node's update phase, transfer progress, and failure
reason where one applies.

#### Scenario: Progress is visible

- **WHEN** a node is transferring an image
- **THEN** the operator interface shows that node as updating, with progress

#### Scenario: Rejection is explained

- **WHEN** a node rejects an update because it is playing
- **THEN** the operator interface reports that reason rather than a generic failure

#### Scenario: Rollback is visible

- **WHEN** a node rolls back after a failed update and rejoins on its previous
  version
- **THEN** the operator interface reflects that the node is running the previous
  version and that the update did not take effect

### Requirement: Firmware is updated one node at a time

An update request SHALL target exactly one node. The master SHALL NOT provide an
operation that updates several nodes from a single request.

#### Scenario: One node per request

- **WHEN** an update is requested
- **THEN** it names a single node

#### Scenario: No fleet-wide update

- **WHEN** several nodes are out of date
- **THEN** each is updated by its own request, and no operation updates them together
