## ADDED Requirements

### Requirement: A node on the network serves a management API

A node that has joined the network SHALL serve an HTTP management API for as long as
it is on the network, and SHALL advertise its management port over mDNS. This is
distinct from the captive portal, which serves only while the node is unprovisioned
or has failed to obtain an address.

#### Scenario: API available while operating

- **WHEN** a node is on the network and playing audio
- **THEN** the management API accepts requests

#### Scenario: Management port is discoverable

- **WHEN** a node advertises itself over mDNS
- **THEN** the advert includes the management HTTP port

#### Scenario: Portal and management server do not run together

- **WHEN** the node is serving the captive portal
- **THEN** the management server is not running, and vice versa

### Requirement: Firmware operations require authentication; configuration does not

The management API SHALL require authentication for installing firmware and for
changing the management credential. It SHALL NOT require authentication for reading
configuration, writing configuration, or rebooting, which sit at the same trust level
as the node's existing unauthenticated control plane.

#### Scenario: Unauthenticated update trigger

- **WHEN** a firmware update is requested without credentials
- **THEN** the node rejects it and no update begins

#### Scenario: Unauthenticated credential change

- **WHEN** a credential change is requested without the current credential
- **THEN** the node rejects it and the stored credential is unchanged

#### Scenario: Unauthenticated read

- **WHEN** the configuration is requested without credentials
- **THEN** the node returns it, excluding the Wi-Fi password and any recoverable form
  of the management credential

#### Scenario: Unauthenticated configuration change

- **WHEN** a valid configuration change is submitted without credentials
- **THEN** it is applied

### Requirement: The API and the USB console share one configuration model

The management API SHALL operate on the same configuration fields, with the same
validation, as the USB console. A field settable over one transport SHALL be settable
over the other, except the management credential, which is USB- and portal-only.

#### Scenario: Same validation both ways

- **WHEN** a configuration value that the USB console rejects is submitted over the
  management API
- **THEN** it is rejected with the same reason

#### Scenario: Round trip

- **WHEN** a value is set over the management API and then read over the USB console
- **THEN** the console reports the value that was set

### Requirement: The API supports reading configuration, writing configuration, and rebooting

The management API SHALL expose reading the node's configuration, writing it,
and rebooting the node.

#### Scenario: Read configuration

- **WHEN** a client reads the configuration
- **THEN** the node returns its current configuration, excluding the management
  credential and the Wi-Fi password

#### Scenario: Write configuration

- **WHEN** a client writes a valid configuration change
- **THEN** the change is validated, persisted, and reflected in a subsequent read

#### Scenario: Reboot

- **WHEN** a client requests a reboot
- **THEN** the node acknowledges the request and then restarts

### Requirement: A Wi-Fi change made over the network reverts if it does not work

A configuration change that alters the node's Wi-Fi credentials SHALL be applied
provisionally. The node SHALL retain the new credentials only after it has proven it
can reach the network with them, and SHALL otherwise return to the previous
credentials without operator intervention.

#### Scenario: New credentials work

- **WHEN** a node applies new Wi-Fi credentials and successfully rejoins the network
- **THEN** the new credentials are retained across subsequent reboots

#### Scenario: New credentials do not work

- **WHEN** a node applies new Wi-Fi credentials and cannot reach the network with them
- **THEN** the node returns to its previous credentials and rejoins the network

#### Scenario: Recovery needs no physical access

- **WHEN** a Wi-Fi change made over the management API fails
- **THEN** the node becomes reachable again over the network without a USB connection

### Requirement: The API can trigger a firmware update

The management API SHALL accept an authenticated request to install a firmware image,
carrying the image location, its digest, its length, and the board profile it was
built for. The node SHALL answer immediately, distinguishing acceptance from each
refusal reason, without waiting for the update to complete.

#### Scenario: Update accepted

- **WHEN** an authenticated update request names an image valid for this node and the
  node is idle
- **THEN** the node responds that the update was accepted and begins it

#### Scenario: Refusal is specific

- **WHEN** an update request is refused because the node is playing, because the board
  profile does not match, or because the request is unauthenticated
- **THEN** the response distinguishes which of those applies

#### Scenario: Caller learns the outcome of the request

- **WHEN** a client triggers an update
- **THEN** it learns from the response whether the node accepted the order, rather
  than having to infer it
