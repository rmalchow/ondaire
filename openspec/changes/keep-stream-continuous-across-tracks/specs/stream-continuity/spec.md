## ADDED Requirements

### Requirement: A track boundary within one source keeps the stream

The master SHALL keep the same stream generation when the source it is playing moves from one
track to the next, whether the move is automatic (end of track) or user-initiated (skip, play an
upcoming queue item now, play a file while the file queue is running). Audio already released
for the previous track SHALL play out on the speakers, and the next track SHALL follow it in the
same stream.

#### Scenario: File queue advances at end of track

- **WHEN** the current file in the play queue ends and another item is queued
- **THEN** the next item plays in the same stream generation and speakers do not re-subscribe

#### Scenario: File queue skip

- **WHEN** the user skips to the next queued item, promotes an upcoming item, or plays a file
  while the file queue is running
- **THEN** the new item plays in the same stream generation and speakers do not re-subscribe

#### Scenario: Spotify track change

- **WHEN** a Spotify endpoint is streaming and its controller moves to another track (end of
  track, skip, or picking a track from the playlist)
- **THEN** the master keeps the running stream generation and only updates the now-playing
  metadata and position

### Requirement: The stream stays on schedule across stalls

The master SHALL release frames according to elapsed master-clock time, not according to the
number of release ticks it processed. After any delay in producing frames (a slow file open, a
source underflow, a scheduling hiccup), the master SHALL return to the schedule the clock
dictates, so a delay never leaves a lasting offset between frame timestamps and release time.
When the delay exceeded the speakers' headroom, the master SHALL drop the frames that can no
longer arrive in time rather than start a new stream generation.

#### Scenario: Repeated skips do not accumulate lag

- **WHEN** the user skips many times in a row on the file queue, each skip opening a slow file
- **THEN** after each skip frames are again released with the full configured lead ahead of
  their timestamp, and no audible dropouts accumulate

#### Scenario: Live source underflow does not accumulate lag

- **WHEN** a live source (Spotify) delivers no audio for a while and then resumes
- **THEN** the stream carries silence during the gap and afterwards is released on schedule

### Requirement: Opening the next item does not block the stream

The master SHALL open the next queue item, and the target of a skip, without blocking frame
release. Until the new item is ready the current item SHALL continue to play (for a skip) or
silence SHALL be released (when the current item has already ended).

#### Scenario: Slow file at a track boundary

- **WHEN** opening the next queued file takes longer than one frame period
- **THEN** frame release continues uninterrupted and the next file starts as soon as it is open

#### Scenario: Unplayable next item

- **WHEN** the next queued item cannot be opened
- **THEN** it is skipped and the item after it plays, in the same stream generation

### Requirement: A brief Spotify stop is absorbed

When a Spotify endpoint that is streaming reports paused or stopped, the master SHALL keep the
stream for a grace period, releasing silence. If the same endpoint reports playing again within
the grace period, the master SHALL continue in the same stream generation. If it does not, the
master SHALL stop the stream as it does today.

#### Scenario: Stop followed by play on the same endpoint

- **WHEN** the streaming Spotify endpoint reports paused and reports playing again within the
  grace period
- **THEN** the stream generation is unchanged

#### Scenario: Real pause on the phone

- **WHEN** the streaming Spotify endpoint reports paused and does not report playing within the
  grace period
- **THEN** speakers are silent from the moment of the pause and the stream is stopped when the
  grace period ends

#### Scenario: Source switched during the grace period

- **WHEN** the user selects another source or presses Stop in ondaire during the grace period
- **THEN** the pending stop is cancelled and the user's action takes effect as it does today

### Requirement: User-initiated source changes replace the stream

The master SHALL start a new stream generation when the user selects a different source,
re-selects a non-queue source (for example the same radio station), presses Stop then Play,
seeks, resumes from pause, or when playback moves from one Spotify endpoint to another.

#### Scenario: Re-selecting a radio station reconnects it

- **WHEN** an http stream is playing and the user plays the same URL again
- **THEN** the source is reopened in a new stream generation

#### Scenario: Switching Spotify endpoints

- **WHEN** Spotify endpoint A is streaming and endpoint B starts playing
- **THEN** the stream for A is stopped and a new stream generation is started for B
