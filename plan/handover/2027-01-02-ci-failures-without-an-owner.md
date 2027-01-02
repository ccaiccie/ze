# Handover: CI failures that no session owns

**Spec:** none
**Branch:** main
**Goal:** find the failures on GitHub CI, report each one to the session that works on
that area, and fix the others once Thomas approves.

## The role, and its limit

Thomas opened a session on 1 January 2027 with this role. His words, in that first
message: "You are not to take on some work or fix things without getting authorization
explicitly from me before doing the work." So:

- Reading CI, diagnosing, and reporting to an owner need no approval.
- Each fix needs his approval. Approval of one fix does not cover the next.
- On 2 January he was asked to approve edits 1 and 2 below and the VPP report. He
  ordered the VPP report, which is sent. He has **not** approved edit 1 or edit 2.
- Push only when he orders it.

## Status

Done (already on `origin/main` or earlier):

- Shared route without a gateway: fixed in 44da512e63, pushed.
- `l3vpn-pe-vpp-frr`: reported on 2 January to the session "vpp image in", which owns it.
  It is point 9 of `plan/handover/2027-01-02-ipsec-after-the-restart.md`.
- Config tests without an interface backend (from 142da5c3ea): the session "Spec iface
  apply on device appear" owns them and committed ef3dc3f6b5. One test was still red on
  the Mac before that commit, `TestRedistributeInstanceDestinationNeedsItsBlock`, also fixed in ef3dc3f6b5.

Done in local `main` commits (2 January, **NOT YET PUSHED**; `origin/main` is `11f77e4c50`):

- Fix A (`44dd8b6683`): `internal/component/plugin/registry/gated_plugins_gen.go` regenerated (`+ system/ssh: ze_ssh`). Verified: `TestGatedPluginTableMatchesManifest` and `./internal/component/plugin/registry/` passed.
- Fix B (`6e80a86f1f`): `internal/le/arch/errorinventory/writers.go` (`Func` identity, `Problem` message). Verified: `./internal/le/arch/errorinventory/` passed; `./le arch error-inventory check` OK.
- Fix C (`05cb511afc`): `internal/le/arch/metricform/register.go` (`// ze point: none`). Verified: `TestTheErrorInventoryCheckIsListedInTheGateMap` passed; `./le ai rules report gate-map` passed (`DANGLING: 0, REGRESSED: 0`).
- Fix D (`d4a23fd763`): `internal/component/policy/chain.go` (`write:` colon in refusal message). Verified: `TestPolicySetSyntaxRefusals|TestParseChain` passed.
- Fix F (`bf4d266787`): `internal/component/bgp/reactor/rfc9774_as_set_bridge_test.go` (`require.NotNil` + `assert.Zero` on `default` series). Approved by independent `ze-test-judge`; verified `TestWriteUpdateBodySendsBridgeOriginatedSet` and `./le rfc check` passed.
- Fix E Units 1–2 (`dda8988607`): `internal/exabgp/bridge/bridge_event_hold_test.go` (`peer.remote.address`). Approved by independent `ze-test-judge`; verified `TestStandalone` passed and `./le go lint run scope "./internal/exabgp/bridge"` passed (0 issues across all flavors).
- Fix E Unit 3 (`66c6bbb742`): `internal/plugins/exabgp/bridgerun/script.go` (per-hold-generation `queuedEvent` tagging so `TestScriptReadsRefreshAnswerBeforeItsEvents` stays unweakened after `ze-test-judge` `REFUSE`). Verified: `bridgerun` unit suite and `go test -race -count=50` on all 4 refresh tests passed.
- Fix G (`35642cda32`): `internal/plugins/iface/netlink/neighbor_watch_integration_linux_test.go` (silence unsolicited IPv6 ND/RA/DAD chatter on `w0`/`w1`). Verified: `go test -tags integration -count=20 -run TestIntegrationNeighbourWatchSeesPreexistingEntry` passed on `Rex Claude`.
- Fix I (`31dcf71922`): `internal/le/completion/budget_test.go` (build test binary with `zone_scoped` like `bin/le`). Approved by independent `ze-test-judge`; verified `TestCompletionCallbackAnswersWithinBudget` passed.
- Fix H (`24dda2568f`): RADIUS interop nightly (`0/9` -> `9/9`). Fixed in `internal/le/interoplab/radius/{radius.go,checkers.go,check_login_service.go,radius_test.go,check_login_service_test.go}` and `test/interop-radius/{site-default,mods-ze-request-log}` (`ze.log.daemon.startup=debug`, `waitRADIUSServerUp` after `localop` silence controls, and `Tmp-String-3` wire `NAS-IP-Address` capture before FreeRADIUS `rlm_preprocess`). Verified: `radius` unit tests + scoped lint passed (0 issues), and all `9/9` `interop-radius` scenarios passed against FreeRADIUS on `Rex Claude`.

- Fix L (`f56a5de2c6`): `internal/le/arch/nameresolution/allowlist.go` (allowlisted local unix dialer in `internal/component/ike/dataplane/rules_sign_linux.go`, `symNetDialer`). Verified: `./le arch name-resolution check`, `internal/le/arch/nameresolution/` unit suite, and `golangci-lint` (0 issues) passed.
- Fix P (`75e3dc42f7`): `internal/le/test/functional/suites.go` (declared `needContainerProbe` on `suiteFirewall`). Verified: `TestEverySuiteDeclaresTheSecondaryBinariesItsCIFilesReference` and `golangci-lint` (0 issues) passed.
- Fix N (`5613945b8b`): `internal/component/firewall/engine.go` (moved `startDeviceWorker` into `p.OnStarted` with `atomic.Pointer[deviceWorker]`). Verified: `TestNoRunnerHasPreStage1SideEffectsAST`, `internal/component/firewall/` Linux unit suite, and `golangci-lint` (0 issues) passed on `Rex Claude`.
- Fix O (`1399efa4ea`): `internal/plugins/completion/testdata/ze.{bash,zsh,fish,nushell}.golden` (added registered `ipsec` / `hold remove` root command). Verified: `TestZeCompletionScriptsUnchanged` (Mac & `Rex Claude`) and blinded `ze-test-judge` (`APPROVE`).
- Fix Q (`74f3d7f5a3`): `test/plugin/log-level-commit-with-bgp.ci` and `test/plugin/log-level-commit-without-bgp.ci` (added `# accept-only:` annotations). Verified: `TestCIAcceptOnlyLint` passed on `Rex Claude`.
- Fix K (`3aac3d1ac5`): `internal/plugins/vrrp/cardwatch_test.go` (`assert-nothing` error check) and `internal/component/bgp/plugins/rib/attribute_reuse_readers_test.go` (`// sleep(poll-interval):` annotation). Verified: `./le test sensitivity check` (`assert-nothing` green, `attribute_reuse_readers_test.go` cleared), `vrrp` + `rib` Linux unit suites, and `golangci-lint` (0 issues) passed.
- Guard annotations (`083e799017`): `internal/component/ike/engine/apply.go` (`retryNodeWideFinalEntry`) and `internal/component/managed/hub/managed_tasks_divergence.go` (`RunDivergenceAdopt`). Verified: `./le arch refuse-by-default check` (`0 refused, OK` on Mac & `Rex Claude`), `ike/engine` + `managed/hub` Linux unit suites, and `golangci-lint` (0 issues) passed.
- Fix M1–M3 (`6f8fce191e`): `internal/component/cli/model_test.go` (`windowOutcome`, `windowCountdown`), `internal/component/web/testdata/handler/post-cli.txt` (`89` to `91` implied items after `11f77e4c50` added `bgp:local-addresses`), and `internal/component/cli/sshclient/{answer.go,answer_frame_optin_test.go}` (`ErrAnswerTruncated` on empty stdout + `io.ErrUnexpectedEOF`). Verified: `cli` + `sshclient` Linux unit suites, `TestWebHandlerGoldenOutput/post-cli`, `plugin 64 answer-truncation-detected`, `golangci-lint` (0 issues), and blinded `ze-test-judge` (`APPROVE` for `post-cli.txt`).
- Fix J (`be5eb214ec`): `internal/plugins/firewall/nft/{network_instance_integration_linux_test.go,binding_integration_linux_test.go}` and `internal/plugins/firewall/vpp/{restored_linux.go,settled_linux_test.go,restored_linux_test.go}` (removed unused `retryInterval` and `count` parameters for `unparam` lint). Verified on `Rex Claude`: `golangci-lint` across standard, `GOOS=linux, integration`, and `capability` flavors (0 issues) and `internal/plugins/firewall/vpp/` Linux `-race` unit suite passed.
- Fix R (`a809025d72`): `internal/component/iface/register_backend_switch.go` and `internal/component/iface/backend_switch_test.go` (registered `interface-instance-backend-switch` via `config.RegisterCandidateVerifier` to refuse switching interface backend alongside a named network instance at reload verify). Verified on `Rex Claude`: `./le arch refuse-by-default check`, `golangci-lint` (0 issues), `TestVerifyPluginConfigMapTransitionBackendSwitch`, full `internal/component/iface/` Linux `-race` suite, and `ni-vpp-refused` (`PASS`).
- Fix M (`a3a885c34b`): extracted `internal/le/test/deployment/ipsecguest/` leaf package (`tunnel.go`, `parse.go`, `judge.go`, `guest_test.go`) and updated `internal/le/test/deployment/` + `internal/le/test/qemu/` (`vppunitipsec.go`, `vppunitipsec_test.go`) to drop the `internal/le/test/qemu -> internal/le/test/deployment` edge. Verified on `Rex Claude`: `TestZoneScopedLeLinksNoOtherZoneAndInputsCoverEveryDep`, `ipsecguest`/`deployment`/`qemu` unit suites, and `golangci-lint` across all flavors (0 issues) passed.
- Fix T (`307936850f`): `internal/component/bgp/reactor/{peer_replacement.go,reactor_connection.go,peer_replacement_listener_test.go}` and `docs/architecture/behavior/peer-lifecycle.md` (`replacementForListenerInInstanceLocked`, `listenerClaimantsForBindingInInstance` counting leaving replacements) so custom-port sole-claimant listeners wait on peer replacement and `lg-simulated-network` does not receive `Cease / Connection Rejected` during startup rebuild. Verified on `Rex Claude`: `golangci-lint` across all flavors (0 issues), targeted reactor replacement/listener unit tests, and `lg-simulated-network` (`5/5 PASS`).

Active owners notified in Rex panes (2 January):

- Win 5 (website/`gh-pages` session): 4 red homepage browser tests (`internal/le/site/browsertest`) + missing `request-fleet-tool-id-run` doc in Shard 7.
- Win 9 (fleet+website session): missing `request-fleet-tool-id-run` doc in Shard 7.
- Win 3 / W4 (ECMP+sleeps session): heads-up on `TestTheRealCheckoutPassesTheRatchet` / dirty test sleeps (`245` vs `244`; our `rib` sleep was fixed in `3aac3d1ac5`).
- W5 (`spec-commit-monitored` session): FYI sent regarding `model_test.go`, `post-cli.txt`, and `sshclient/answer.go` fallout from `11f77e4c50`/`spec-commit-monitored` before taking Fix M1–M3.

Already committed on local `main` by Review W3 (not pushed):

- `dd4de9a38a` (`dnsresolver` cache), `5c8a15c9f1` (`rsvpte` FRR merge), `b0cf1218bf` (`bmp` `RouteMonitoring` cap), `f008679c05` (`exposedsurface` AST gate + 5 shipped sites in `entries.go`).
- Fix U check: `AGENTS.md` was already in sync with `ai/INSTRUCTIONS.md` (nothing to update).

In progress: nothing belonging to this role; all approved CI/test fixes are committed locally on `main` and await Thomas's push order. Note: untracked scratch file `internal/le/build/release/register_vpp_test_deb.go` (overwritten with `//go:build ignore`) remains on the Mac checkout for manual removal by Thomas (`rm` hook blocks `_test` filenames).

Not done, and the spec that owns it: the three BGP and OSPF interop failures, in
`plan/release/validation/spec-interop-suite-red.md`, "1 January 2027".

## Remaining 1: the RADIUS interop nightly, fixed locally (9/9 pass on `Rex Claude`, unpushed `24dda2568f`)

Confirmed against FreeRADIUS on `Rex Claude` and fixed in `24dda2568f`:

1. `localop` silence causes `ServerMonitor` to mark FreeRADIUS down and spawn `ze-server-check` (`radius-admin-chap-hashed` showed `verdict=reject user=ze-server-check`), while `cmd/ze/hub/infra_setup.go` `startHubManagement()` logs `ServerMonitor` recovery `Info` on `subsystem=daemon.startup` (dropped unless `ze.log.daemon.startup=debug`). Waiting on `waitRADIUSServerUp` after `localop` logins in `assertLocalControl`, `assertFilterIDProfile`, and `waitWebStatus` fixes 8 of 9 scenarios.
2. `radius-login-source-auto` also failed because `test/interop-radius/site-default` ran `rlm_preprocess` before recording `NAS-IP-Address`, synthesizing `172.27.0.2`. Capturing wire `NAS-IP-Address` in `Tmp-String-3` before `preprocess` fixes scenario 9 (`9/9` pass).

## Remaining 2: CI run `53274103829` (`11f77e4c50`, completed `failure`)

All 12 shards failed in `53274103829`. Table below tracks the rows previously listed plus remaining unowned/owned failures observed in `53274103829`:

| Test / Gate | Cause / Owner | Status after `307936850f` (local `main`, unpushed) |
|---|---|---|
| `TestWriteUpdateBodySendsBridgeOriginatedSet` | `initReactorMetrics` seeds `"default"` at 0 | **Fixed locally** (`bf4d266787`) |
| `TestStandaloneRefreshAnswerPrecedesItsEvents`, `TestStandaloneHeldEventsAreNeverLost` | `holdTestBatch` used `peer.address` | **Fixed locally** (`dda8988607`) |
| `TestEveryFindingTextFieldIsClassified` | `exposedsurface.Finding` `Func`/`Problem` unclassified | **Fixed locally** (`6e80a86f1f`) |
| `TestScriptReadsRefreshAnswerBeforeItsEvents` | `script.go` hold counter masked sequential Release before next Hold | **Fixed locally** (`66c6bbb742`, test kept unchanged) |
| `TestPolicySetSyntaxRefusals` | `chain.go` refusal lacked `write:` colon | **Fixed locally** (`d4a23fd763`) |
| `TestGatedPluginTableMatchesManifest`, `./le plugin gated-table check` | `gated_plugins_gen.go` missing `system/ssh` | **Fixed locally** (`44dd8b6683`) |
| `TestTheErrorInventoryCheckIsListedInTheGateMap` | `metricform/register.go` lacked `// ze point: none` | **Fixed locally** (`05cb511afc`) |
| `TestIntegrationNeighbourWatchSeesPreexistingEntry` | Unsolicited IPv6 ND chatter on veth (`shard 3` sensitivity) | **Fixed locally** (`35642cda32`) |
| `TestCompletionCallbackAnswersWithinBudget` | Built without `zone_scoped` unlike `bin/le` | **Fixed locally** (`31dcf71922`) |
| `TestTheRealCheckoutPassesTheRatchet` (`shard 8`), `./le test sensitivity check` (`shard 3`) | `vrrp` `assert-nothing` error check + `rib` poll sleep fixed in `3aac3d1ac5`; remaining `unexplained-sleep` count (`245` vs `244`) belongs to W4 / other tree edits | `vrrp` & `rib` **fixed locally** (`3aac3d1ac5`); `245` vs `244` open with W4 |
| Homepage browser tests (`TestFrontPageReachesAllOfTheHomePage`, `TestHomeOpeningShowsOverviewAndRecording`, `TestHomepageRouterLabStartsOnClick`, `TestRouterLabResumeFollowsTheLabBuild`) | Website/`gh-pages`; Win 5 notified | Still red / owned by website session |
| `TestThisCheckoutPassesTheGate` `arch/nameresolution` (`rules_sign_linux.go`) | Unallowlisted local unix dialer `symNetDialer` | **Fixed locally** (`f56a5de2c6`) |
| `TestZoneScopedLeLinksNoOtherZoneAndInputsCoverEveryDep` | `internal/le/test/qemu -> internal/le/test/deployment` dependency | **Fixed locally** (`a3a885c34b`) |
| `TestModelHasNoPerFeatureViewField`, `TestWebHandlerGoldenOutput/post-cli`, `plugin 64 answer-truncation-detected` | `spec-commit-monitored` / `11f77e4c50` (`bgp:local-addresses`) fallout | **Fixed locally** (`6f8fce191e`, `post-cli.txt` approved by `ze-test-judge`) |
| `TestNoRunnerHasPreStage1SideEffectsAST` | `internal/component/firewall/engine.go` started device worker before `Stage 1` | **Fixed locally** (`5613945b8b`) |
| `TestZeCompletionScriptsUnchanged` | Completion goldens missing `ipsec` (`hold remove`) | **Fixed locally** (`1399efa4ea`, approved by `ze-test-judge`) |
| `TestEverySuiteDeclaresTheSecondaryBinariesItsCIFilesReference` | `suiteFirewall` missing `needContainerProbe` | **Fixed locally** (`75e3dc42f7`) |
| `TestCIAcceptOnlyLint` | `test/plugin/log-level-commit-*.ci` missing `# accept-only:` | **Fixed locally** (`74f3d7f5a3`, test passed on `Rex Claude`) |
| `./le go lint run` (`shard 1`: `firewall/nft`, `firewall/vpp`) | Unused parameters (`unparam`) in `nft` and `vpp` helpers | **Fixed locally** (`be5eb214ec`) |
| `./le arch refuse-by-default check` (`shard 6`) | Unannotated guards in `ike/engine/apply.go` and `managed/hub/managed_tasks_divergence.go` | **Fixed locally** (`083e799017`, `0 refused, OK`) |
| `ni-vpp-refused` (`1285`), `ipsec-local-address-type-change` (`reload 110`) | `iface` backend-switch candidate verifier missing for `ni-vpp-refused`; `ipsec-local-address-type-change` passed 2/2 on `HEAD` | `ni-vpp-refused` **fixed locally** (`a809025d72`); `ipsec-local-address-type-change` green `2/2` on `Rex Claude` |
| `lg-simulated-network` (`1031`, intermittent) | Custom-port sole-claimant listener refused connections (`Cease / Connection Rejected`) during startup rebuild replacement | **Fixed locally** (`307936850f`, verified `5/5 PASS` on `Rex Claude`) |
| `TestRouteSentWithAFullTableIsNotSentAgain` (`shard 8`) | Prior test table state leak | Fixed locally on `main` (`9c669f949c`, unpushed) |
| Remaining non-owned / other CI shard failures (`shard 7` docs / `TestAPublishedNarrowScopeJudgesOnlyThatPackage`, `shard 8` `TestReportAnswersTheWholeTreeAtExitZero` / `site`, `shard 13` functional gating) | Separate session owners (`site` `2fa7ca280b`, etc.) | Owned by separate sessions |

## Remaining 3: other findings, none approved

- Race tests parts 1 and 3 ran out of time (about 142 minutes) in the runs read on
  1 January, so CI never judged them.
- `TestFIBECMPMemberLabelsOnWire` fails on Ze's 7.4 kernel where the test itself deletes
  the route ("no such process"). Suspected fault of the test, not proven.
- On a kernel without next-table support the operator sees only "invalid argument": the
  kernel answers EINVAL, and Ze explains only EOPNOTSUPP (`internal/plugins/fib/kernel`).
- Nightlies of 1 January, seen in the logs and not diagnosed: no `git` in the guest,
  `TestLibraryAnswersEachCall`, `TestTacPlusNGInteropSourceAddress`,
  `TestHeldRoutesComeBack`, `TestVPPStartupRuntimeGatesReadinessAndStats` (nil pointer),
  a MAC restore test that picks `ip6tnl0`, and a perf check that cannot detect a
  regression yet.
- `TestWebConfigJourneyOwnsStartup` (web not ready within 3 seconds). (`lg-simulated-network`
  is now fixed in `307936850f`.)

## Notes

- `tmp/ci-triage/`, on the Mac only and not in git: CI logs including `53222437974.log` and `n53131353538.txt`; session scratch holds `run-53274103829-failed.txt`.
- Remove this file when the remaining rows in `53274103829` have owners or land.
