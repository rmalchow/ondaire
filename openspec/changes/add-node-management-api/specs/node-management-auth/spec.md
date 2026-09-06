## ADDED Requirements

### Requirement: Every node holds a per-node management credential

A playback node SHALL store a management credential that is unique to that node. The
credential SHALL be required by node configuration validation, so that no write path
can persist a configuration without one.

#### Scenario: Configuration without a credential is rejected

- **WHEN** a configuration with an empty management credential is submitted over any
  transport
- **THEN** validation fails with a reason naming the missing credential
- **AND** nothing is persisted

#### Scenario: Credential is unique per node

- **WHEN** two nodes are provisioned
- **THEN** the credential accepted by one does not authenticate against the other

### Requirement: Trivially weak credentials are rejected

A node SHALL reject a management credential shorter than a defined minimum length.

#### Scenario: Too-short credential

- **WHEN** a credential below the minimum length is submitted
- **THEN** validation fails with a reason naming the length requirement

### Requirement: A node without a credential exposes no management surface

A node with no management credential configured SHALL NOT start its management HTTP
server. The management surface SHALL NOT be reachable in an unauthenticated state at
any point, including before first configuration.

#### Scenario: Unconfigured node

- **WHEN** a node with no stored credential joins the network
- **THEN** no management HTTP service accepts connections
- **AND** the node otherwise operates normally as a playback node

#### Scenario: Credential configured later

- **WHEN** a credential is set over USB on a node that had none, and the node restarts
- **THEN** the management service becomes available and requires authentication

### Requirement: The credential is stored only as a salted, iterated hash

A node SHALL store its management credential as a salted, iterated hash with a
per-node salt. The node SHALL NOT store the credential in plaintext or in any form
that authenticates without a guess of the credential.

#### Scenario: Stored form is not password-equivalent

- **WHEN** the node's stored credential material is read directly from persistent
  storage
- **THEN** it cannot be presented to authenticate a request

#### Scenario: Salt is per node

- **WHEN** two nodes are configured with the same credential
- **THEN** their stored hashes differ

### Requirement: The node enforces the strength of the hashing parameters

A node SHALL reject stored-credential parameters weaker than its own minimum work
factor, rather than accepting parameters supplied by a client.

#### Scenario: Weak parameters are refused

- **WHEN** a credential change supplies a work factor below the node's minimum
- **THEN** the node rejects the change and the stored credential is unchanged

### Requirement: The credential can be changed over the network by proving the current one

A node SHALL accept a credential change that is authenticated with the current
credential and carries the new credential already hashed, with its salt and hashing
parameters. The node SHALL NOT accept a new credential supplied as plaintext over the
management API.

#### Scenario: Authenticated rotation

- **WHEN** a request authenticated with the current credential supplies a new salt and
  hash meeting the node's minimum work factor
- **THEN** the node stores them and subsequent requests authenticate with the new
  credential

#### Scenario: Wrong current credential

- **WHEN** a credential change is not authenticated with the current credential
- **THEN** the node rejects it and the stored credential is unchanged

#### Scenario: Plaintext new credential is refused

- **WHEN** a credential change supplies the new credential as plaintext
- **THEN** the node rejects the request

#### Scenario: Credential is never returned

- **WHEN** the configuration is read over the management API or the USB console
- **THEN** the response contains no representation of the credential from which it
  could be recovered
- **AND** the response indicates whether a credential is configured

### Requirement: The first credential and a forgotten one require physical access

A node SHALL accept an initial credential, and a replacement for a forgotten one, only
over the USB console or the captive portal, since neither can be authenticated with a
current credential.

#### Scenario: Initial credential set over USB

- **WHEN** a credential is set over the USB console on a node that has none
- **THEN** it is persisted and takes effect for subsequent management requests

#### Scenario: Forgotten credential replaced over USB

- **WHEN** a credential is set over the USB console on a node whose current credential
  is unknown
- **THEN** it replaces the stored credential

### Requirement: Physical access remains the recovery path

The USB console SHALL remain available without authentication, and SHALL be able to
reset a forgotten management credential.

#### Scenario: Forgotten credential

- **WHEN** the operator connects over USB to a node whose credential is unknown
- **THEN** the console responds without authentication
- **AND** a new credential can be set

### Requirement: Failed authentication is delayed

A node SHALL impose a delay before responding to a failed authentication attempt. A
node SHALL NOT permanently lock out a client after repeated failures.

#### Scenario: Repeated failures are slowed

- **WHEN** authentication fails repeatedly
- **THEN** each failed response is delayed
- **AND** a subsequent request presenting correct credentials still succeeds
