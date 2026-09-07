## ADDED Requirements

### Requirement: Prime catch-up is paced on both UDP and TCP
The source server SHALL pace prime (catch-up) frame delivery to a (re)joining subscriber at the same rate on both UDP and TCP transports, so neither transport can dump its full catch-up backlog onto the link at once.

#### Scenario: TCP subscriber catching up after (re)join
- **WHEN** the source server primes a TCP subscriber with buffered ring frames
- **THEN** frames are written at the paced interval rather than back-to-back

#### Scenario: UDP subscriber catching up after (re)join
- **WHEN** the source server primes a UDP subscriber with buffered ring frames
- **THEN** frames continue to be sent at the existing paced interval (unchanged behavior)

### Requirement: Prime catch-up abandons to the live edge when a subscriber can't keep up
The source server SHALL detect when a subscriber's prime catch-up has fallen behind realtime (cumulative elapsed time exceeds the cumulative playtime of frames sent) or has exceeded a bounded number of catch-up rounds, and in either case SHALL stop priming and re-admit the subscriber to live fan-out rather than continuing to send catch-up data.

#### Scenario: Subscriber link too slow to catch up
- **WHEN** a subscriber's cumulative prime send time exceeds the cumulative playtime of frames already sent
- **THEN** the server abandons catch-up, re-admits the subscriber to live fan-out, and logs the abandonment

#### Scenario: Catch-up round count exceeds the hard backstop
- **WHEN** prime catch-up reaches its maximum round count without converging
- **THEN** the server abandons catch-up and re-admits the subscriber to live fan-out

#### Scenario: Healthy link completes catch-up normally
- **WHEN** a subscriber's link keeps pace with the paced catch-up send rate
- **THEN** catch-up converges to the live edge within a small number of rounds, without tripping the realtime or round-count backstops
