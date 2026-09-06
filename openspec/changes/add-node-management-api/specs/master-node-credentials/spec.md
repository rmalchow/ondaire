## ADDED Requirements

### Requirement: The master does not persist node credentials

The master SHALL NOT store node management credentials. A credential SHALL be supplied
by the operator as part of the request that needs it, and retained no longer than that
operation requires.

#### Scenario: No credential is persisted

- **WHEN** an operator supplies a node credential to perform an operation
- **THEN** the credential is not written to persistent storage

#### Scenario: Credential is required per operation

- **WHEN** an operation requiring node authentication is requested without a credential
- **THEN** the master reports that a credential is required rather than attempting an
  unauthenticated request

### Requirement: Credentials are not exposed

The master SHALL NOT return node management credentials through its API, and SHALL NOT
write them to logs.

#### Scenario: Credentials absent from API responses

- **WHEN** node information is requested from the master's API
- **THEN** no response field contains a node's management credential

#### Scenario: Credentials absent from logs

- **WHEN** the master authenticates to a node, successfully or not
- **THEN** no log record contains the credential

### Requirement: The master authenticates to nodes on the operator's behalf

The master SHALL present the supplied credential when making a management request, and
SHALL report an authentication failure distinguishably from other failures.

#### Scenario: Authenticated request succeeds

- **WHEN** the master makes a management request with a credential the node accepts
- **THEN** the request is performed

#### Scenario: Wrong credential is distinguishable

- **WHEN** a management request fails because the node rejected the credential
- **THEN** the failure is reported as an authentication failure, distinct from the node
  being unreachable
