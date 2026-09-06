## ADDED Requirements

### Requirement: The master reads a published firmware catalog

The master SHALL obtain the set of available firmware images from a published catalog
retrieved over an authenticated, certificate-validated connection. The catalog SHALL
describe, per board profile, each available version with its download location,
SHA-256 digest and size.

#### Scenario: Catalog lists available firmware

- **WHEN** the master retrieves the catalog
- **THEN** it reports the versions the catalog offers for each board profile

#### Scenario: Catalog is unreachable

- **WHEN** the catalog cannot be retrieved
- **THEN** previously cached images remain available for installation
- **AND** the failure does not prevent nodes from being updated to a cached version

#### Scenario: Malformed catalog

- **WHEN** the retrieved catalog cannot be parsed
- **THEN** the master retains its previous view of what is available rather than
  discarding it

### Requirement: The catalog retains older versions

The catalog SHALL offer more than one version per board profile, retaining at minimum
the most recent minor releases and every patch release of the current minor. A
published version SHALL remain downloadable for as long as the catalog lists it.

#### Scenario: Multiple versions are offered

- **WHEN** several versions have been released for a board profile
- **THEN** the catalog lists more than the newest one

#### Scenario: A listed version is downloadable

- **WHEN** the catalog lists a version
- **THEN** the image it names can be retrieved

#### Scenario: Publishing a release does not remove its predecessors

- **WHEN** a new version is published for a board profile
- **THEN** the versions the retention policy covers remain listed and downloadable

### Requirement: A node can be moved to an older version

The master SHALL allow an operator to install a version older than the one a node is
running, when that version is available.

#### Scenario: Downgrade after a bad release

- **WHEN** an operator selects an older available version for a node
- **THEN** the master offers it for installation as it would a newer one

#### Scenario: Downgrade needs no physical access

- **WHEN** a node is running firmware that works but is unwanted
- **THEN** it can be moved to an older version over the network

### Requirement: The master retains images the fleet is running

The master SHALL NOT discard a cached image that any known node is currently running.

#### Scenario: Running version is kept

- **WHEN** a cached image's version matches the version a node reports running
- **THEN** the master retains that image

#### Scenario: Cached images survive an unreachable origin

- **WHEN** the catalog origin is unreachable
- **THEN** previously cached images remain installable

### Requirement: The catalog location is configurable

The catalog URL SHALL be an operator-configurable setting with a default. The master
SHALL NOT depend on a single hard-coded origin.

#### Scenario: Operator points at a different catalog

- **WHEN** the catalog URL is set to another location serving a valid catalog
- **THEN** the master uses that catalog

#### Scenario: Default is used when unset

- **WHEN** no catalog URL is configured
- **THEN** the master uses its default

### Requirement: Downloaded images are verified against the catalog

The master SHALL verify a downloaded image's SHA-256 against the digest the catalog
records for it, and SHALL NOT retain or serve an image that fails verification.

#### Scenario: Download matches the catalog

- **WHEN** a downloaded image's digest matches its catalog entry
- **THEN** the master caches it and makes it available to nodes

#### Scenario: Download does not match

- **WHEN** a downloaded image's digest does not match its catalog entry
- **THEN** the master discards it and does not offer it for installation

### Requirement: An operator can upload a custom firmware image

The master SHALL accept a firmware image uploaded directly by the operator and make
it available for installation, without requiring it to appear in any catalog. The
upload path SHALL accept images of the size the firmware actually reaches.

#### Scenario: Custom image is accepted

- **WHEN** an operator uploads a valid application image
- **THEN** it becomes available for installation on nodes of its board profile

#### Scenario: Image size does not defeat upload

- **WHEN** an operator uploads an image of the size a current firmware build produces
- **THEN** the upload succeeds

#### Scenario: Invalid upload is rejected

- **WHEN** an uploaded file is not a valid application image
- **THEN** the master rejects it and offers nothing for installation

### Requirement: Image provenance is recorded and distinguishable

The master SHALL record whether each image came from the catalog or from an operator
upload, and SHALL keep the two distinguishable wherever images are reported.

#### Scenario: Provenance is reported

- **WHEN** the available images are listed
- **THEN** each is identified as catalog-sourced or operator-uploaded

#### Scenario: An upload does not impersonate a release

- **WHEN** an operator uploads an image whose version matches a catalog release
- **THEN** it is still reported as operator-uploaded

### Requirement: The master indexes images by board and version

For each image it holds, the master SHALL record the board profile, the version, the
byte length and the SHA-256 digest. The version SHALL be read from the image's
embedded application descriptor rather than inferred from its filename or taken from
the catalog entry.

#### Scenario: An image is indexed

- **WHEN** the master holds an application image
- **THEN** it reports the image's board, version, length and digest

#### Scenario: Metadata disagrees with image contents

- **WHEN** an image's filename or catalog entry implies a different version than the
  version embedded in the image
- **THEN** the master records the embedded version
- **AND** surfaces the disagreement rather than silently propagating it

#### Scenario: Unreadable or malformed image

- **WHEN** a held file is not a valid application image
- **THEN** the master omits it and the remaining images stay available

### Requirement: The master serves firmware images to nodes over HTTP

The master SHALL serve each indexed image over unauthenticated HTTP on its existing
HTTP listener, addressed by board profile and version. The response SHALL be the
exact image bytes whose digest the store recorded.

#### Scenario: A node fetches an image

- **WHEN** a client requests an indexed image by board profile and version
- **THEN** the master returns the image bytes
- **AND** the SHA-256 of the returned bytes equals the digest the store reported

#### Scenario: Unknown board or version

- **WHEN** a client requests an image for a board profile or version the store does
  not hold
- **THEN** the master responds with a not-found error and serves no bytes

### Requirement: Installing firmware does not depend on internet access

Installing a firmware image the master already holds SHALL NOT require either the
master or the node to reach any host outside the local network. A node SHALL NOT need
a route off the local network to be updated.

#### Scenario: Offline installation

- **WHEN** the installation has no internet connectivity and the master already holds
  an image
- **THEN** a node can still fetch that image from the master and install it

#### Scenario: One download serves many nodes

- **WHEN** several nodes of the same board profile are updated to the same version
- **THEN** the master retrieves the image from its source once
