# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.9.20] - Unreleased

### Changed

- ci: render the toolkit pin at ff76c053 (#390)
- ci: render the toolkit pin at 20b6abe6 (#389)
- ci: render the toolkit pin at 7bfbe9d9 (#388)
- ci: render the toolkit pin at 909a3f8a (#387)
- ci: render the toolkit pin at 6c521c07 (#385)
- ci: render the toolkit pin at 231c9f82 (#384)
- chore(deps): update application dependencies (#383)
- ci: render the toolkit pin at 15f3990e (#382)
- ci: render the toolkit pin at d6d58413 (#381)
- ci: render the toolkit pin at 9b25982f (#380)
- ci: render the toolkit pin at e85d150a (#378)
- ci: prove Safari fixture trust removal by outcome, not by the trust round-trip (#377)
- ci: render the toolkit pin at f10f62fe (#376)
- chore(deps): update application dependencies (#375)
- chore(deps): update github actions and reusable workflows (#373)
- ci: render the toolkit pin at e8b0536b (#374)
- fix(settings): group consecutive same-type parameters in Init (#372)
- ci: render the toolkit pin at cb4d137b (#371)
- ci: render the toolkit pin at 24b1ed82 (#370)
- ci: render the toolkit pin at f54b96a9 (#369)
- fix: resolve SonarCloud findings in local sources and tests (#368)
- ci: render the toolkit pin at 16fa162d (#367)
- ci: render the toolkit pin at 938ad185 (#366)
- ci: render the toolkit pin at fb307909 (#365)
- ci: render the toolkit pin at ef16a77c (#364)
- ci: render the toolkit pin at 9a977edb (#363)
- ci: render the toolkit pin at 519b64d2 (#362)
- ci: render the toolkit pin at 4f9519d2 (#361)
- ci: render the toolkit pin at 193c1c98 (#360)
- ci: render the toolkit pin at 5dbab6f5 (#359)
- ci: render the toolkit pin at 83e3e723 (#357)
- ci: render the toolkit pin at 6340be59 (#356)
- ci: render at toolkit 89b4bf4a (#355)
- chore(deps): update github actions and reusable workflows (#353)
- chore(deps): update github actions and reusable workflows (#352)
- ci: drop the CI SonarCloud scan and render at the ac435cf0 toolkit (#351)
- ci: re-vendor onto the 955981c5 toolkit and its bundles (#349)
- ci: re-render the release engine at the merged toolkit revision (#348)
- chore(deps): update application dependencies (#347)
- chore(deps): update github actions and reusable workflows (#345)
- ci(sonar): analyze from GitHub Actions with an ephemeral token (#343)
- chore(deps): refresh pip-compile outputs application dependencies (#346)
- chore(ci): move the toolkit pin to 4978df4 (#344)
- chore(ci): render the release tooling from the current toolkit revision (#342)
- chore(deps): update application dependencies (#325)
- ci: move the vendored toolkit files to the current revision (#341)
- ci: align the remaining toolkit callers with the recorded revision (#340)
- ci: move the CodeQL action onto the current patch release (#339)
- ci: move the browser-engine caller onto the recorded toolkit revision (#338)
- ci: declare the single-entry release queue and re-render the toolkit (#337)
- chore(ci): retarget local workflow toolkit pins to current revision (#336)
- ci: declare the single-entry release queue and re-render the toolkit (#335)
- ci: declare the single-entry release queue and re-render the toolkit (#334)
- chore(ci): sync the generated workflows to the current toolkit (#333)
- chore(ci): pin the v0.1.17 toolkit revision and re-render (#332)
- chore(ci): pin the v0.1.18 toolkit revision and re-render (#330)
- chore(ci): pin the released toolkit revision and add the vendored drift check
- fix(ci): let the release gate use the shared runner ladder (#328)
- fix(build): move the Go toolchain to 1.27.5 (#327)
- fix(release): publish stable without an environment reviewer rule (#326)
- and 399 further commit(s) between `v1.9.19` and the default branch.

### Upgrade

TODO(release-owner)

### Security

TODO(release-owner)

## [1.9.19] - 2026-11-07

### Added

- Bind release browser acceptance to the exact container artifact and its served
  frontend bytes; test real backend HTTP/WebSocket boundaries with isolated
  MQTT, gateway and Home Assistant fixtures before the wider browser matrix.
- Require a versioned set of 25 browser scenarios, including warning occurrence
  time, reconnect replay, External mode confirmation/rejection, Home/Water
  availability, appliance visibility, six languages, timezones and touch input.
- Preserve the per-target evidence and exact package identity as a checksummed
  release asset. RC uses all 35 targets; beta retains the five-target baseline.
- Add Service Worker lifecycle and native Safari smoke tooling, plus a separate
  reviewed device/OS-notification evidence contract. Engine tests and provider
  acceptance never count as observed native notification delivery.

### Security

Keep authentication and TLS enabled when updating. The package qualification
requires rejection of unauthorized HTTP/WebSocket access, cross-origin sockets
and unconfigured control targets using isolated test peers. Preserve existing
private notification keys and subscriptions; never copy them into test fixtures.

### Upgrade

No configuration or data migration is required. These changes strengthen release
qualification; they do not change embedded frontend product bytes. Native-device
and system-notification acceptance must be recorded for the exact candidate
before stable approval; source/engine checks alone do not establish it.

## [1.9.18] - Unreleased

### Security

- Update `golang.org/x/net` to 0.62.0 and its required compatible Go module dependencies, removing the affected HTML parser and renderer versions described in GO-2026-6860 and GO-2026-6866 from the dependency graph.
- Preserve the existing TLS, dependency, package and multi-browser release checks.

### Upgrade

Use the existing package or container upgrade procedure and preserve local configuration and persistent volumes. No API or stored-data migration is required. Automated tests do not establish physical-device acceptance.

## [1.9.17] - Unreleased

### Changed

- Refresh the immutable Go build image and Debian Bookworm runtime image used by the dashboard container.
- Prepare a separate patch release while preserving the dashboard API, gateway polling behavior and configuration.

### Upgrade

Use the existing package or container upgrade procedure and preserve local
configuration and persistent volumes. No data migration is required. Verify
fresh telemetry and configured controls on the intended deployment separately
from the automated software checks.

### Security

Container bases remain pinned by digest. Existing dependency, image and browser
checks remain required; this maintenance release does not claim a new
application vulnerability fix or physical-device acceptance.

## [1.9.16] - 2026-10-27

### Fixed

- Replace repeated notification IDs and raw alarm severity transitions in place
  instead of accumulating duplicate banners.
- Validate native notification fields and alarm levels before changing source
  authority, keeping malformed messages from hiding valid fallback alarms.
- Preserve exact notification numbers and reject null or oversized gateway
  snapshots instead of treating rounded or truncated data as valid state.
- Retire previous-session notification fields on reconnect and source changes
  so current banners cannot inherit old timestamps or acknowledgement state.
- Exclude placeholder Secrets from the public Kubernetes deployment base and
  document private configuration and immutable image upgrades.

### Changed

- Refresh the pinned Debian Bookworm runtime image used by the dashboard container.
- Preserve the dashboard API, gateway polling behavior and existing configuration.

### Upgrade

Update through the existing package or container procedure. Preserve gateway endpoints, credentials, notification storage and persistent volumes, and retain the previous immutable image for rollback. No API, configuration or data migration is required; verify fresh telemetry and configured controls on the intended deployment.

### Security

Retain existing command authorization and transport verification. Refreshing the runtime image does not grant additional access or establish physical-device acceptance; the normal security and deployment checks remain required.

## [1.9.15] - 2026-10-20

### Fixed

- Recover gateway polling after transport failures, including interrupted
  HTTP/2 response bodies, without replaying commands or interrupting active
  requests. Keep the configured delay between recovery attempts.
- Wait for an in-progress gateway override callback before retiring its source.
  Preserve the original MQTT subscription session through controller and native
  notification decoding, portal discovery and deferred subscriptions, and fence
  state updates against source retirement.
- Reject malformed Home Assistant state responses and recover on the next valid
  poll. Keep nonfinite readings out of JSON, reject invalid numeric control
  bounds consistently in displayed sliders and command authorization, and
  constrain appliance durations to valid nonnegative, representable values.

### Changed

- Complete the browser test fixture's WebSocket close handshake, preserving valid
  client close metadata, and exercise close/reconnect across a real browser reload.
  Allow up to 30 seconds for hosted browser navigation while retaining the separate
  10-second application readiness checks and the full compatibility matrix.
- Allow the release API status to catch up for up to five minutes while preserving
  exact run identity, attempt and required-check validation.
- Import the verified official Vue 2.2.11-beta.1 interface without rebuilding.
  Its WebSocket recovery no longer lets successful HTTP fallback polling hide a
  silent command connection. Keep the existing reconnect interval and command
  gates; no commands are replayed.
- Align the local lint hook with the Go 1.27-compatible golangci-lint 2.14 used by
  CI, retaining its standard checks. Use the reviewed Go 1.27.3 Alpine container
  base and current pinned CI workflows.

### Upgrade

Preserve local configuration, credentials, notification storage and persistent
volumes when upgrading. No configuration or data migration is required. Retain
the previous immutable image or package for rollback, and verify fresh telemetry
and configured Home controls before accepting the deployment.

### Security

Go 1.27.3 fixes GO-2026-6809 in the certificate-verification path used by the
self-update client; the supported Go 1.26 line now starts at 1.26.10.

Delayed callbacks from retired sources cannot renew notification state or
control eligibility. Malformed and nonfinite HA responses do not grant control
permission. Authentication, TLS verification and command deadlines remain
required. The local scan found no affected symbols or imported packages;
GO-2026-5932 is a module-only finding in unused deprecated OpenPGP packages.
No scanner exclusion is added. The synthetic regression tests do not establish
physical-device acceptance or delivery of operating-system notifications.

## [1.9.14] - 2026-10-18

### Fixed

- Import the verified Vue 2.2.10 dashboard release, which limits tariff cost intervals to 1–366 inclusive calendar dates across daylight-saving transitions and leap years.

### Changed

- Route Dependabot metadata approval through the trusted default branch while preserving the existing author and review policy.

### Upgrade

Use the documented upgrade procedure and preserve local configuration and data. No data migration is required. Keep the previous immutable release available for rollback.

### Security

The frontend import verifies the published source, manifest, receipt and archive bytes. Existing authentication and release-validation requirements remain in effect; publication does not establish physical-device acceptance.

## [1.9.13] - 2026-10-17

### Changed

- Embed the verified official Vue 2.2.9 stable distribution, with interface text in
  English, Russian, Ukrainian, German, French and Dutch. Localize dates, times,
  retained application errors and theme labels while keeping provider-supplied
  messages intact.
- Update the SHA-pinned shared CI and release toolkit used by the reviewed
  dependency maintenance changes.
- Select Go 1.27.2 for CI, release builds and bounded fuzzing while preserving
  the Go 1.26.9 module baseline and existing dependency versions. This includes
  the upstream fix for spurious fuzz-timeout failures ([golang/go#75804](https://github.com/golang/go/issues/75804)).

### Fixed

- Wait for the loaded dashboard's expected telemetry and connected transport in
  browser acceptance checks, instead of waiting for background network traffic
  to stop. Public pages must expose their read-only marker and expected telemetry.
- Keep all eleven application scenarios and existing time limits. Add eight
  isolated browser controls that reject missing JavaScript, unavailable or
  incorrect telemetry and missing public-mode identification, while allowing
  noncritical requests to remain active, including when telemetry is requested
  before the noncritical request arrives.
- Run readiness controls sequentially in fresh browser contexts so deliberately
  pending requests cannot exhaust another control's shared connection pool.
  Preserve per-control traffic diagnostics on failure.
- Preserve immutable published frontend assets during pre-commit formatting and
  verify their release inventory through Git checkout instead. Whitespace checks
  continue to cover handwritten sources and documentation.

### Upgrade

Use the documented installation or container update procedure for the selected
release channel and retain the previous immutable release for rollback. Preserve local configuration, credentials
and existing Kubernetes persistent volumes; no configuration-format migration is
introduced. Reload the browser after updating to load the packaged interface.
Existing control permissions, connection settings and notification permissions
remain in effect. Verify the chosen language and live data on the deployment
before accepting it for normal use.

### Security

Import frontend files only from an explicit official release after verifying its
archive, file inventory and source-bound release metadata; do not substitute a
local frontend build. Synthetic browser-control pages are selected from fixed
HTML rather than interpolating request parameters, and unknown modes return 404.
These release and browser checks do not establish hardware acceptance or delivery
of operating-system notifications. Keep the deployment's authentication, network
isolation and independent equipment safeguards in place.

## [1.9.12] - Development line

### Changed

- Document the supported direct HTTPS/IGW cryptographic profile, advisory applicability, governance and one-year roadmap for the OpenSSF assessment.

- Qualify this release with a bounded RC fuzz campaign, offline target execution, and deterministic seed replay checks.
- Bind release evidence to the exact source and toolkit revision, validate seed corpora, and retain engine execution counts and diagnostic artifacts.
- Document the fuzzing scope, resource limits, and the distinction between synthetic checks and target acceptance.

### Upgrade

Use the existing installation or update procedure. This release changes validation
and release tooling; existing user configuration and data formats are preserved.
Keep the previous immutable release for rollback. Test the exact RC package on the
intended target before accepting a stable promotion.

### Security

Fuzz targets and deterministic preflight commands run offline on synthetic
inputs. Setup and dependency installation may use the runner network. The
campaign rejects missing or invalid seed corpora and incomplete execution
evidence. These checks do not establish untested hardware, integrations,
credentials, or deployment behavior.

## [1.9.11] - Development line

### Fixed

- Reject non-finite, overflowing and sub-nanosecond Home Assistant polling
  intervals from YAML. Invalid values now use the existing 12-second default
  instead of producing a zero ticker duration or stalling polling.

### Changed

- Add bounded native Go fuzz qualification for public release candidates, with
  source-bound evidence, synthetic seeds and documented reproduction. PRs, betas
  and nightlies retain ordinary tests without mutation campaigns.
- **Water system migrated from Home Assistant to dbus-pump via Cerbo MQTT** (no HA):
  - New `cerbo:` config section (`portal_id`, `tank_instance`, `pump_instance`,
    `valve_instance`; env: `CERBO_PORTAL_ID`, `WATER_*_INSTANCE`) subscribes to
    `N/<portal>/tank/<N>/Level` and `N/<portal>/pump/<N>/State`
  - `water_valve_entity` / `water_level_entity` / `pump_switch_entity` removed from
    the HomeAssistant config; HA no longer polls or overlays any water state
  - Removed `[BROADCAST DEBUG]` per-key logging from the websocket broadcaster
- **EV data migrated from Home Assistant to dbus-ev / dbus-evcharger via Cerbo MQTT** (no HA):
  - Extended `cerbo:` config section with `ev_instance` (default 22) and
    `evcharger_instance` (default 40); env `EV_INSTANCE` / `EVCHARGER_INSTANCE`
  - Subscribes to `N/<portal>/ev/<i>/Soc`, `N/<portal>/ev/<i>/Ac/Power` (W → kW),
    `N/<portal>/evcharger/<i>/Ac/Power` (W → kW); car stays on `ev` per dbus-ev's
    bus-name contract (not `evcharger`)
  - `car_soc_entity` / `ev_charging_kw_entity` / `ev_power_entity` removed from the
    HomeAssistant config; HA no longer polls or overlays any EV state

### Maintenance

- Replace outdated setup and npm guidance with current Go configuration,
  command-safety, persistence and notification documentation. Add complete
  Russian, Ukrainian, German, French and Dutch READMEs, accessible architecture
  diagrams and reviewed wiki publication sources. Embedded Vue assets are unchanged.
- Publish reviewed release notes from the exact source commit used to build each candidate, preserving build provenance.
- Document contribution checks, confidential security reporting and the project-specific trust boundaries.

### Upgrade

Water and EV values use their native Cerbo MQTT services. Configure the cerbo portal and service instances described above; old Home Assistant water and EV entity settings no longer populate those values. Retain existing unrelated configuration and verify source freshness before enabling controls.

### Security

Outbound Web Push, gateway, Home Assistant HTTPS and update downloads now require a normally verified certificate chain whose RSA keys are at least 2048 bits, ECDSA keys at least 224 bits, or valid Ed25519 keys. Replace weaker server or CA certificates before upgrading; hostname and trust verification remain required. HTTPS OTLP export uses the same peer-key checks and rejects undersized keys in the configured mTLS client chain. Its CA/client-certificate environment precedence and explicit HTTP behavior are preserved.

Private vulnerability reporting and response policy are documented in SECURITY.md. This maintenance update strengthens release evidence and review instructions; it does not replace deployment authentication, network isolation or independent equipment safeguards. No new project CVE is announced by these changes.
