# TrackFlights

TrackFlights is the unified Go web application for the SDR flight tracker and
DWARF object-tracking workflows. The current implementation establishes the
server, embedded React UI, settings store, job model, and migrated SDR core
packages.

## Run

```sh
make run
```

Open the URL in the startup log. The default is `http://127.0.0.1:8080/`.
Runtime data defaults to `./data`. Set `TRACKFLIGHTS_DATA_ROOT` to use another location.

To stop TrackFlights from the server machine, select **Shut down backend** in
the sidebar and confirm. Running jobs are canceled before the backend exits.

The service intentionally starts without SDR or DWARF hardware. `POST
/api/v1/flights/frames` accepts a JSON object with a `frame` field containing
one `rtl_adsb` `*HEX;` frame, which supports fixture-driven development.

## DWARF 3 nearest-plane capture

Build the OpenCV worker with `make build-tracking`. Install `curl` with FTP support
and `ffprobe` on the backend. Run `make run-local` for a local SDR or use the
receiver callback setup below. Open **DWARF camera** and save the camera host.

**Tracking sounds** is on by default under **Nearest plane**. The tab that
starts tracking plays a low boing every three seconds while searching or
aiming. Once the DWARF confirms airplane lock or starts recording, a higher
boing plays every second. You can switch to the flight map and keep listening.
Uncheck **Tracking sounds** to mute it. After reloading the page during a run,
check the option again to enable audio in that tab.

On the live **Flight map**, a green **Camera ray** runs from the DWARF site
to a ring at the predicted aim point, including the configured aim-ahead
time. The legend shows the aircraft, azimuth, elevation and slant range.
During recording the ray and ring flash red once a second and the legend
shows **REC**. The ray disappears when the target expires or tracking stops.

**Predicted aim point** shows where the camera expects the aircraft to be
after the age of the last fix plus **Aim ahead** (default 0.5 seconds).
The app uses the aircraft's reported ground track and speed, or estimates
them from two local positions taken 1 to 10 seconds apart. It also accounts
for reported climb or descent. The measured trail stays unchanged.

**Max recording fix age** defaults to 3 seconds for both position and
altitude. With a reliable motion estimate and a working SDR, the mount
can keep searching until **Max search fix age** (default 10 seconds from
the older measurement). Set it to 0 to disable the extra search time.
**Search only** means the mount can aim but requires fresh data to start
or continue recording. A turn or speed change can make the estimate drift.

**Aircraft in target order** appears at the top of **DWARF camera** while
tracking runs. Fresh local aircraft rank ahead of search-only estimates.
Each group is ordered by predicted current slant range, nearest first.
Each aircraft shows its ICAO address plus the callsign and
registration when available. Registration lookups are for display only.
A tie favors the current target and then the lowest ICAO identifier.
The camera waits if another candidate in the same group is within 3° of the first. The
**Camera decision** column explains the current action and why other
aircraft are waiting or excluded. Unranked rows include incomplete, stale,
ground and out-of-range reports. Aircraft seen only on the map appear last
and cannot steer the camera.

### Automatic motor calibration

Under **DWARF camera → Nearest plane**, confirm **Full rotation and tilt are clear**
and select **Calibrate motors**. This works indoors without SDR or a sky view.
Homing may sweep beyond the configured tracking limits. Keep cables, filters
and other obstructions clear and avoid any path across the Sun.

TrackFlights checks both motor references. It homes only axes reporting
`-14520`, pitch first, then rotation. It waits up to 35 seconds per axis for
completion and verifies two stable position readings. **Stop calibration**
requests a motor stop. If the connection drops, check the device directly.
The routine uses motor commands and takes no pictures.

When starting tracking with **Use calibrated motor readings**, the same check
and automatic homing run if full travel was confirmed for this start. Without
that confirmation, missing references block motor-based tracking. Homing is
never triggered by opening the page, taking a snapshot or running a stationary
test. Mechanical references alone cannot determine true north or level.

To run the supervised hardware check twice and verify the second pass skips
homing, set `TRACKFLIGHTS_TEST_HOME_MOTORS` to the camera host and run
`go test -count=1 -run TestMotorHomingHardware -v ./internal/dwarf`.

### Automatic true north and elevation alignment

#### Joystick and landmark alignment

Use a distant, stationary feature with known coordinates, such as a building
across the water. This mode needs FFmpeg. It works
without SDR traffic or stars.

After you save a centered landmark, the next startup offers **Use saved
positioning**, **New positioning** or **Later**. The choice does not move
the camera. You can reopen it from **Review saved positioning** on the
DWARF camera page. Reuse requires the same camera host and site, an
unchanged mount and an alignment less than 24 hours old. Choose new
positioning after moving, restarting or rehoming the DWARF. This clears
the alignment and keeps both sets of coordinates and heights.

TrackFlights stores the camera and target positions locally in
`config/dwarf-positioning.json` under the data root. Opening a new wide
preview saves the positions and starts a fresh alignment. Calculating a
bearing also saves these inputs when there is no completed alignment.
**Save centered landmark** and **Save and raise** store the measured
motor directions, true north and elevation offsets after success.

1. Level the base in alt-azimuth mode. Check the camera latitude, longitude
   and lens altitude in **DWARF camera → Target a landmark**. Roughly point toward
   the landmark and keep the path clear and well away from the Sun. The app
   checks the landmark direction, but cannot know the initial camera direction.
2. Under **Target building**, enter the latitude, longitude
   and altitude of the exact feature to center, using the same height datum
   as the camera. Use 0 m for a sea-level waterline. For a lake, enter its
   surface altitude. For a roof, include its height above the water.
   Optional defaults come from `dwarf.landmark` in the local settings
   file. Enter `latitude` and `longitude` in degrees and `height` in meters.
   You can edit the values in the form for each session.
   **Calculate bearing** works offline without moving or connecting to the
   camera.
3. Confirm the site and level base. Check that the full rotation and tilt
   path is clear and away from the Sun, then select **Open wide preview**.
   Keep the preview open and supervise the mount. Once the live feed is
   visible, the app checks both motor references. It homes only axes that
   report a missing reference (−14520), pitch first if both need it.
   Homing can reach the mechanical limits and change the camera's aim.
   The app verifies both readings before continuing. If calibration fails
   or the preview is lost, startup stops.

   The app then checks base clearance before raising the lenses. It tests
   0.30° on each side and returns to the original angle. If the rotation
   motor explicitly reports a position warning or limit on a probe, the
   app verifies that the mount stopped, moves 3° inward from the original
   angle and checks both sides again. This leaves extra room without
   sweeping to the stops to find the exact midpoint. A second limit,
   unexpected movement, lost preview or missing feedback stops the check.
   The result describes clearance at startup only.

   When a horizontal reference is configured for this camera, **Raise
   the lenses to approximate horizontal** is checked by default. The
   app then lifts the pitch axis up to 75° in
   segments of at most 3° at 2°/s, checking both motor readings. It
   leaves higher positions alone. If the wide feed stalls for a second,
   the lift stops. Keep the preview open. The app allows up to 10 seconds
   for fresh video to return and checks that both axes are stable within
   the expected travel before continuing from the measured pitch. It
   allows up to three pauses. Closing the preview, losing motor feedback
   or choosing **Stop joystick** ends the lift. Reopen the wide preview
   after checking the connection and clearance to start again.
   Uncheck the option to skip the lift.
   Switching lenses or retrying direction checks does not repeat
   homing or the lift.

   After the image settles, the app automatically moves each axis
   0.30° out and back. Supervise the mount and keep the preview open.
   The app checks that image regions move in opposite directions and the
   motors return to their starting readings. Switching lenses within the
   session does not repeat these movements. **Stop joystick** interrupts
   the sequence and may leave an axis partway through the check.
   If a direction is still pending, aim at a well-lit, detailed scene
   and select **Retry automatic checks** or tap a normal arrow on that
   axis. If prompted, compare **Show before step** with the live view
   and report which way the stationary scene shifted.
4. Once both directions are checked, **click or tap the building** in
   the wide preview. The green rectangle shows the current
   telephoto field of view. A click anywhere on the image moves the mount
   toward the selected point, switches to telephoto and enables **Fine steps**.
   If the camera does not report the lens registration, use the arrows
   and choose **Use telephoto** manually. Both routes enable **Fine steps**
   when both wide directions are verified. Each axis keeps its wide-view
   direction for this joystick session, even when the telephoto scene
   lacks enough detail to measure a fine step. An opposite movement
   detected in telephoto blocks further nudges and saving. Select
   **Recheck in wide view** to repeat the two automatic direction checks
   without homing or lifting again. Keep the preview open and
   supervise the mount. Use **Stop joystick** to cancel.
   Wide clicks use 0.30° steps followed by 0.0075° increments, with limits
   of 26° in azimuth and 15° in elevation. Telephoto clicks always use fine
   increments and are limited to 2° and 1.1° respectively. The app rejects
   stale frames, checks both motor readings after each normal step or up
   to eight fine increments, and stops on lost preview or unexpected movement.
5. Check the result visually. The move uses a geometric estimate and motor
   feedback. Backlash and optical error can leave the feature off center.
   Click the exact feature in telephoto or use the arrows with **Fine steps** checked for one increment
   per tap, about 1.05 m at 8 km. Alignment is saved only when you choose
   a save action. **Save centered landmark** leaves the camera there. If below the minimum tracking angle,
   choose **Save and raise** to move vertically into the tracking range.
   Supervise the lift and use **Stop joystick** to cancel. The lift requires
   a clear path, a starting elevation of at least −5°, a rise of at most
   20° and at least 1° between tracking limits. Normal plane slews stay
   within their configured limits.
6. Check the pointing against a second known feature before using **Use
   landmark alignment for tracking**. The app assumes a level base and
   degree motor readings. The result is a single-point calibration. Realign
   after moving the base or restarting the camera. The host and site binding
   expires after 24 hours.
7. If the camera is still aimed at a landmark outside the tracking range,
   select **Ignore starting elevation limits for this run** above **Start
   plane tracking**. Once a suitable aircraft is available, the mount steps
   vertically into range before aiming. Keep the path clear and supervise
   the move. Start at or above −5°, within 20° of the range, with limits
   at least 1° apart. The option resets after one start. Sun checks,
   aircraft selection and recording limits remain active throughout.

The geometric bearing and elevation use the local east, north and up
components of the WGS84 position difference. At 8 km a point at the same
altitude is roughly 0.036° below horizontal due to curvature. A 10 m error
in relative height changes the angle by roughly 0.072°. Atmospheric
refraction, especially over water, can shift the apparent position.
The preview stays in memory. The session times out after 15 minutes.
The separate **Calibrate motors** button remains available for manual
startup. Joystick mode never arms airplane capture.

The optional `dwarf.horizontal` setting contains the calibrated camera's
`host` and the `pitch` motor reading observed when its optical axis was
horizontal. It applies only to that host with a level base and an upward
positive pitch axis. Verify the reference if you change cameras, mount
orientation or firmware. The value is an estimate from the observed
horizon, independent of the landmark's geographic elevation.

**Testing the joystick** requires FFmpeg for the live preview and Node.js
and Google Chrome for the browser checks. Run these tests from the project
root. Each browser test uses a temporary application and browser profile.
The simulated alignment stays in that application until the test exits.

- Offline, run `TRACKFLIGHTS_TEST_JOYSTICK_BROWSER=1 go test -count=1 -v -run '^TestJoystickBrowserSimulation$' ./internal/api`.
  The test checks the image of a simulated building at 8 km, both lenses,
  the normal and fine controls, direction reuse and the saved angles.
- For a stationary camera check, set `TRACKFLIGHTS_TEST_JOYSTICK_PREVIEW`
  to the DWARF host and run `go test -count=1 -v -run '^TestJoystickPreviewHardware$' ./internal/dwarf`.
  It reads motor references and decodes 12 JPEG frames from each lens.
- **Physical movement** requires a supervised, stable camera with the full
  travel clear and away from the Sun. The default test requires both motor
  references to be valid before startup. Set
  `TRACKFLIGHTS_TEST_JOYSTICK_MOVE` to its host and run
  `go test -count=1 -v -run '^TestJoystickBrowserHardware$' ./internal/api`.
  The test checks 0.30° of base clearance on both sides before the four
  direction-check movements. It verifies the final camera mode and motor
  readings, allowing for a 3° inward move if a base limit was reported. Set
  `TRACKFLIGHTS_TEST_DIRECTIONS=1` to test only automatic startup, or
  `TRACKFLIGHTS_TEST_DIRECTIONS=tele` to also check normal steps in telephoto.
  Set `TRACKFLIGHTS_TEST_DIRECTIONS=fine` to use the verified wide
  directions for four 0.0075° telephoto steps and confirm the motor
  readings return to the original pose. These tests fail on a manual
  prompt and stop without saving an alignment.
  To test the full startup, set `TRACKFLIGHTS_TEST_LEVEL_PITCH` to the
  verified horizontal motor reading. This permits homing to the mechanical
  limits for missing references, followed by the base clearance check,
  up to 75° of upward travel and automatic direction detection. If a command fails, check
  the mount directly since it may have stopped partway through a pair.
  The default test requests normal rotation and fine pitch. To reverse the
  settings for a second run, set `TRACKFLIGHTS_TEST_FINE_AXIS=rotation`.
  The test checks the requests, the 0.0075° fine and 0.30° normal motor
  increments and the return to the starting readings. Set
  `TRACKFLIGHTS_TEST_CENTER=1` for two additional clicks in the live,
  half-size telephoto preview. These move the mount by 0.075° horizontally
  and 0.0375° vertically and then back. To test automatic lens switching,
  use `TRACKFLIGHTS_TEST_WIDE_CLICK=1` instead. It clicks near the green
  rectangle's center and uses a telephoto click to return to the starting
  readings. Target coordinates are simulated.

#### Daytime alignment from aircraft

1. Install FFmpeg, start local SDR reception, and synchronize the SDR and
   backend clocks. Level the base in alt-azimuth mode. Both motors must already
   have references. Daytime alignment never homes the mount.
2. In **DWARF camera → Nearest plane**, check the camera coordinates, height
   and elevation limits. Aim the wide camera at clear sky along a busy flight
   path 20–65° above the horizon, at least 4° inside your limits. Keep the
   camera at least 45° away from the Sun and supervise it throughout. The app
   cannot check the initial direction before the first match.
3. Confirm the site and full clearance. Choose **Align from aircraft**.
   The status shows the number of fresh SDR tracks with usable heights and
   the duration of detected motion. The camera must see three distinct aircraft
   within 30 minutes. Use **Stop calibration** to cancel. Wide frames stay in
   memory and the app does not arm capture or record during alignment.
4. After verification, check the three aircraft IDs and the reported
   disagreement. Leave **Use verified alignment for tracking** checked.
   Check the aim against a known landmark before starting nearest-plane
   tracking. Realign after moving the base or restarting the camera.

The matcher compares a single moving object against local ADS-B positions
at their original reception times. It needs at least five fixes across four
seconds and 2° of travel, using GNSS height or pressure altitude corrected by
the [ADS-B GNSS height difference](https://mode-s.org/1090mhz/content/ads-b/5-airborne-velocity.html).
It rejects ambiguous trajectories. Clouds, clutter, distant aircraft or
missing height data can prevent a match. **Daytime video timing** defaults
to an estimated 0.25 s stream delay. Adjust this for measured latency.
The tracking lead is disabled during alignment.

Two different aircraft must agree on camera direction within 0.35° per axis
before any movement. Three small steps per axis shift the view by roughly
0.9° each. A third aircraft must confirm the predicted direction within
0.35° per axis for a unique pair of motor signs. This checks consistency.
Clock error, lens distortion, mount tilt or systematic altitude errors can
still bias the absolute pointing. The same 24-hour host and site limits apply
to all three alignment methods.

For a stationary hardware stream test set `TRACKFLIGHTS_TEST_DAY_STREAM`
to the camera host and run
`go test -count=1 -run TestDayStreamHardware -v ./internal/dwarf`.

#### Night alignment from stars

Install FFmpeg and run `make install-sky` once from the project root. This
creates `.cache/sky-venv` and installs [ESA tetra3](https://github.com/esa/tetra3),
its local Hipparcos catalog and [Astropy](https://docs.astropy.org/en/stable/coordinates/index.html).
When running from elsewhere, set `TRACKFLIGHTS_SKY_PYTHON` to the absolute path
of the virtual environment's Python executable. No network catalog lookup
or image upload is required during alignment.

1. Mount the DWARF level in alt-azimuth mode. Synchronize the computer clock.
   After dark, aim the wide camera at clearly visible stars 20–70° above the
   horizon. The app requires the Sun to be below −6° at the selected site.
2. In **DWARF camera → Nearest plane**, check the camera coordinates and
   altitude, set the elevation limits and confirm the site and full clearance.
   Choose **Align from stars**. Keep the mount still. Homing can sweep to the
   mechanical limits if either reference is missing.
3. The app averages 16 wide-camera frames per view, finds the telephoto center
   using the camera's lens registration and converts the matched stars to local
   azimuth and elevation. It checks three views with two small rotation steps
   and two small pitch steps between them. Each needs eight or more stars and
   a fit residual below 90 arcseconds. The motor transform assumes a level base
   and degree readings. The maximum permitted disagreement is 0.1° per axis.
   This checks local consistency, not absolute accuracy across the whole sky.
4. Leave **Use verified alignment for tracking** checked and start tracking. The
   backend uses the measured signs and offsets without manual scale entry.
   The solution stays in memory for up to 24 hours for that host and site.
   Realign if the base moves or the camera restarts. Other calibration and
   test sessions replace the solution. A missing motor reference blocks reuse.

A basement view cannot provide an absolute orientation. To test the solver
offline, run `.cache/sky-venv/bin/python -B internal/dwarf/test_sky_solver.py`.
For a supervised no-stars hardware check, set `TRACKFLIGHTS_TEST_STARLESS_DWARF`
to the host and `TRACKFLIGHTS_SKY_PYTHON` to the absolute interpreter path,
then run `go test -count=1 -run TestWideCameraNoStarsHardware ./internal/dwarf`.

### Capture and analysis

**Run stationary camera test** works without SDR or sky visibility. Keep the
mount clear and supervise it. The app enables native Airplane detection, disarms
it and, if no clip was recorded, takes a short telephoto test video. This writes
a real file on the camera. The test sends no app-directed movement commands.
The device may still respond to a visual detection. Auto Capture uses mode 6
and leaves the telephoto shutter on manual 1/200 s.

**Manual alignment** remains available when you are not using automatic alignment.
Confirm camera coordinates, height, elevation limits and offsets. Check alignment
against known landmarks after moving the mount. Use gyro angles if available.
Alternatively, use **Read and save camera settings** at two known angles to
calibrate each referenced motor. Calculate signed scale as angle change divided
by reading change, unwrapping north crossings. Offset equals known angle minus
reading times scale. Verify against a third point before starting. Code -14520
means the device has no motor reference. Without gyro angles or referenced
motors, live aiming stops. Do not rely on software Sun checks alone. Supervise
the first outdoor runs and keep the entire travel area clear.

The backend reads only fresh frames arriving on `/api/v1/sdr/frames` with the
receiver reporting `receiving`. Replay, map injections and Nostr history cannot
drive the camera. Keep the callback endpoint on a trusted network. The nearest
eligible aircraft is ranked by estimated 3D range. Airplane mode detects a
class, so the ICAO is an intended target, never a verified identification.
Switching targets ends the current clip. **Stop tracking** disarms the session
and leaves pending media work running. Closing the browser does not stop it.

**Camera clips** shows progress, failures and retry actions. The backend keeps
capture metadata under `data/plane-captures`, downloads to `data/tracking-input`
and runs the local general tracking profile. Stationary tests use a 500-pixel
minimum area to reduce indoor noise. Automated clips bypass publishing.
Originals remain on the device. Restarting resumes pending media jobs with
camera control disarmed. See the [design and field checks](DWARF_PLANE_AUTOTRACK_PLAN.md).

For supervised hardware tests, set `TRACKFLIGHTS_TEST_DWARF` to the host and run
`go test -count=1 -run TestAirplaneHardware ./internal/dwarf`. For the recording
test, set `TRACKFLIGHTS_TEST_STATIONARY` to the host and
`TRACKFLIGHTS_TRACKING_WORKER` to the absolute worker path, then run
`go test -count=1 -run TestStationaryHardware ./internal/api`. The latter test
uses a temporary local data directory.

## Flight replay archive

When direct ADSB.lol trace access is unavailable, TrackFlights can read tracks
from the [public ADSB.lol daily archive](https://www.adsb.lol/docs/open-data/historical).
Download the release parts for the recorded UTC day and pass them in order to
the importer. The following command imports the October 13, 2026 release.

```bash
cat v2026.10.13-planes-readsb-prod-0.tar.aa v2026.10.13-planes-readsb-prod-0.tar.ab |
  python3 scripts/import-flight-history.py 2026-10-13
```

The importer saves traces for aircraft in your recording under
`data/flight-history/`. Replay uses those traces with the configured internet
history lookback. Set `--data-root` if your recordings live outside `data/`.

## Flight weather

The Weather panel on Flight map and Flight replay shows conditions at the
configured receiver. Collapse the panel to hide the readout or uncheck
**Show 3D clouds** to hide the cloud layer. Blue rings mark the reported cloud
base in the 3D view. Cloud base heights are shown in feet and meters above ground.

In **Flight map → Map configuration**, set **Weather grid spacing (km)** and save.
The default is 10 km on a 7 × 7 grid centered on the receiver. The drawn clouds
represent grid samples and SMHI's reported coverage, base and top heights.

The live map uses the SMHI SNOW forecast. Replay uses analysis for the selected
UTC hour. The latest hours come from the SMHI MESAN API. Older hours come from
SMHI's GRIDPP archive, available since 2024. To read those archived GRIB files,
install GDAL's command-line tools on the machine running TrackFlights. On Debian,
Ubuntu or Raspberry Pi OS, use `sudo apt install gdal-bin`.

The server saves weather grids as JSON under `data/weather/forecast` and
`data/weather/analysis` by default. Replay reuses the saved analysis when
available. SMHI's coverage and publication delays can leave some hours or
locations unavailable.

## Validate

```sh
make test
```

Run `make help` to list all targets. `make build` writes the production binary
to `bin/trackflights`; `make frontend-install` installs the locked frontend
dependencies.

See [MIGRATION_PLAN.md](MIGRATION_PLAN.md) for the remaining staged migration
work and feature-parity criteria.

## Run both services locally

Run `make run-local` to build and start both the SDR service and the main app
on the same computer. Stop them together with Ctrl-C, or run `make stop-local`
in another terminal. If you override `DATA_ROOT`, use the same value for both
commands. The SDR service requires
`rtl_adsb` and an RTL-SDR device. It listens on `127.0.0.1:8090` and connects
to the main app at `127.0.0.1:8080` by default.

For different settings, override Make variables, for example:

```sh
make run-local SDR_DEVICE=1 SDR_GAIN=40 SDR_PPM=0
```

If the main app's configured listen address uses a different port, set
`CALLBACK_URL` to the corresponding local URL. `SDR_LISTEN` and `SDR_URL` can
also be overridden together when changing the SDR service's address.

## Raspberry Pi

For initial setup on Ubuntu (including Ubuntu 26.04 on the Pi 400), run:

```sh
make initial-setup
```

This runs `make install-python`, `make install-go` and `make install-sdr` in
order. The Python and SDR steps use `sudo apt-get` and may ask for your sudo
password; the Go step installs for the current user. The SDR step installs
Ubuntu's `rtl-sdr` tools and its `librtlsdr0` dependency, including USB udev
rules. The package is in Ubuntu's Universe repository. These steps require
network access; Node.js is needed separately to build the main app's frontend.

After installing the SDR package, reconnect the dongle and run `rtl_test -t` to
check whether it is detected. Ubuntu's RTL-SDR USB rules use the `plugdev`
group; if access is denied, check `id -nG` and your device's permissions. If
needed, add your account with `sudo usermod -aG plugdev "$USER"`, then log out
and back in. A DVB-T kernel driver or another application may already be using
the device; investigate that if the test reports that the device is busy.
The SDR package supports RTL2832U receivers; other dongle types need their own
software.

Each install step can also be run separately: `make install-python`,
`make install-go`, or `make install-sdr`. When already running as root, pass
`SUDO=` to the Make command.

To install the latest stable Go release for the Pi or another Linux computer,
run `make install-go`. It detects the architecture, verifies the official
SHA-256 checksum and installs under `~/.local/trackflights-go` without sudo or
changing your shell configuration. The Makefile uses this installation when
present. To use it directly in your shell, run:

```sh
export PATH="$HOME/.local/trackflights-go/current/bin:$PATH"
```

Set `GO_INSTALL_DIR` to choose a different installation directory and use the
same value for later Make commands. The installer requires Python 3.12 or newer
and network access. It retains previous downloaded versions.

On a Raspberry Pi with Go 1.25 or newer and a supported Node.js installation, the ordinary
`make run`, `make run-sdr`, `make run-local`, `make stop-local`, and Nostr
commands use the Pi's native architecture. Run `make frontend-install` on the
Pi instead of copying `frontend/node_modules` from a different architecture.
The frontend build needs Node.js 20.19+ or 22.12+ and native build dependencies;
64-bit Raspberry Pi OS is recommended. `rtl_adsb` and a USB RTL-SDR device are
needed for reception. Node.js is not needed for the standalone SDR build.
`make test-sdr` tests that service without Node.js or hardware. `make test-pi`
runs Go and local-service tests using the frontend assets already present; it
does not rebuild or test the frontend.

To build on another computer for a 64-bit Pi and transfer the binaries:

```sh
make build-pi       # Both apps, in bin/linux-arm64/
make build-sdr-pi   # SDR app only; no frontend build needed
```

For 32-bit Raspberry Pi OS, use `make build-pi PI_ARCH=arm PI_ARM=7` (or
`PI_ARM=6` for an ARMv6 Pi). The output goes to `bin/linux-armv7/` or
`bin/linux-armv6/`. `GOARM` must match the Pi OS and CPU; `uname -m` on the Pi
helps identify them. Cross-compile the frontend on a supported host for older
32-bit Pis; the checked-in Node tooling may not run there.

Copy the matching output directory to the same location on the Pi. From the
project directory, `make run-pi`, `make run-sdr-pi`, or `make run-local-pi`
runs the prebuilt binaries without Go or Node.js. Pass the same `PI_ARCH` and
`PI_ARM` values used for a 32-bit build; stop the paired apps with
`make stop-local`. The SDR and Nostr variables used by the native run commands
also apply to these prebuilt commands.

The Nostr relay can run on the Pi or on a different computer. Docker selects the
native image architecture when pulling. If the published image does not support
your Pi, `make nostr-build-native-flight-data` builds the relay from its pinned
upstream source on that Pi. Then use `NOSTR_IMAGE=trackflights-nostr-relay:pi`
with the `nostr-*-flight-data` commands (and `NOSTR_ANALYSIS_IMAGE` for analysis). The container name must be unused or
already refer to that image; existing containers and data are never replaced.
Building the relay requires Docker and network access, and may take time on a Pi.

## Remote SDR receiver

Install `rtl_adsb` (from rtl-sdr) on the computer with the USB receiver. With
Go installed, start just the SDR service using:

```sh
make run-sdr SDR_LISTEN=0.0.0.0:8090
```

Press Ctrl-C to stop it. The `SDR_DEVICE`, `SDR_GAIN` and `SDR_PPM` Make
variables select the receiver settings. `run-sdr` defaults to listening on
`127.0.0.1:8090`; use a LAN address as above to accept connections from another
computer. Alternatively, build `go build -o bin/sdr ./cmd/sdr` for the receiver
(for example, set `GOOS=linux` and `GOARCH=arm64` when cross-compiling for a
64-bit Raspberry Pi) and run:

```sh
./bin/sdr -listen :8090 -device 0 -gain auto -ppm 0
```

Start the main application with the receiver's URL and the main application's
own URL as reachable from the receiver, for example:

```sh
TRACKFLIGHTS_SDR_URL=http://192.168.1.20:8090 \
TRACKFLIGHTS_CALLBACK_URL=http://192.168.1.10:8080 make run
```

Configure the main server's `server.listenAddress` to listen on a LAN interface
(e.g. `0.0.0.0:8080`) when the receiver is on another computer. The SDR service
keeps valid timestamped ADS-B frames in memory for 15 minutes. On subscription it
sends this history in order, then sends new frames and heartbeats. The main app
retries a lost subscription; the receiver stops the callback when the main app
stops responding. History is lost when the SDR service restarts. The main app
decodes the frames into aircraft positions using its configured receiver location.

The receiver exposes `GET /api/v1/history` and `POST /api/v1/subscription`
(`{"url":"http://main-host:8080/api/v1/sdr/frames"}`). These endpoints and the
main app's ingestion endpoint have no authentication; use them only on a trusted
network and restrict access with a firewall.

The live flight map reports the SDR signal status. “Signal detected” means the
receiver has decoded a valid ADS-B frame within the past 30 seconds. It also
shows when the receiver process is unavailable or the SDR service is
disconnected; a running receiver with no recent frames reports no signal.
The SDR endpoint `GET /api/v1/status` returns the current signal status.

## Nostr relays

Docker is required. The Makefile provides two independent relay presets:

| Purpose | Container | Local WebSocket URL | Data directory for a new container |
| --- | --- | --- | --- |
| ADS-B flight signals | `nostr-relay` | `ws://127.0.0.1:7447` | `data/nostr-relay` |
| Recording analysis results | `nostr-relay-analysis` | `ws://127.0.0.1:7448` | `data/nostr-relay-analysis` |

Start them independently with:

```sh
make nostr-start-flight-data
make nostr-start-analysis
```

The existing flight relay keeps its current Docker configuration and data mount;
it is not replaced or migrated. Each preset supports `nostr-pull-*`,
`nostr-start-*`, `nostr-stop-*`, `nostr-restart-*`, `nostr-status-*`,
`nostr-logs-*` and `nostr-check-*`, where `*` is `flight-data` or `analysis`.
For example, `make nostr-check-analysis` requests the analysis relay's NIP-11
information. Stopping a relay does not delete its data.

For a new flight relay, override `NOSTR_CONTAINER`, `NOSTR_BIND`, `NOSTR_PORT`
and `NOSTR_DATA_DIR` as needed. For the analysis relay, use
`NOSTR_ANALYSIS_CONTAINER`, `NOSTR_ANALYSIS_BIND`, `NOSTR_ANALYSIS_PORT` and
`NOSTR_ANALYSIS_DATA_DIR`. Give each relay a unique container name, port and
data directory. To run additional named relays, provide a distinct set of
these analysis variables consistently to each command, for example:

```sh
make nostr-start-analysis NOSTR_ANALYSIS_CONTAINER=nostr-relay-extra \
  NOSTR_ANALYSIS_PORT=7449 NOSTR_ANALYSIS_DATA_DIR="$PWD/data/nostr-relay-extra"
make nostr-status-analysis NOSTR_ANALYSIS_CONTAINER=nostr-relay-extra \
  NOSTR_ANALYSIS_PORT=7449 NOSTR_ANALYSIS_DATA_DIR="$PWD/data/nostr-relay-extra"
```

Both presets bind to localhost by default. `NOSTR_IMAGE` controls the flight
relay image and `NOSTR_ANALYSIS_IMAGE` controls the analysis image; the latter
defaults to `NOSTR_IMAGE`. Use `NOSTR_HTTP_URL` or `NOSTR_ANALYSIS_HTTP_URL` if
the corresponding health endpoint is reachable at another address. Pulling a
newer image does not replace an existing container or migrate its database.

### SDR signals on Nostr

The SDR app publishes valid received ADS-B frames to `ws://127.0.0.1:7447`
by default, using a dedicated private key created at `data/sdr/nostr.key` with
owner-only permissions. Keep this file to retain the publisher identity across
restarts. `make run-sdr` and `make run-local` use `NOSTR_KEY_FILE` under their
`DATA_ROOT`. The Make commands use the flight-data relay port `NOSTR_PORT`
(default `7447`), not the analysis relay's port. If the relay runs on another
computer, set `NOSTR_RELAY_HOST` to that computer's address, for example:

```sh
make run-sdr SDR_LISTEN=0.0.0.0:8090 NOSTR_RELAY_HOST=192.168.1.10
```

If the flight relay uses a different host port, pass the same `NOSTR_PORT` to
its start command and the SDR run command. The main app's relay URL is a
separate setting in Flight map → Map configuration and must match as well.
`NOSTR_RELAY` can still override the complete WebSocket URL, including `wss://`
for a remote TLS relay. For a Raspberry Pi, the relay address must be reachable
from the Pi; `127.0.0.1` refers to the Pi itself. Set `NOSTR_RELAY=` to disable publishing. When running the binary directly use
`-nostr-relay` and `-nostr-key-file`; an empty relay URL disables publishing.
The receiver does not require the relay to be running: it retries failed
publishes and holds up to 20,000 pending frames in memory. If the queue fills,
new frames are dropped from Nostr publishing and the count is logged. Pending
frames are lost when the SDR app exits. The main app's separate 15-minute
receiver buffer continues to operate.

Each signed Nostr event has kind `9090`, the indexed tag `["t",
"trackflights-sdr"]`, and `["v", "2"]`. Its `content` is a JSON string with
`type: "trackflights.sdr.signals"`, integer `version: 2`, and a `signals` array.
Each signal contains a UTC `received` timestamp, a CRC-validated 28-digit
uppercase hexadecimal ADS-B `frame`, and decoded `aircraft` data. Aircraft
always contains an ICAO address; callsign, altitude, velocity, heading, vertical
rate and position are included only when available. The decoder retains the most
recent data for each active aircraft, so fields may come from earlier frames.
The position timestamp records the time of the position fix, not necessarily
the time of the current frame. Position may be missing until a suitable pair of
CPR frames is received. Events contain up to 25 signals.

Subscribe with `{"kinds":[9090],"#t":["trackflights-sdr"]}` and inspect
the content's `version` before decoding. The SDR app serves
`GET /api/v1/schemas/flight-signals` to list versions and
`GET /api/v1/schemas/flight-signals/2` for the current JSON Schema of the
**parsed event content**. Example content is in
`internal/sdr/nostrpub/example-v2.json`. The schema endpoint belongs to the SDR
app, not the Nostr relay, and must be reachable by clients that need it.
Unknown versions return 404.
Nostr events are signed but not encrypted: relay operators and other authorized
relay users can read the signals.

### Live flights from Nostr

The main app subscribes to Nostr flight events by default at
`ws://127.0.0.1:7447`. In Flight map → Map configuration, change the Nostr
relay URL and optionally enter the SDR publisher's 64-character hexadecimal
public key to accept only its events. The SDR app logs its public key at startup.
Saving settings reconnects the subscriber; the live view shows its connection
status. The subscriber verifies event signatures, reads schema version 2,
and requests up to 500 recent events from the last 15 minutes when connecting.
Version 2 decoded positions are used when present. Version 1 events are ignored.

With Nostr reception enabled, flight frames from the direct SDR subscription are
not also applied, avoiding duplicate updates. Disable “Receive flights from
Nostr relay” to use the direct subscription instead. Direct SDR status remains
separate from the relay connection status. A relay URL and key must be configured
for the main app independently of the SDR publisher's `NOSTR_RELAY` setting.

## Blossom server

The Blossom server from the earlier tracking project can run on the machine
that runs the main app. Docker and network access for the initial image build
are required:

```sh
make blossom-start
make blossom-status
make blossom-check
make blossom-logs
make blossom-stop
```

The server listens at `http://127.0.0.1:3001` by default. Its first start copies
the example settings to `data/blossom/config.yml`; edit that file and restart
the server to change its settings. Uploads require authentication by default.
The default retention rules remove images after a month without access and
videos and other files after a week without access. Review the configuration
before relying on it for long-term storage.

Use **Open Blossom server** in the **Nostr** tab to open its web page. The
button's URL can be changed in the tab's tracking publication settings; use a
browser-reachable address if accessing the app from another computer. Start
the server with `make blossom-start` before opening it.

The Compose project uses its own persistent Docker volume. Stopping the server
does not remove its files, and this setup does not migrate or alter the old
server's data. Use `BLOSSOM_BIND`, `BLOSSOM_PORT`, `BLOSSOM_PROJECT`, and
`BLOSSOM_CONFIG` to override the bind address, host port, Compose project, and
configuration path. Pass the same overrides to subsequent commands. The
`blossom-check` command checks the landing page, which is enabled by default;
`BLOSSOM_HTTP_URL` overrides the URL it checks. `make blossom-build` explicitly
builds the image, and `make blossom-restart` restarts the container.

Object tracking can upload representative crops for qualifying tracks to Blossom.

## Object tracking

The Object tracking view uses the motion detection and event recording pipeline
from the earlier DWARF tracker. On Ubuntu with OpenCV 4.10 development
packages installed, run:

```sh
make install-tracking  # Ubuntu packages; requires sudo
make run-tracking      # Build the OpenCV worker and start the web app
```

To install FFmpeg by itself on Ubuntu, run `make install-ffmpeg`.

Alternatively, run `make build-tracking` once and start the web app with
`make run`. The worker uses GoCV 0.39 and the distribution's OpenCV 4.10; set
`OPENCV_PKG_CONFIG_LIBDIR` if the compatible OpenCV installation is elsewhere.
The worker is optional, so the flight server and Raspberry Pi SDR builds do not
require OpenCV. Set `TRACKFLIGHTS_TRACKING_WORKER` to an alternative worker
binary if needed. Build the worker on the machine that runs object tracking;
`make build-pi` cross-compiles only the main app and SDR service, not the
OpenCV worker.

For offline processing with Docker, run `make test-tracking-image` to build
and test the standalone Linux amd64 worker. See the [Google Cloud Batch
plan](CLOUD_BATCH_VIDEO_PLAN.md) for a local file example and the proposed
`c4-highcpu-16` deployment.

Open **Object tracking** to choose a recorded video, upload an MP4, AVI, MOV or
MKV file (up to 10 GiB), or enter a live RTSP stream URL. Files already on the
server can be placed in `data/tracking-input` and selected in the **Video** list.
Select the general or rolling-ball profile, optionally save the original and mask videos, and
start tracking. Under **Detection settings**, **Tracking area** defaults to 100%
of the frame. Lower it to track a vertically centered band across the full
frame width. You can also tune minimum detection area, speed and foreground
thresholds. The view shows an annotated preview, progress and event files;
the stop button cancels the worker. Recorded events are stored in the configured
`tracking.outputDir` beneath the data root by default.

Open **Events** or **Object tracking** to browse the **Processed videos** table.
It shows each recording's length, tracking result, tracked object count, frames
with untracked detections, and saved object count when available. Select **Only
videos with untracked detections** to filter the table. Click a column header
to sort by it, or click it again to reverse the order. Select a video or event
to open its replay and files. If a recorded video yields no moving
objects, it appears in the table with that result and no encoded video is created.
In tracked replay, **Playback speed** slows both videos down to **1/20×**.
Choose **Fullscreen** above either video to enlarge it with its tracking
overlays. Press **Esc** to return to the comparison.
The object picker shows the first detection timestamp and the span through
the last detected frame, including that frame and any gaps in the track.
Select an object and use **Previous frame** and **Next frame**, or press
**Left Arrow** and **Right Arrow** in replay, to pause and step through its
detections with the target box visible. The same controls step through video
frames when no object is selected or the selected object has just one
detection. Press **Home** or **End** to jump to
the object's first or last detected frame. Set **Frames to loop** and choose
**Loop from this frame** to repeat a range from the current frame. Replay shows
FFmpeg conversion progress while the original video is being prepared.
The **Close-up** magnifies a 50 × 50 pixel crop from the original recording by
default and follows the selected object's tracking box. When there is no box to
follow, click the original video or use **Ctrl + arrow keys** to move the crop.
Change **Crop size (px)** to inspect a smaller or larger area.
Open a recorded video's **Review untracked detections** panel to step through
source frames containing detections that never qualified as tracks. These runs
include an `untracked-detections.json` file with frame numbers, timestamps,
and detection boxes. The review can filter to detections seen in one or two
frames. Clear **Show target boxes** to inspect the original image, or
select a detection box to see a zoomed-in crop. Frame review uses
FFmpeg to read stills and close-ups from the original recording.
Use **Save object** in the close-up to remember that detection and the frame
you selected. Add a name or note with **Save details**.
**Saved objects only** brings those saved frames back into view.
Select an entry in **Saved objects** to jump to its frame and open its
close-up, name, and note. Use **Previous saved object** and
**Next saved object** in the close-up to move through the list.
**Export saved objects** downloads a ZIP with a PNG close-up and a manifest
entry for each saved object. The manifest records its name, note, source frame,
and time from the start of the recording. Choose **All targets** in the
original-video overlay to see all tracked boxes together.

After a tracking job completes successfully, the main app publishes a signed
analysis note to `ws://127.0.0.1:7448` by default. As in the earlier tracker,
objects qualify when the straight-line distance between their first and last
positions is at least 800 pixels. Change the threshold in the **Nostr** tab;
zero includes all recorded tracks. The note includes the source name, event
summaries and first/last positions for qualifying tracks, with at most 100
events and 100 tracks per note, with further trimming to fit the relay's 16 KiB
content limit. It records when results have been limited or omitted.
It is a kind-1 Nostr event compatible with the earlier tracker's schema,
available at `/api/v1/tracking/nostr-schema`. The JSON in its content has type
`trackflights.tracking.analysis` and version `1`. Available object crops are
uploaded to Blossom and included as media links and `imeta` tags. The **Nostr**
tab can enable GIFs and set a public Blossom URL for other clients. Start the
local server with `make blossom-start`; if an upload fails, the note is still
published with a `mediaUnavailable` flag and the job reports the missing media.
Publishing errors appear in the tracking job status; the
recorded files remain available. Cancelled jobs do not publish a completion.

The app checks the analysis relay before publishing. If the configured relay is
local and auto-start is enabled, it runs `make nostr-start-analysis` when the
relay is unavailable. Docker, access to the Docker daemon, and the relay image
are required for auto-start. Use `make nostr-pull-analysis` to download the
image in advance. The app verifies that the relay responds before publishing.
The Nostr tab displays messages of all kinds from either configured relay,
showing up to 100 stored messages on connection and new messages as they arrive.
Its relay settings configure the ADS-B relay used by the main app and the
tracking-analysis relay separately; the status indicator applies to the relay
selected for the message display. Configure the SDR app separately to publish
to the ADS-B relay. The tab also offers tracking publication settings: enable/disable publishing, relay
URL, local auto-start and signing-key file. The key defaults to
`data/tracking/nostr.key` and is created with owner-only permissions. Relay
messages are signed but not encrypted, so everyone with access to the relay can
read the published analysis.

Select an event, then choose an object under **Tracked objects** to play its
saved close-ups and view its path. When video is available, the close-up and
path marker follow the same timeline as both videos, and either set of playback
controls can play, pause, or seek all views. Close-ups are sampled, so the
nearest saved frame is shown; gaps without a nearby image are left empty.
Selecting an object that is not visible at the current time moves playback to
its first detected position.
Events without video retain standalone object playback. Enter a name and choose **Save name**; names are stored per
event in `track_names.json` and are compatible with the earlier tracker. Names
for the bundled sample are stored separately beneath the app's data root.
New full-video sessions also save tracking metadata and sampled close-ups;
older sessions without those files cannot show object details.

When both recordings are available, **Events** shows the tracked and original
videos side by side. Shared play, pause and seek controls keep them together;
if one buffers, both wait. On narrow screens they are stacked. Select an object
above the videos and enable **Show selected object on original video** to overlay
only that object's box and path; the overlay follows the shared video timeline.
The original is otherwise unmarked. Full-video sessions
use their uploaded source as the original. **Save original video** is enabled
by default for new event clips; saving these files requires additional disk
space. For older events without an original clip, the app tries to recover
the corresponding frames from an uploaded source when the event uniquely
matches a full session. Events without a saved or uniquely matched original
show the tracked video alone. Compatible originals play directly using their
MP4 frame timestamps to align with the tracking data. FFmpeg prepares a cached
playback copy when the browser cannot play the original or when an older event
needs a frame range cut from a full recording. Preparation continues on the
running server if you leave replay. Finished copies are saved under
`data/tracking-playback` by default and reused on later visits, including
after an app restart.

Expand **Overlay appearance** above the videos to adjust the selected-object
box size, box line thickness and tracking line thickness. These settings are
saved in the app configuration and apply to the original-video overlay.

Tracked videos play in the Events view, with a download link for the original
file. Older AVI clips are converted to MP4 on first viewing with FFmpeg; this
can take time and uses additional disk space in `tracking-playback` beneath the
data root. The conversion is cached and the original AVI is preserved.

For a recorded video, leave **Save full tracked video (MP4)** selected when
starting tracking. When processing and encoding finish, select the `session-…`
entry in **Events** to play the entire video with track boxes, trails, labels
and speeds. This produces a video for each new session. Full export needs FFmpeg and
extra disk space for a temporary AVI and the final MP4, and it takes additional
encoding time. The video has no audio. Live streams still show annotated
previews and record individual events, rather than a full-session MP4.

`testdata/tracking/tele-sample.mp4` is a copied DWARF recording for trying the
pipeline; it may not produce a recorded event using the default thresholds.
`testdata/tracking/sample-event` contains a copied event summary, tracking
metadata and one object crop for reviewing the event interface. Its original
metadata references other files that are not included in the fixture. Run
`make test-tracking` to build the worker and run the migrated OpenCV tests,
including the sample-video and worker/API integration checks.
