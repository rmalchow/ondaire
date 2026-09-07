## ADDED Requirements

### Requirement: A node may hold a per-node management credential

A playback node MAY store a management credential, which SHALL be unique to that
node. The credential gates firmware installation and its own replacement, and
nothing else. Configuration validation SHALL NOT require one.

#### Scenario: Configuration without a credential is accepted

- **WHEN** a configuration is submitted on a node with no management credential
- **THEN** it validates and persists like any other

#### Scenario: Credential is unique per node

- **WHEN** two nodes are given credentials
- **THEN** the credential accepted by one does not authenticate against the other

### Requirement: Trivially weak credentials are rejected

A node SHALL reject a management credential shorter than a defined minimum length.

#### Scenario: Too-short credential

- **WHEN** a credential below the minimum length is submitted
- **THEN** validation fails with a reason naming the length requirement

### Requirement: A node without a credential cannot be updated over the network

A node with no management credential configured SHALL refuse every firmware
installation request, and SHALL report the absence of a credential distinguishably
from a rejected one. It SHALL otherwise serve its management API normally.

#### Scenario: Node with no credential

- **WHEN** a node with no stored credential joins the network
- **THEN** its configuration can be read, written and its reboot requested
- **AND** every firmware installation request is refused

#### Scenario: Absence is distinguishable from rejection

- **WHEN** a firmware installation is requested against a node with no credential
- **THEN** the refusal identifies that no credential is configured, rather than
  presenting an authentication challenge

#### Scenario: Credential configured later

- **WHEN** a credential is set over USB on a node that had none
- **THEN** firmware installation becomes available to a request presenting it

### Requirement: A node with no credential opens its setup portal at boot

A node that has Wi-Fi credentials but no management credential SHALL open its captive
setup portal at boot rather than entering normal operation, so that a credential can
be set without physical access to the node's USB port. The portal SHALL pre-fill the
network the node already knows.

#### Scenario: Upgraded from firmware predating over-the-air updates

- **WHEN** a node with working Wi-Fi credentials and no management credential boots
- **THEN** it opens its setup portal
- **AND** the portal's network field is pre-filled with the node's current network

#### Scenario: Credential present

- **WHEN** a node with both Wi-Fi and management credentials boots
- **THEN** it joins the network and operates normally, with no portal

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
current credential. In particular a node SHALL NOT accept a credential through its
unauthenticated configuration route, which would let anyone reachable on the network
claim an unclaimed node and thereby gain the right to install firmware on it.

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
