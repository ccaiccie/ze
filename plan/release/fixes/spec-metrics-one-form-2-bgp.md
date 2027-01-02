# Spec: metrics-one-form-2-bgp

| Field | Value |
|-------|-------|
| Status | in-progress |
| Scope | plugin |
| Priority | P1 |
| Subsystem | bgp |
| Release reason | Monitoring reports wrongly today, and a rename after the first release breaks the dashboards and alerts of every operator |
| RFC gaps | - |
| Depends | plan/release/fixes/spec-metrics-one-form-0-umbrella.md |
| Phase | 1/7 |
| Handoff | - |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

Second child of `plan/release/fixes/spec-metrics-one-form-0-umbrella.md`. It converts all 126 metrics marked `2` in `docs/plugin-development/metric-names.tsv` to Ze's one-form subjects (`docs/plugin-development/metrics.md`), fixes the monitoring faults recorded for BGP, BGP plugins, System RIB, Loc-RIB, Import Policy, and Redistribute, unifies the two temporary `bgp_peer` subjects added during Child 1 (`ze_bgp_peer_state` and `ze_bgp_peer_routes_total`) onto target `peer`, and extends the shared metrics code with `NumberHistogram` so per-peer duration histograms belong to their subjects.

What is wrong today in Child 2's scope:

- `ze_rib_routes_in` and `ze_rib_routes_out` disappear when a peer goes down, and `ze_rib_route_inserts_total` / `ze_rib_route_withdrawals_total` never count routes arriving on the in-process DirectBridge path.
- `ze_peer_session_flaps_total`, `ze_peer_sessions_established_total`, `ze_peer_notifications_*_total`, and most per-peer counters appear only on the first event, so `increase()` and `rate()` miss the first occurrence.
- `ze_peer_notifications_received_total` and `ze_peer_notifications_sent_total` expose the peer-chosen `subcode` label, creating unbounded cardinality outside Ze's control.
- `ze_bgp_prefix_count`, `ze_bgp_prefix_warning_exceeded`, and `ze_bgp_prefix_ratio` keep stale values after a session ends, carry a `mode` label that changes on reload, and overload `0` on `ze_peer_filter_data_wait`, `ze_peer_address_wait`, `ze_bgp_prefix_stale`, and `ze_bgp_prefix_warning_exceeded`.
- `ze_gr_active_peers` and `ze_gr_stale_routes` are registered and cleaned up in `bgp-gr` without ever being written.
- Two BGP peers sharing an address on different ports collide on bare-IP labels in `reactor_metrics.go`, `loopdetect`, and `fwdPool`, while `deletePeerGauges` and `removePeerInInstanceLocked` leave `openInEstablished`, `pathsLimitRefused`, `pathsLimitElectionFailed`, `loopdetect`, and dynamic/journaled peers behind.
- `ze_forward_congestion_events_total`, `ze_forward_congestion_resumed_total`, and `ze_bgp_overflow_ratio` report every VRF peer under `network_instance="default"`.
- `ze_info` uses `router_id`, `local_as`, and `network_instance` labels that change series identity on reload.
- `ze_rpki_sessions_active` and `ze_rpki_vrps_cached` overload `0` across unconfigured, disconnected, and expired cache states.
- `ze_rib_view_ready` collapses six distinct runtime states into `0` and `1`.
- `ze_rib_l3vpn_*` omits `network_instance` and double-counts non-BGP exports under `ze_rib_l3vpn_exported_routes_total`.
- `ze_bgp_redistribute_announcements` and `ze_bgp_redistribute_withdrawals` lack `_total`, omit `source` and `destination`, and are double-incremented by replays.
- `ze_locrib_shard_*` and `ze_rib_bestprev_shard_depth` fan out across up to 64 CPU shards per family and table, while `locrib.SetMetricsRegistry` is disconnected in production except for `sysrib` wiring.

Five reactor metrics (`ze_uptime_seconds`, `ze_plugin_startup_seconds`, `ze_api_ready_seconds`, `ze_config_reloads_total`, `ze_config_reload_errors_total`) carry child `5` in `docs/plugin-development/metric-names.tsv` and stay as they are until Child 5.

## Required Reading

### Architecture Docs
- [ ] `plan/records/ruling-metric-series-always-present.md` - owner ruling for metric presence and form
  -> Decision: an object keeps all its metrics for its full life, each situation has its own state, and no series is dropped on failure.
  -> Constraint: BGP peer labels use the configured peer name plus `network_instance`, NOTIFICATION `subcode` is dropped, and no rate gauge duplicates a total counter.
- [ ] `docs/plugin-development/metrics.md` - naming policy, design decisions, and `MustDeclareSubject` contract
  -> Constraint: every number shares `about` with a subject state list that includes `unreadable`, detail label `state` is reserved for `ze_<target>_state`, and closed options cannot come from untrusted wire input.
- [ ] `ai/doors/system.md` - platform registration, compile tags, and internal/external process boundaries
  -> Constraint: all 8 BGP plugins (`rib`, `adj_rib_in`, `gr`, `watchdog`, `rpki`, `bmp`, `role`, `filter_community`) and `sysrib` run both in-process and forked, so every subject must survive `metrics-publish` serialization.
- [ ] `docs/architecture/bgp/README.md` - BGP engine boundaries and `ze_bgp` compile gate
  -> Constraint: reactor metrics stay in `internal/component/bgp/`, while plugin metrics stay in their plugin packages under `internal/component/bgp/plugins/`.
- [ ] `docs/architecture/behavior/fsm.md` and `docs/architecture/behavior/peer-lifecycle.md` - RFC 4271 FSM vs supervisor lifecycle and dial/backoff timing
  -> Constraint: RFC 4273 state names (`idle`, `connect`, `active`, `opensent`, `openconfirm`, `established`) stay intact alongside the supervisor lifecycle (`held`, `stopped`, `connecting`, `passive`, `established`, `idle-hold`).
- [ ] `docs/architecture/rib/unified-locrib.md` and `docs/architecture/plugin/rib-storage-design.md` - Loc-RIB shards, import policy metrics, `bgp-rib` storage, and L3VPN PE
  -> Constraint: non-BGP L3VPN VRFs also carry `l3vpn` import/export state; DirectBridge `rib_structured.go` is a sibling of pool-based `rib.go`.
- [ ] `docs/architecture/pool-architecture.md` - `pool.AllNamedPools()` single source of truth for `bgp-rib` attribute tables
  -> Constraint: `attr_pool` counts are read from `pool.AllNamedPools()` as cumulative monotonic totals via `NumberRawTotal`.
- [ ] `docs/architecture/meta/role.md`, `docs/architecture/meta/filter-community.md`, `docs/architecture/bgp/filter-path-asn.md`, and `docs/architecture/bgp/as112-coordination.md` - BGP filter/role/watchdog bounds and instance isolation
  -> Constraint: `filter_path_asn` runs in-process on `policychain` even when its CLI runs forked, so its metrics use daemon injection or daemon config delivery.
- [ ] `docs/architecture/plugin/plugin-relationships.md` and `docs/architecture/bgp/protocol-event-capture.md` - BMP sender/receiver contracts and capture queue drop reporting
  -> Constraint: `bgp-bmp` compiles under `ze_bgp && ze_bmp` and exposes collector, listener, and client targets without monitoring per-peer monitored addresses on remote BMP feeds.

### RFC Summaries (Scope: plugin)
- [ ] `standards/rfc/short/rfc4271.md` - BGP FSM states and `ConnectRetryCounter` semantics
  -> Constraint: `ze_peer_attempts{about="session"}` remains a gauge because RFC 4271 Section 8.2.2 resets it to zero on start/stop.
- [ ] `standards/rfc/short/rfc7947.md`, `standards/rfc/short/rfc9234.md`, and `standards/rfc/short/rfc9774.md` - Adj-RIB-In filtered routes, BGP Role OTC codes, and AS_SET withdrawal counting
  -> Constraint: exact error/reason keywords (`leak`, `malformed-otc`, `otc-present`, `private-otc`, `source-role`, `export-set`, `role-unrecorded`) stay unchanged.

**Key insights:**
- Child 1's unchecked `subjectSet` collector already supports two subjects sharing one scrape name with different label tuples (for example `peer, network_instance` and `peer, network_instance, family`), removing the need for separate `ze_peer_family_*` names.
- Adding `NumberHistogram` to `internal/core/metrics` lets peer dial, connect-attempt, and backoff histograms share `ze_peer_duration_seconds{peer,network_instance,about="lifecycle",phase}` inside the reactor process while checking kind uniqueness against gauges and counters.
- Dynamic subjects whose closed option list is unknown at package `init()` (`daemon/build` version from `version.Release()`, and protocol lists from `redistevents.ProtocolNames()`) declare once via `metrics.DeclareSubject` under `sync.Once` during component initialization.

## Current Behavior (MANDATORY)

**Source files read:**
- `internal/core/metrics/subject_declare.go`, `subject.go`, `subject_number.go`, `subject_objects.go`, `subject_scrape.go`, `subject_publish.go`, `subject_sent.go`, `subject_owner.go` - subject declaration validates counters, raw totals, and gauges; histograms are not yet supported and `pkg/plugin/rpc/metrics.go` rejects histograms on subjects.
- `internal/component/bgp/reactor/reactor_metrics.go`, `peer_stats.go`, `session_prefix.go`, `reactor_peers.go`, `reactor_dynamic.go`, `reactor.go`, `instance.go` - registers 57 Child 2 vectors plus 5 Child 5 vectors; uses `ip:port` on 3 gauges, bare IP on all other peer metrics, `default` on `fwdPool` callbacks, and incomplete manual `Delete` loops on peer removal.
- `internal/component/bgp/plugins/rib/rib.go`, `refused_route_metric.go`, `rib_l3vpn_pe.go`, `rib_l3vpn_label.go`, `config_tx.go`, `rib_structured.go` - declares `ze_bgp_peer_*` under target `bgp_peer`, polls `ze_rib_routes_in`/`out` and deletes disconnected peers on 10s ticks, omits `network_instance` on L3VPN PE counters and SRv6 exclusions, and misses insert/withdraw increments on `rib_structured.go`.
- `internal/component/bgp/plugins/adj_rib_in/metrics.go`, `refused_route_metric.go` - declares `bgp_peer` temporary target and lazy bare-IP `ze_adjribin_*` counters/gauges.
- `internal/component/bgp/plugins/gr/gr.go`, `gr_removal.go` - registers 3 vectors; 2 (`ze_gr_active_peers`, `ze_gr_stale_routes`) are never written.
- `internal/component/bgp/plugins/{watchdog,rpki,bmp,role,filter_community,filter_path_asn}/metrics.go` and `rpki.go` / `watchdog.go` / `bmp.go` - register per-plugin raw vectors without `OnConfigComplete` or unified state subjects (`watchdog` has no `OnConfigComplete`, `rpki` zeroes both gauges across missing/expired/unconfigured states).
- `internal/component/bgp/reactor/announce_metrics.go`, `loopdetect/loop_metrics.go`, `filterapi/metrics.go` - package-global `atomic.Pointer` legacy vectors wired from `reactor.go`.
- `internal/component/sysrib/sysrib.go`, `doctor_route_view.go` - registers `ze_systemrib_*` and `ze_rib_view_*` (`routeViewHealthState` already models all 6 discrete states).
- `internal/core/rib/locrib/metrics.go`, `policy_metrics.go` and `internal/component/policy/register.go` - `locrib.SetMetricsRegistry` is only called in unit tests; `SetPolicyMetricsRegistry` binds `redistevents.ProtocolNames()` via `policy`.
- `internal/plugins/redistribute/redistribute.go`, `replay.go` - core dispatch increments counters lacking `_total` and destination/source labels, and `dispatchReplayed` double-counts announcements.

**Behavior to preserve:**
- CLI `show metrics`, `show bgp`, `show rib`, and doctor check outputs, names, and severity codes remain intact.
- Exact RFC 4271 / 4273 / 9234 / 7947 / 9774 protocol state names and filter evaluation results remain unchanged.
- Existing `ze_bgp_peer_*` behavior of `adj-rib-in` and `rib` is preserved cleanly under unified target `peer`.
- The 5 Child 5 metrics in `internal/component/bgp/reactor/reactor_metrics.go` stay registered through `metrics.Registry` until Child 5 converts them.

**Behavior to change:**
- Replace all 124 kept/merged/split Child 2 metrics with declared `metrics.Subject` series under `docs/plugin-development/metric-names.tsv` rules, and delete dead `ze_gr_active_peers` and `ze_gr_stale_routes`.
- Unify `rib` and `adj-rib-in` refused-route subjects from `target="bgp_peer"` to `target="peer"`.
- Add `NumberHistogram` support to `internal/core/metrics` for in-process subjects.
- Remove the 126 Child 2 rows from `docs/plugin-development/metric-names.tsv`.

## Existing Mechanisms (MANDATORY)

| Mechanism | Where (file + symbol, or page + section) | What it does today | This spec (extends, replaces, or does not apply, with the reason) |
|-----------|------------------------------------------|--------------------|-------------------------------------------------------------------|
| Subject declaration and scrape collector | `internal/core/metrics/subject_declare.go`, `subject_scrape.go`, `subject_number.go`, `subject_owner.go`, `subject_publish.go` | Validates, stores, snapshots, and scrapes `State`, `NumberCounter`, `NumberRawTotal`, and `NumberGauge` per object | Extends: adds `NumberHistogram` with closed bucket bounds, `kind` conflict guard on `subjectName`, `HistogramOf`, and `dto.Histogram` serialization |
| Forked plugin subject forwarding | `pkg/plugin/sdk/metrics_subjects.go`, `internal/component/plugin/server/dispatch_metrics_subjects.go` | Declares, updates, and completes subjects across external process RPC using `metrics-publish` | Does not change: none of the Child 2 forked plugins declares a `NumberHistogram`, so existing counter/gauge/state forwarding carries all Child 2 plugin subjects |
| Temporary `bgp_peer` subject | `internal/component/bgp/plugins/rib/refused_route_metric.go`, `internal/component/bgp/plugins/adj_rib_in/refused_route_metric.go` | Declares refused received-route counters under `target="bgp_peer"` with `Extend` and `Reconcile` | Replaces target: unifies both subjects to `target="peer"` now that reactor legacy `ze_peer_state` is converted |
| Peer config and group name helper | `internal/component/bgp/plugins/rib/config_tx.go` `metricPeerNames`, `adj_rib_in/refused_route_metric.go`, `gr/gr_stale_time_limit.go` | Maps static peers by config name, CLI peers by `peer-<addr>`, and dynamic peers by group or `dyn-<addr>` | Extends: reactor uses config `settings.Name` (and `dyn-<addr>` for active dynamic members), while plugins keep group aggregation |
| Protocol registry for pre-bound metrics | `internal/core/redistevents` `ProtocolNames`, `internal/core/rib/locrib/policy_metrics.go` `SetPolicyMetricsRegistry` | Enumerates registered routing protocols after package `init()` | Extends: `daemon/import-policy`, `service/redistribute`, and `service/replay` bind closed `source`/`destination` detail options from `ProtocolNames()` via `DeclareSubject` |
| Attribute pool inspection list | `internal/component/bgp/plugins/rib/pool/reference.go` `AllNamedPools` | Returns the 11 named attribute tables and their cumulative figures | Extends: drives `daemon/attribute-pool` detail options (`pool`) and `NumberRawTotal` readings |
| Package-local manual vector helpers and delete loops | `reactor_metrics.go`, `peer_stats.go`, `session_prefix.go`, `rib.go`, `gr.go`, `rpki.go`, `bmp/metrics.go`, `watchdog.go`, `role/metrics.go`, `filter_community/metrics.go`, `filter_path_asn/metrics.go`, `sysrib.go`, `locrib/metrics.go`, `redistribute/metrics.go` | Hold separate `atomic.Pointer` metric structs and hand-written `Delete(...)` loops | Replaces: removes manual vectors and stale-deletion loops for all 126 Child 2 metrics |

## Design documents

| Document | Section | Derived from | Binding statement | Verdict | How this design stands against it |
|----------|---------|--------------|-------------------|---------|-----------------------------------|
| `docs/plugin-development/metrics.md` | Design decisions | owner rule | "An object that exists has every metric of its kind, always" | agrees | Every BGP peer, family, network instance, route table, collector, listener, client, service, and daemon subject appears upon config/object creation and disappears only on removal or `OnConfigComplete` reconciliation |
| `docs/plugin-development/metrics.md` | Design decisions | owner rule | "Every metric of Ze's own has one form" | agrees | All 124 retained metrics use `ze_<target>_<type>{<target>, about, ...}`; the 2 dead `ze_gr_*` gauges are removed |
| `docs/plugin-development/metrics.md` | Design decisions | owner rule | "The name from the configuration says which BGP peer a metric is about" | agrees | All per-peer metrics use configured `settings.Name` (and `peer-<addr>` / `dyn-<addr>` or dynamic group name), eliminating `ip:port` and bare-IP collisions |
| `docs/plugin-development/metrics.md` | Design decisions | owner rule | "A label holds only values that Ze or its configuration lists" | agrees | Notification `subcode` is dropped and BMP `client` keeps only the remote router address |
| `docs/architecture/behavior/fsm.md` | States | `internal/component/bgp/fsm` | "Prometheus publishes the RFC 4273 numbers in `ze_peer_fsm_state`" | departs | Replaced by `ze_peer_state{peer,network_instance,about="session",state}` with word states (`idle`, `connect`, `active`, `opensent`, `openconfirm`, `established`, `unreadable`) and configured peer name; RFC 4273 integer codes remain documented in the state table for SNMP/CLI reference |
| `docs/architecture/behavior/fsm.md` | ConnectRetryCounter | `internal/component/bgp/fsm` | "`ze_bgp_connect_retry_counter` gauge (`docs/guide/monitoring.md`). It is a gauge rather than a counter because the zeroing clauses make the value go down, which a Prometheus counter may not do." | departs | Renamed to `ze_peer_attempts{peer,network_instance,about="session"}` under `about="session"`, keeping gauge semantics for RFC 4271 reset behavior |
| `docs/architecture/behavior/peer-lifecycle.md` | Design decisions | derived from `internal/component/bgp/reactor` | "we should treat process creating routes like peers when looking at the EOR marker" | agrees | Preserved; no change to initial sync or EOR rules |
| `docs/architecture/behavior/peer-lifecycle.md` | The wait for the local address | `internal/component/bgp/reactor` | "`Peer.addressWait` holds the address and the time the wait began, and the gauge `ze_peer_address_wait`" | departs | `ze_peer_address_wait` and `ze_peer_filter_data_wait` become explicit `ze_peer_state` subjects (`local-address` and `import-filter-data`), and dial/attempt/backoff histograms merge into `ze_peer_duration_seconds{about="lifecycle",phase}` beside `ze_peer_events_total{about="session",event="connect-attempted"}` |
| `docs/architecture/bgp/filter-path-asn.md` | The counter | `internal/component/bgp/plugins/filter_path_asn` | "One metric: `ze_filter_path_asn_rejects_total`, a CounterVec labeled `direction` (import, export), `position` (direct, transit, origin, nth, regex, unspecified) and `reason` (listed-asn" | departs | Replaced by `ze_network_instance_routes_total{network_instance,about="reject-asn",direction="in"|"out",result="<position>"}`, dropping constant `reason="listed-asn"` and scoping every counter by `network_instance` |
| `docs/architecture/pool-architecture.md` | Design decisions | derived from `internal/component/bgp/plugins/rib` | "Each path attribute has a table of its own" | agrees | Preserved; `pool.AllNamedPools()` remains the sole table inventory |
| `docs/architecture/pool-architecture.md` | The worker | `internal/component/bgp/plugins/rib` | "`show metrics pool` and the `ze_attr_pool_*` gauges read it, so a table added there is in both, under one name." | departs | `ze_attr_pool_intern_total` and `ze_attr_pool_dedup_hits_total` become `ze_daemon_attributes_total{about="attribute-pool",pool,result}` (`NumberRawTotal` counters) and `ze_attr_pool_slots_used` becomes `ze_daemon_attributes{about="attribute-pool",pool}` |
| `docs/architecture/rib/unified-locrib.md` | Design decisions | derived from `internal/core/rib/locrib` and `internal/component/sysrib` | "external plugin which may need what the RIB need are out of scope ATM." | agrees | Subject metrics work identically across internal and forked `sysrib` and `bgp-rib` processes |
| `docs/architecture/rib/unified-locrib.md` | The decisions | `internal/core/rib/locrib` | "The shard metrics `ze_locrib_shard_inserts_total`, `ze_locrib_shard_removes_total`, `ze_locrib_shard_lookups_total` and `ze_locrib_shard_depth` carry the labels `table`, `family` and `shard`." | departs | Consolidated per `(route_table, family)` as `ze_route_table_prefixes{route_table,family,about="loc-rib"}` and `ze_route_table_operations_total{route_table,family,about="loc-rib",operation}`, dropping CPU-dependent `shard` labels |
| `docs/architecture/rib/unified-locrib.md` | The decisions | `internal/core/rib/locrib` | "`ze_rib_policy_hidden_paths{source}` moves when a stored path changes between hidden and selectable or a hidden path is removed, and `ze_rib_policy_rejected_total{source,chain}` counts every producer offer a chain rejects." | departs | Replaced by `ze_daemon_paths{about="import-policy",source}` and `ze_daemon_paths_total{about="import-policy",source,chain,result="rejected"}` |
| `docs/architecture/plugin/rib-storage-design.md` | Design decisions | derived from `internal/component/bgp/plugins/rib` | "The RIB owes no order between different prefixes it sends together" | agrees | Selected-batch and route-count subjects make no ordering assertion between prefixes |
| `docs/architecture/plugin/rib-storage-design.md` | SRv6 Service SID resolvability policy and metrics | `internal/component/bgp/plugins/rib` | "`SetMetricsRegistry` registers `ze_rib_srv6_sid_unresolvable_exclusions_total` (CounterVec labeled by `family`)" | departs | Replaced by `ze_network_instance_paths_total{network_instance,family,about="bgp-best-path",result="srv6-sid-excluded"}` and `ze_network_instance_peers{network_instance,about="bgp-rib",status="failed"}` |
| `docs/architecture/meta/role.md` | Design decisions | derived from `internal/component/bgp/plugins/role` | "Follow the RFC, BIRD and FRR for a private-ASN OTC at the Internet edge" | agrees | Preserved; failure reasons map identically to `result` options |
| `docs/architecture/meta/role.md` | Observability | `internal/component/bgp/plugins/role` | "`ze_role_route_rejects_total{reason}`" | departs | Merged with `ze_role_route_suppressions_total{reason}` into `ze_network_instance_routes_total{network_instance,about="role",result}` under directional result names |
| `docs/architecture/update-building.md` | Design decisions | derived from `internal/component/bgp/reactor` | "Gate draft-simpson 0x0800 FlowSpec MP_REACH next-hop emission" | agrees | Unaffected by metrics form changes |
| `docs/architecture/update-building.md` | Local Duplicate Evidence in the Shared Adj-RIB-Out | `internal/component/bgp/reactor` | "the per-peer counter `ze_bgp_adj_rib_out_suppressed_total{peer,network_instance}` on `/metrics`" | departs | `suppressed`, `withheld`, and `held-for-rib` merge into `ze_peer_routes_total{peer,network_instance,about="session",result}` alongside `ze_peer_routes{peer,family,network_instance,about="rib-family",direction="out"}` and `ze_peer_routes_total{peer,network_instance,family,about="paths-limit",result="unranked"}` |
| `docs/architecture/bgp/protocol-event-capture.md` | The bounds | `internal/component/bgp/reactor` | "exported as `ze_bgp_capture_dropped_events_total`, labelled by `peer` and `network_instance`" | departs | Replaced by `ze_peer_records_total{peer,network_instance,about="capture",result="dropped"}` with state `about="capture"` |
| `docs/architecture/core-design.md` | Design decisions | derived from `internal/component/bgp/reactor` | "Ze always starts" | agrees | Metrics subjects are declared cleanly at init and never stop daemon startup on missing peer resources |
| `docs/architecture/core-design.md` | Route Metadata and Modification Accumulator | `internal/component/bgp/reactor`, `internal/component/bgp/filterapi` | "Each suppression increments `ze_bgp_update_modify_failed_total{reason}`" | departs | Moves to `ze_network_instance_routes_total{network_instance,about="bgp",direction="out",result="modify-*"}` alongside `ze_daemon_errors_total{about="bgp-update-edit",operation}` |
| `docs/architecture/core-design.md` | Redistribute Late-Join Replay | `internal/plugins/redistribute` | "Replays increment `ze_bgp_redistribute_replay_total{source,network_instance}`." | departs | Moves to `ze_service_routes_total{service="redistribute",network_instance,about="replay",source}` |
| `docs/plugin-development/metrics.md` | Design decisions | decision row | "The Netdata-compatible metrics keep the names and the labels of Netdata as they are" | agrees | Not touched |
| `docs/plugin-development/metrics.md` | Design decisions | decision row | "The first row above is narrowed for a feature that an object does not use." | agrees | Optional peer/instance subjects (`prefix-maximum`, `capture`, `rpki-origin`, `rpki-aspa`, `l3vpn`, `graceful-restart`) use `not-configured` and omit numbers until configured |
| `docs/plugin-development/metrics.md` | Design decisions | decision row | "Ze publishes no value" | agrees | Not touched: no rate metric is added |
| `docs/architecture/update-building.md` | Design decisions | decision row | "A condition-flip rebuild of a direct row" | agrees | Not touched |
| `docs/architecture/update-building.md` | Design decisions | decision row | "Preserve LLGR_STALE on every further advertisement" | agrees | Not touched |
| `docs/architecture/update-building.md` | Design decisions | decision row | "Toward an IBGP neighbour without LLGR whose" | agrees | Not touched |
| `docs/architecture/pool-architecture.md` | Design decisions | decision row | "A released value is not freed at once." | agrees | Not touched |
| `docs/architecture/pool-architecture.md` | Design decisions | decision row | "A node of the AS path tree holds two AS numbers" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | decision row | "Every engine operation names the message it carries" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | decision row | "Engine-to-plugin event delivery never drops events on queue overflow" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | decision row | "At boot, a plugin that only an optional dependency edge loads" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | decision row | "Narrow exception to the 2026-11-23 bus-filter profile rule" | agrees | Not touched |
| `docs/architecture/ospf/ospf-ext-6-ti-lfa.md` | Design decisions | decision row | "When a primary link fails, fib-kernel itself rewrites" | agrees | Not touched |
| `docs/architecture/ospf/ospf-ext-6-ti-lfa.md` | Design decisions | decision row | "Fast-reroute metrics are split by layer" | agrees | Not touched (OSPF/FIB belong to Child 3 and Child 5) |
| `docs/architecture/route-selection.md` | Design decisions | decision row | "The BGP RIB resolves next hops against directly connected networks" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "we should use/store the hash of the yang we pre-compiled" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A fresh download generates the built-in YANG cache on its first build." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The interactive CLI and config editor follow shell key conventions" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The settings a client gives feature X" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "BGP BFD leaves" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "BFD client grammar across BGP, OSPFv2/OSPFv3, and static routes" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A session editor (SSH, attached console) offers adoption" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The adoption offer is by identity (account and origin)." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Adopting requires the `config set` permission" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Only the sessions of the same user and the same origin are offered" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The config editor's session verbs are verb first" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The allow and deny source lists of a service are checked by the service itself" | agrees | `ze_listener_connections_total{listener="bmp",about="bmp-source-access"}` counts refusals from the shared source-access checker |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "WireGuard, whose socket the kernel holds" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "is Ze's one named list of addresses and prefixes." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Refuse the commit: a deny, drop or reject rule that names an empty address group" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "One keyword, `none`, may stand alone" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A deny, drop or reject rule whose own address list is the literal" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "is superseded where it refuses a blocking rule naming a group that holds `none`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Every named definition a config references by `@name` lives under `policy`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "An address group names each source of its members by the form of its entries" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A list may name a defined empty group alongside other members." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Keep `address-group` with `cidr`, `port-group` with `port`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A nonempty group with no address of the table" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The longest matching prefix wins across service" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Equal-length matches on both service lists deny access." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "A management access change that would lock out the committing session" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Protect the entire `policy` root against data-plane pruning at startup." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Investigate chained set lookups and XFRM marks" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "An address group has at most one membership source" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "An address group `url` accepts HTTP and HTTPS" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Use the group-level `invert yes` modifier" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "`invert yes` applies to `cidr`, `dns`, `url`, `country` and `dynamic`." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The 2026-12-12 row above is narrowed under the Linux" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "beside `address-group`, `port-group`, `interface-group`, `mark-group` and `mac-group`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Add `external` as a 6th mutually exclusive firewall-augmented membership source" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The two 2026-12-18 rows above are superseded where they add" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "When the same YANG structure or type is needed in two places" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Use `tcp-mss` for the fixed MSS" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Every service that contacts a configured server states the source address" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The source address of the row above is set on each server" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Ze has no built-in server." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "An IPsec peer that Ze connects to follows the source address rule" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Completion lists the well-known public DNS servers" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "On a service that binds its own listeners" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The 2026-12-12 `policy` root protection row above stands" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "The shared draft of the session editor keeps the full text" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Pending changes carry no numbers" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "When Ze cannot tell what the operator meant" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "An entry renamed, saved, and renamed again shows as two pending changes." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "When you delete an entry in which a colleague had saved an edit" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "`discard saved all` clears a shared draft that Ze cannot read." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "`discard force <path>` confirms a discard that Ze stopped." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "Resuming a session that clashes with the current one saves the deletes and renames" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | decision row | "`commit monitored <seconds>` exchanges heartbeats over the SSH connection" | agrees | Not touched |
| `docs/architecture/address-group-owner.md` | Design decisions | decision row | "Replace `firewall domain-group` with an address group" | agrees | Not touched |
| `docs/architecture/address-group-owner.md` | Design decisions | decision row | "Move the bounded change log for sourced address groups" | agrees | Not touched |
| `docs/architecture/address-group-owner.md` | Design decisions | decision row | "When a downloaded address list (URL, DNS, country, or IRR) has no stored data" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "The short form at the edge of the tree is a screen display only." | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "A list the printer groups into one multi-entry block prints its entry" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "A validation hint whose line is the line that opens a context" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "A deactivated list entry never shares its key with another entry" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "`ze config edit -f` refuses a config name the folder's store holds" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "`connection md5` of a BGP peer, a group and a dynamic group holds" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "A BGP configuration where the address of a single peer is inside" | agrees | Not touched |
| `docs/architecture/config/syntax.md` | Design decisions | decision row | "A duplicate watchdog route, or a watchdog route of an address family" | agrees | Not touched |
| `docs/architecture/provisioning/image-server.md` | Design decisions | decision row | "An enabled image server names the interfaces it listens on" | agrees | Not touched |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | decision row | "With no daemon running, a command that parses a config starts each declared external program" | agrees | Not touched |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | decision row | "Every Ze routing plugin" | agrees | All VRF-aware BGP plugins keep `network_instance` on their objects |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | decision row | "A commit or a reload that fails leaves everything as it was" | agrees | `Extend` during apply followed by `Reconcile` on `OnConfigComplete` reverts added objects on rollback |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | decision row | "A commit succeeds only when its work is done." | agrees | Not touched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | decision row | "Plugins apply a configuration change in the order they depend on each other, and undo it in the reverse order." | agrees | Not touched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | decision row | "keeps one exception: a commit with a missing network card is accepted" | agrees | Not touched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | decision row | "keeps two exceptions for routing-dependent plugins" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "The pipe wins: a command path names the subject and stops" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A pipe operation works on the answer of the command before it." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "When BGP graceful restart is enabled, reserve storage for its restart marker" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "a record holding scalar keys beside a nested list renders its scalar key-value block" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "`show bgp peer` and `show bgp family` are retired into `show bgp`" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Interface admin state (`up`/`down`), MTU, MAC address" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "The shell commands `ze interface up`, `down`, `mtu` and `mac` stay" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Each operational subject owns one rich, logically nested data tree." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "are standard pipe commands across subjects." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "fits the terminal horizontally." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Identity-keyed maps no longer exist in" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "`peer` vs `address` field names across all five" | agrees | Same convention: peer metrics use configured peer name |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Uniform route payload shape and pipe lookup: every BGP route row" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "keys declares one default selector: one of its" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "When the one word typed after a command names a view that command registers" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A word left over after a command's declared grammar" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Every command declares, for each of its" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Tab in the value position of such a key offers the registered family names." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Before the first release Ze owes no backward compatibility to its own earlier command spellings." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A command may not register a view" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A configured object whose name is the word of a child command" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "The one word typed after `show bgp rib` is an IP form" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "is pre-processing: it narrows the command's own data" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "The BGP peers are their own subject, `show bgp peer`, singular" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "`show bgp peer` answers the peer rows themselves, a list" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "answers the BGP summary as the summary command of the other NOS" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "the state cell of each peer of" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A transition row of" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "Every operational JSON key and every displayed CLI table heading is plain English" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "the default key is `name`" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "we also want to be able to filter per the destination ip" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "selects peers in remote AS 65001" | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "`name` selects a configured name only." | agrees | Not touched |
| `docs/architecture/api/commands.md` | Design decisions | decision row | "A named commit holds announcements through its own action" | agrees | Not touched |
| `docs/architecture/cli/command-completion.md` | Design decisions | decision row | "key that declares a value check completes its value from that declaration" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "Start interfaces first, then configured SSH independently of BGP" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "Start eligible routing protocols in ascending order of configured" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "Start configured SSH without waiting for VPP firewall programming." | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "Stagger eligible routing protocol starts by one second" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "The three ordering decisions of 2026-12-13 govern configuration apply order" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "Order BGP in the routing configuration apply sequence" | agrees | Not touched |
| `docs/architecture/hub-architecture.md` | Design decisions | decision row | "A Ze that runs as root on its own store refuses a change that sets" | agrees | Not touched |
| `docs/architecture/bgp/structural-forwarding.md` | Design decisions | decision row | "Record the exact count, latest reason and time for each peer and route refusal class." | agrees | Not touched |
| `docs/architecture/bgp/structural-forwarding.md` | Design decisions | decision row | "When next-hop self resolves to an IPv6 address for an IPv4 nlri" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "modifies an existing config line" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "Everything on the bus is a participant named by its configuration path." | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "written on a participant replaces the destinations" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "limits who may address a participant." | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "A send and a receive allow-list of message names" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "What is written on the participant and what is written in the `bus` section" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "The bus does not arbitrate between participants" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "One display shows every registered default beside what the operator wrote" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "Keep allowing plaintext gNMI on loopback" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "REST, gRPC and gNMI give no access to a caller that did not log in" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "Route distribution that is not normal BGP distribution is controlled on the bus" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "An origin NLRI that carries an explicit" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "The dissemination role graph is compiled once per input generation" | agrees | Not touched |
| `docs/architecture/api/architecture.md` | Design decisions | decision row | "An API config session (REST, gRPC, gNMI) commits its recorded changes" | agrees | Not touched |
| `docs/architecture/exabgp-bridge.md` | Design decisions | decision row | "answers a route refresh the way ExaBGP does" | agrees | Not touched |
| `docs/architecture/exabgp-bridge.md` | Design decisions | decision row | "Use the 5.0 format for API 4 neighbor inspection." | agrees | Not touched |
| `docs/architecture/exabgp-bridge.md` | Design decisions | decision row | "An ExaBGP script is an ordinary bus endpoint" | agrees | Not touched |
| `docs/architecture/exabgp-bridge.md` | Design decisions | decision row | "The routes of a migrated ExaBGP script skip the RIB" | agrees | Not touched |
| `docs/architecture/exabgp-bridge.md` | Design decisions | decision row | "ExaBGP wrapper endpoints request" | agrees | Not touched |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | decision row | "Proactive dataplane drift sweep interval is configured by YANG leaf" | agrees | Not touched |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | decision row | "drift checks compare" | agrees | Not touched |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | decision row | "Dataplane drift checks use one subsystem name per dataplane owner" | agrees | Not touched |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | decision row | "Automatic and general drift sweeps run periodically" | agrees | Not touched |
| `docs/guide/graceful-restart.md` | Design decisions | decision row | "Graceful Restart and Long-Lived Graceful Restart use symmetric" | agrees | Not touched |
| `docs/architecture/bgp/filter-irr.md` | Design decisions | decision row | "A peer filtered by IRR does not start until its list is downloaded." | agrees | Not touched |
| `docs/architecture/bgp/filter-irr.md` | Design decisions | decision row | "Lists refresh at the configured interval." | agrees | Not touched |
| `docs/architecture/aaa-tacacs.md` | Design decisions | decision row | "A RADIUS or TACACS+ server that stops answering is handled as Nokia SR OS handles it" | agrees | Not touched |
| `docs/architecture/aaa-tacacs.md` | Design decisions | decision row | "Nothing goes to a TACACS+ server for a command that no operator gave" | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "Ze excludes BGP route-flap dampening" | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "Interface and neighbor change re-advertisement runs the first flip immediately" | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "The unit of an interface or neighbor change re-advertisement is the candidate family" | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "A peer's link scope is published by the watch fan-out" | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "A commit that removes an address BGP uses is refused." | agrees | Not touched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | decision row | "The loss of its local address does not stop an established session." | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "Whenever a setting has an environment variable, precedence is strictly" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "Configuration settings remain in their own configuration blocks" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "The precedence order in the first 2026-12-24 row above is superseded" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "An environment-only bootstrap variable" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "Syslog accepts hostnames as well as addresses" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "Logging configuration lives under" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "supports multiple syslog hosts" | agrees | Not touched |
| `docs/architecture/config/environment.md` | Design decisions | decision row | "is legacy and is to be removed: no setting is added to it" | agrees | Not touched |
| `docs/architecture/testing/interop.md` | Design decisions | decision row | "Each Docker interop suite and scenario checks only the kernel capabilities" | agrees | Not touched |
| `docs/architecture/testing/interop.md` | Design decisions | decision row | "End the historical 4.2 api-flow comparison" | agrees | Not touched |
| `docs/architecture/testing/interop.md` | Design decisions | decision row | "Repair the scoped VPN helper startup race" | agrees | Not touched |
| `docs/architecture/storage-backends.md` | Design decisions | decision row | "Configuration restore uses the active saved filter records" | agrees | Not touched |
| `docs/architecture/storage-backends.md` | Design decisions | decision row | "During a live configuration restore, stage the selected configuration" | agrees | Not touched |
| `docs/architecture/storage-backends.md` | Design decisions | decision row | "Keep the BGP graceful-restart marker beside the database" | agrees | Not touched |
| `docs/architecture/appliance/device-config.md` | Design decisions | decision row | "A valid pushed file runs once and is removed" | agrees | Not touched |
| `docs/architecture/appliance/device-config.md` | Design decisions | decision row | "Ze runs with a fault only when it has nothing better to run." | agrees | Not touched |
| `docs/architecture/cli/command-namespacing.md` | Design decisions | decision row | "The token-position rule for operational commands stays unchanged." | agrees | Not touched |
| `docs/architecture/cli/command-namespacing.md` | Design decisions | decision row | "The BGP Egress Peer Engineering and link-state exporter configuration paths" | agrees | Not touched |
| `docs/architecture/fleet-config.md` | Design decisions | decision row | "A reload that changes the certificate a serving hub's managed listener presents" | agrees | Not touched |
| `docs/architecture/fleet-config.md` | Design decisions | decision row | "Allow first provisioning and later edits from the device" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "No default: refuse to start Looking Glass unless auth-mode" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "Login form + session cookie" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "Gate the JSON API under the same per-user authentication" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "Enforce each authenticated user's RBAC profile" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "A browser that presents no credential to the web UI" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "The shared-secret authentication mode, and the leaf that holds its value" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "The looking glass is a public service that needs neither TLS nor authentication." | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "The RFC 8522 API follows the same rule as the rest of the looking glass" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "The daemon's own web editor passes on the audit text of a discard" | agrees | Not touched |
| `docs/architecture/web-interface.md` | Design decisions | decision row | "writes an audit row, forced or not." | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "A commit fails when it configures a feature that programs only the Linux kernel" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "A configuration that holds such a mismatch is refused at daemon start" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The VPP firewall verifier, not a YANG annotation, decides" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Every data-plane selector names the plane it programs" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "BGP egress next-hop rewriting belongs exclusively in the export filter chain" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Egress export chains configure next-hop rewriting through one underlying" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "are BGP engine steps compiled into" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Within an export chain, explicit next-hop sets" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Explicit next-hop addresses in" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Auto-appended trailing `next-hop:auto` applies only to forwarded routes" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Every automatic filter-chain member Ze inserts" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Traffic that the configuration sends through a tunnel goes through the tunnel" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The rule of 2026-11-23 above, that a configuration which holds" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The two rows of 2026-11-26 above hold for the additional services only." | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Each plugin registers its own implied entry" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "fails at boot, ze keeps only the management plane running" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Keep existing plugin failure handling." | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The reactor's subscriber of `bgp:filter-definition-changed`" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The two reactor commands that write to a peer's session" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "An incomplete BGP peer definition, an undecodable peer family" | agrees | `about="lifecycle"` adds `state="held"` for held peers |
| `docs/architecture/core-design.md` | Design decisions | decision row | "An accepted configuration commit retries every BGP neighbour" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "leaf-lists, so the config editor adds, removes and places one member" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Table-0 MPLS ingress pushes flow through `locrib` and `sysrib`" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Ze provides the built-in `admin` and `read-only` authorization profiles" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "A BGP prefix-list entry may name an address group" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "Ze accepts by default a second BGP session whose neighbor presents a router-id" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "never starts with a policy route (`policy route`) left out" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "The two 2026-11-26 and 2026-11-29 rows above stand with the earlier-configuration start path" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | decision row | "By default a long-lived stale route is to be withheld from every BGP neighbor" | agrees | Not touched |
| `standards/rfc/short/rfc4271.md` | Compliance Checklist | derived from `internal/component/bgp/reactor` | "[RFC4271-8.2.2-7] [MUST] In response to a ManualStart event (Event 1) or an AutomaticStart event (Event 3), the local system: - initializes all BGP resources for the peer connection, - sets ConnectRetryCounter to zero (§8.2.2)" | agrees | `ze_peer_attempts{about="session"}` remains a gauge because ConnectRetryCounter resets to zero on start and stop |
| `standards/rfc/short/rfc9234.md` | Compliance Checklist | derived from `internal/component/bgp/plugins/role` | "[RFC9234-5-1] [MUST] If a route with the OTC Attribute is received from a Customer or an RS-Client, then it is a route leak and MUST be considered ineligible (see Section 3). (S5)" | agrees | Role ingress and egress refusal reasons remain unchanged under `ze_network_instance_routes_total{about="role"}` |

## Data Flow (MANDATORY - see `ai/rules/architecture.md`)

### Entry Point
- Configuration reconciliation (`OnConfigApply` -> `Extend`, `OnConfigComplete` -> `Reconcile`) and runtime peer/session/route events inside the daemon and forked plugin processes.

### Transformation Path
1. Reactor, `bgp-*` plugins, `sysrib`, `locrib`, `policy`, and `redistribute` register typed `metrics.Subject` objects using `MustDeclareSubject` (or `DeclareSubject` once after `init()` where closed options come from runtime registries such as `version.Release()` or `redistevents.ProtocolNames()`).
2. During configuration apply, each owner calls `Extend` with its active `ObjectUse` entries (setting `UseOn` or `UseOff`); when a commit finishes or rolls back, `OnConfigComplete` calls `Reconcile` with the committed running configuration so aborted additions disappear and removed objects are cleared.
3. Runtime handlers obtain zero-alloc handles (`CounterOf`, `GaugeOf`, `RawTotalOf`, `HistogramOf`) when objects enter and update them atomically; `SetState` transitions state indices without locking other subjects or allocating strings.
4. For forked plugins, `sdk.MetricsPublisher` snapshots declared subjects over `metrics-publish` RPC (`rpc.MetricsPublishInput`), and `dispatch_metrics_subjects.go` updates `sentBlock` objects scraped alongside in-process subjects.

### Boundaries Crossed
| Boundary | How | Verified |
|----------|-----|----------|
| Engine <-> Plugin (`bgp-rib`, `bgp-adj-rib-in`, `bgp-gr`, `bgp-watchdog`, `bgp-rpki`, `bgp-bmp`, `bgp-role`, `bgp-filter-community`, `sysrib`) | Existing `metrics-publish` RPC carrying `MetricStateVec`, `MetricCounterVec`, `MetricGaugeVec`, `Complete` | Yes (Child 1) |
| Engine -> `filter_path_asn` | Daemon-side `policychain` evaluator invokes `filter_path_asn` with `PeerFilterInfo.NetworkInstance` and daemon metrics handle | Yes (unit) |

### Changed-Wire Census

**Search evidence:** Searched `internal/`, `pkg/`, `test/`, and `docs/` for all 126 Child 2 metric names and `metrics-publish` protocol handlers (`pkg/plugin/rpc/metrics.go`, `pkg/plugin/sdk/metrics_subjects.go`, `internal/component/plugin/server/dispatch_metrics_subjects.go`). No forked plugin in Child 2 declares a `NumberHistogram`, so the wire `metrics-publish` JSON schema (`MetricKind`, `MetricDeclaration`, `MetricUpdate`) does not change. Only the Prometheus `/metrics` exposition text for the 126 Child 2 metrics and 2 unified `bgp_peer` metrics changes.

| Wire | Role (writer / reader) | Carrier (file + producer/consumer symbol or script entry) | Source evidence | Migration or preservation disposition |
|------|------------------------|-----------------------------------------------------------|-----------------|----------------------------------------|
| Prometheus `/metrics` text | writer | `internal/core/metrics/subject_scrape.go` (`subjectSet.Collect`, `scrapedLine.Write`) | Verified: emits `dto.Counter`, `dto.Gauge`, and new `dto.Histogram` from declared `Subject` objects | Extended cleanly with `dto.Histogram` for `NumberHistogram` |
| Prometheus `/metrics` text | reader | `test/plugin/*.ci`, `test/reload/*.ci`, `internal/test/fixture/*.go`, `internal/le/interoplab/bgp/*.go` | Census found 14 direct `test/` hits, 13 fixture files across 25 `.ci` tests, and 2 interoplab checkers | Updated in Phase 6 after blinded `ze-test-judge` approval for reversed assertions |
| `ze-plugin-engine:metrics-publish` | writer / reader | `pkg/plugin/sdk/metrics_subjects.go`, `internal/component/plugin/server/dispatch_metrics_subjects.go` | None of the 8 forked plugins declares `NumberHistogram`; only state/counter/gauge subjects cross RPC | Preserved unchanged; no wire schema change needed |

### Integration Points
- `internal/core/metrics`: `NumberHistogram`, `Histogram`, `HistogramOf`, `subjectName` kind checking, `subject_scrape.go` `dto.Histogram`.
- `internal/component/bgp/plugin`: `OnConfigComplete` reconciles reactor and auxiliary subjects (`announce`, `loopdetect`, `filterapi`) and includes held peers from `resolvedPeerHolds`.
- `internal/component/bgp/plugins/rib`: unifies `bgp_peer` -> `peer`, wires `rib_structured.go` counters, adds `session` family extraction, and fixes L3VPN double-counting.
- `internal/component/bgp/plugins/{watchdog,rpki,bmp,role,filter_community,filter_path_asn}`, `internal/component/sysrib`, `internal/plugins/redistribute`: add `OnConfigComplete` subject reconciliation alongside config `Extend`.
- `internal/core/rib/locrib` and `internal/component/policy`: declare `route_table/loc-rib` and `daemon/import-policy`, removing `SetMetricsRegistry` orphan wiring.

### Architectural Verification
| Check | Holds? | Evidence |
|-------|--------|----------|
| No bypassed layers (data flows through the intended path) | Yes | All 124 subjects register via `metrics.MustDeclareSubject` / `DeclareSubject` and scrape through the shared `subjectSet` collector |
| No unintended coupling (components stay isolated) | Yes | `internal/core/metrics` stays config-free; `policy` passes `redistevents.ProtocolNames()` into `locrib` without import cycles; `bgp` plugins keep own subjects |
| No duplicated functionality (extends existing, does not recreate) | Yes | Extends Child 1's `Subject` machinery for histograms and removes all per-package vector/delete helpers |
| Zero-copy preserved where applicable (refs, not copies) | Yes | Hot-path peer, RIB, policy, and Loc-RIB counters cache pre-resolved handles or fixed arrays outside locks, adding zero heap allocations per route |
| Registration over hardcoding, outbound | Yes | Owners declare subjects individually in their packages; `TestEverySubjectHasTheForm` verifies all names against `registry.Names()` |
| Registration over hardcoding, inbound | Yes | Protocol lists (`redistevents.ProtocolNames()`) and attribute pool tables (`pool.AllNamedPools()`) derive dynamically from registries rather than hardcoded string lists |

## Risks & Assumptions

### Assumptions
| ID | Assumption | Basis (file/doc/user statement) | If wrong | Validated by | Status |
|----|-----------|--------------------------------|----------|--------------|--------|
| A-1 | Existing `TestEverySubjectHasTheForm` admits targets `peer`, `network_instance`, `daemon`, `route_table`, `collector`, `listener`, `client`, `service` when `Labels[0] == Target` (except `daemon` with empty labels) and all `Owner` strings match `registry.Names()` | Read `internal/component/plugin/all/metric_subjects_test.go` L28-92 and verified exact plugin `Name` strings in all `register.go` files | `TestEverySubjectHasTheForm` fails until owner names match `registry.Names()` exactly | `go test ./internal/component/plugin/all/...` in Phase 1-5 | unvalidated |
| A-2 | Child 2 forked plugins (`bgp-rib`, `bgp-adj-rib-in`, `bgp-gr`, `bgp-watchdog`, `bgp-rpki`, `bgp-bmp`, `bgp-role`, `bgp-filter-community`) stay within `rpc.MetricsDeclaredMax` (512) and `rpc.MetricsSeriesMax` (262,144) | `pkg/plugin/rpc/metrics.go` limits raised in Child 1 (`262144` series, `512` names); largest plugin `bgp-rib` declares 5 subjects with at most ~20 series/peer | Series past the limit are refused and warned at runtime | Forked functional tests (`plugin-metrics-forked.ci`, `sysrib-execution-health-forked.ci`) and calculation for 500 peers | unvalidated |
| A-3 | `locrib` route table labels use decimal table IDs (`"254"` for the main table and table ID strings for VRF tables) matching `TableSet.Table` keys without requiring VRF-name lookups in `internal/core/rib/locrib` | Inspected `internal/core/rib/locrib/table_set.go` and `metrics.go` (`TableSet` keys are `uint32` table IDs, and core `locrib` has no VRF config map) | Using VRF names would couple `locrib` to config; decimal IDs match `metric-names.tsv` | `internal/core/rib/locrib` unit tests | unvalidated |
| A-4 | Reactor `held` peers from `peers-held-by-plugins` and name-collision exclusions can be surfaced to reactor metrics without creating `*Peer` state machines or altering session startup | Read `internal/component/bgp/config/peer_holds.go` and `reactor_peer_list.go` | Held peers would lack `about="lifecycle",state="held"` series | Reactor unit test with a simulated plugin peer hold | unvalidated |

### Risks
| ID | Risk | Early signal | Mitigation / fallback |
|----|------|--------------|----------------------|
| R-1 | Shared dirty files in `internal/component/bgp/plugins/rib/` (`bestprev_shard.go`, `rib_commands*.go`, `storage/peerrib.go`) conflict with RIB edits or block package compile | `go test ./internal/component/bgp/plugins/rib` fails or `./le commit create` sees uncarried dirty code | Read `rib.go` call sites of `bestprev_shard.go`, edit only clean `rib` metric files, and never stage dirty files |
| R-2 | High series cardinality for 500 peers x 4 families (notably histograms and per-family prefix states) slows `/metrics` scrapes | `BenchmarkScrapeFiveHundredPeers` exceeds 1s budget on Mac | Merged the 3 histograms into one `ze_peer_duration_seconds` (4 phase series x 8 buckets + state), dropped `from` on transitions, and dropped `shard` on `locrib` and `bestprev` |
| R-3 | Concurrent `metrics-publish` or `OnConfigComplete` races between plugin reload and `Reconcile` leave stale peer/VRF objects | `-race` test failure in `reactor` or `bgp-*` plugin tests | Always call `Extend` during apply, `Reconcile` on `OnConfigComplete` with the settled running config, and never mutate handles outside lock invariants |
| R-4 | Weakened test changes rejected if justification or replacement assertion is weak | `ze-test-judge` refuses change during blinded review | Submit exact replacement assertions proving the new always-present semantics with before/after failure-recovery checks |

## Blast Radius

| Question | Answer |
|----------|--------|
| What breaks if this is wrong? | Prometheus `/metrics` series names, labels, and values under BGP, RIB, SysRIB, and Redistribute; BGP routing behavior is unaffected |
| How is it reverted? | Each implementation phase is an independent local commit on `main`; reverting the spec's phase commits restores prior metrics |
| Who else touches this path? | Other active sessions have uncommitted edits in `internal/component/bgp/plugins/rib/bestprev_shard.go` and `rib_commands*.go`, `internal/component/plugin/server/reload*.go`; avoid those files |

## Wiring Test (MANDATORY -- NOT deferrable)

| Entry Point | -> | Feature Code | Test |
|-------------|----|--------------|------|
| `prometheus.RegisterSubjects()` and `registry.Names()` audit | -> | Every `metrics.MustDeclareSubject` across `bgp`, `rib`, `adj_rib_in`, `gr`, `watchdog`, `rpki`, `bmp`, `role`, `filter_community`, `filter_path_asn`, `sysrib`, `locrib`, `policy`, `redistribute` | `TestEverySubjectHasTheForm` and `TestNumberHistogramScrape` |
| Daemon BGP config + peer failure/recovery scrape | -> | Reactor peer/instance subjects, `bgp-rib`, `bgp-adj-rib-in`, `sysrib` over live `/metrics` HTTP scrape | `bgp-metrics-one-form.ci` |

## Acceptance Criteria

| AC ID | Input / Condition | Expected Behavior | Permitted Survivors and Why |
|-------|-------------------|-------------------|-----------------------------|
| AC-1 | `./le arch metric-form check` and `cut -f7 docs/plugin-development/metric-names.tsv \| grep -c '^2$'` | Zero `child == 2` rows remain in `metric-names.tsv`, zero old Child 2 metric names remain registered, and `./le arch metric-form check` accepts every commit | Rows with `child == 3`, `4`, or `5` remain until their child specs close |
| AC-2 | Peer configured in a running Ze session, before connect, while Established, during disconnect/flap, and after peer removal | Peer subjects (`session`, `lifecycle`, `prefix-count`, `prefix-maximum`, `rib-family`, etc.) appear at peer add with `0` counters, update state and counts across connect/establish/drop without disappearing on disconnect, and disappear only when the peer is removed | None; dynamic/journaled peers are also removed cleanly when departing |
| AC-3 | Identical config loaded on a long-running Ze (after reload/flap) and on a freshly booted Ze | Both scrapes emit the identical set of metric series names and label sets | Runtime dynamic members (`dyn-*`) and connected BMP router clients (`ze_client_*`), whose presence matches active TCP connections |
| AC-4 | Peer config held by a plugin (`peers-held-by-plugins`), or peer without prefix limit, import filter wait, or capture | `about="lifecycle"` reports `held`; `about="prefix-maximum"` and `about="capture"` report `not-configured` with zero numeric series until enabled | None |
| AC-5 | DirectBridge route insert/withdraw in `bgp-rib`, L3VPN non-BGP VRF import/export, and RPKI cache expiry | `ze_peer_routes_total{about="rib-family"}` increments on DirectBridge updates; `ze_network_instance_routes_total{about="l3vpn"}` labels each VRF separately without double-counting non-BGP exports under `exported`; `ze_daemon_state{about="rpki-data"}` transitions cleanly among `not-configured`, `no-data`, `current`, `expired`, `unreadable` | None |
| AC-6 | Full `/metrics` scrape of 500 BGP peers with 4 families each (`BenchmarkScrapeFiveHundredPeers` on Mac) | Completes in under 1 second with all declared state, counter, gauge, and histogram series valid | None |

## End-to-End User Stories

| # | User does | Path through system | Test proving it works |
|---|-----------|--------------------|-----------------------|
| 1 | Configures BGP peers across default and named network instances and scrapes `/metrics` | Config -> `reactor` + `bgp-rib` + `bgp-adj-rib-in` + `gr` + `rpki` + `filter_*` + `role` `Extend`/`Reconcile` -> `subjectSet.Collect` | `bgp-metrics-one-form.ci`, `vrf_reactor_test.go` |
| 2 | Experiences peer flap, prefix warning, or session NOTIFICATION and runs `increase()` on counters | `peer_stats.go` / `session_prefix.go` -> pre-created peer `Subject` counters/histograms | `peer_stats_test.go`, `metrics-flap-notification-duration.ci` |
| 3 | Runs internal or forked `sysrib` and `redistribute` with import policy and scrapes `/metrics` | `sysrib` / `locrib` / `policy` / `redistribute` -> `metrics-publish` (if forked) -> `subjectSet.Collect` | `sysrib-execution-health-forked.ci`, `redistribute/metrics_test.go` |

## 🧪 TDD Test Plan

### Unit Tests
| Test | Validates | Status |
|------|-----------|--------|
| `TestNumberHistogramScrape` | Histogram buckets, cumulative counts, sum, `HistogramOf`, kind collision rejection, `HoldSubjectObjects` / `PutBack` | pending |
| `TestReactorPeerSubjectsLifecycle` | Peer add, session transitions, dial/backoff histograms, notification without `subcode`, held peers, two peers same IP different ports | pending |
| `TestRIBDirectBridgeAndFamilyRoutes` | `peer/rib-family` persists at 0 when peer down, DirectBridge increments `routes_total`, L3VPN VRF separation without non-BGP double-count | pending |
| `TestGRSubjectsAndRemovedGauges` | `peer/graceful-restart` timer expiry tracking and absence of removed `ze_gr_active_peers` / `ze_gr_stale_routes` | pending |
| `TestRPKIWatchdogBMPFilterSubjects` | RPKI `expired` vs `no-data` states, BMP collector/listener/router-only client labels, Role/Community/Path-ASN per-instance pre-seeding | pending |
| `TestLocRIBSysRIBRedistributeSubjects` | `route_table/loc-rib` shard aggregation, `daemon/import-policy`, `daemon/system-rib` 7 states, `service/redistribute` replay isolation | pending |
| `BenchmarkScrapeFiveHundredPeers` | 500 BGP peers x 4 families full scrape latency and allocations on Mac | pending |

### Boundary Tests (numeric inputs)
| Field | Range | Last Valid | Invalid Below | Invalid Above |
|-------|-------|------------|---------------|---------------|
| `NumberDeclaration.Buckets` length | `1..rpc.MetricBucketsMax` (`64`) | 64 strictly increasing finite bounds | `nil` / empty `[]float64{}` | 65 bounds, non-increasing, or `NaN`/`Inf` |
| `SubjectDeclaration.Labels` count | `0..6` | 6 labels (`objectLabelsMax`) | N/A | 7 labels |

### Functional Tests
| Test | Location | End-User Scenario | Status |
|------|----------|-------------------|--------|
| `bgp-metrics-one-form` | `test/plugin/bgp-metrics-one-form.ci` | Operator scrapes peer session, lifecycle, prefix, RIB, and sysrib metrics before connect, after Established, across peer drop, and after peer removal | pending |
| Updated Child 2 `.ci` suites | `test/plugin/bgp-prefix-count-mode.ci`, `ni-basic.ci`, `ni-address-lost.ci`, `metrics-peer-fsm-state.ci`, `metrics-flap-notification-duration.ci`, `sysrib-execution-health*.ci`, `bgp-role-export-reload.ci`, etc. | Existing functional suites updated for new one-form metric names, states, and always-present semantics | pending |

### Interop Tests (Scope: protocol)
| Scenario | Directory | Peer Daemon | What It Proves | Status |
|----------|-----------|-------------|----------------|--------|
| Checker metric names | `internal/le/interoplab/bgp/check_paths_limit_receive.go`, `check_otc_private_boundary.go` | BIRD / FRR | Interop metric assertions match new `ze_peer_routes_total{about="paths-limit"}` and `ze_network_instance_routes_total{about="role"}` names | pending |

## Subsystems changed
- `internal/core/metrics` - add `NumberHistogram`, per-subject buckets, kind conflict checks, snapshot/restore, and `dto.Histogram` serialization
- `internal/core/rib/locrib` - convert shard and policy metrics to `route_table/loc-rib` and `daemon/import-policy` subjects
- `internal/component/policy` - update `SetPolicyMetricsRegistry` to bind `daemon/import-policy` subject
- `internal/component/sysrib` - convert `ze_systemrib_*` and `ze_rib_view_*` to `daemon/system-rib` subject and wire `OnConfigComplete`
- `internal/plugins/redistribute` - convert 5 redistribute metrics to `service/redistribute` and `service/replay` subjects and fix replay double-counting
- `internal/component/bgp/reactor` - convert 57 Child 2 reactor metrics to `peer`, `network_instance`, and `daemon` subjects and fix peer identity, prefix resets, and `fwdPool` instance attribution
- `internal/component/bgp/reactor/loopdetect` - convert `ze_bgp_as_path_loop_detected_total` to `peer/session` `routes_total`
- `internal/component/bgp/filterapi` - convert 2 attribute-edit/spill counters to `daemon/bgp-update-edit` subject
- `internal/component/bgp/plugin` - wire `OnConfigComplete` reconciliation for reactor and auxiliary subjects and pass held peer names
- `internal/component/bgp/config` - expose held configured peer names alongside resolved BGP configuration if needed by reactor
- `internal/component/bgp/plugins/rib` - convert 25 legacy metrics and unify `bgp_peer` -> `peer`, fix peer-down retention, DirectBridge increments, and L3VPN VRF separation
- `internal/component/bgp/plugins/adj_rib_in` - convert 2 legacy metrics and unify `bgp_peer` -> `peer`
- `internal/component/bgp/plugins/gr` - convert timer expiry to `peer/graceful-restart` and remove 2 unwritable gauges
- `internal/component/bgp/plugins/watchdog` - convert 3 watchdog metrics to `daemon/watchdog`
- `internal/component/bgp/plugins/rpki` - convert 5 RPKI metrics to `daemon/rpki-data`, `network_instance/rpki-origin`, and `network_instance/rpki-aspa`
- `internal/component/bgp/plugins/bmp` - convert 3 BMP metrics to `collector/bmp`, `listener/bmp-source-access`, and `client/bmp-route`
- `internal/component/bgp/plugins/role` - convert 2 role counters to `network_instance/role`
- `internal/component/bgp/plugins/filter_community` - convert 3 community counters to `network_instance/community-filter`
- `internal/component/bgp/plugins/filter_path_asn` - convert reject counter to `network_instance/reject-asn`

`internal/component/plugin/all/metric_subjects_test.go` is extended in the TDD Test Plan for `NumberHistogram` validation.

### Integration Checklist
| Integration Point | Applies? | File / reason |
|-------------------|----------|---------------|
| YANG schema (new RPCs/config) | No | Prometheus metric form only; no YANG schema leaves or RPCs added |
| YANG validation constraints | N-A | No YANG changes |
| YANG custom validators | N-A | No YANG changes |
| CLI commands/flags | No | Existing `show metrics` reads from Prometheus registry transparently |
| CLI grammar (keyword before value) | N-A | No CLI commands added or changed |
| Editor autocomplete | N-A | No YANG changes |
| Functional test for new RPC/API | Yes | `test/plugin/bgp-metrics-one-form.ci` plus updated Child 2 `.ci` suites |
| Pipe completeness | N-A | No command formatting changed |
| Env var registration | N-A | No new env vars (`ze.metrics.interval` and `ze.bgp.rib.bestprev.shards` kept as-is) |
| Doctor check for runtime dependencies | No | No new runtime dependencies; existing `sysrib` and `bgp` doctor checks keep identical diagnostic codes |
| Doctor code per problem class | No | No new doctor problem classes introduced |
| Prometheus counters/metrics | Yes | Converts all 126 Child 2 metrics across `internal/` packages listed above and updates `docs/plugin-development/metric-names.tsv` |
| BGP family surface (new SAFI / capability / attribute) | N-A | No new BGP SAFI, capability, or attribute introduced |

### Documentation Update Checklist (BLOCKING)
| # | Question | Applies? | File to update |
|---|----------|----------|----------------|
| 1 | New user-facing feature, or a feature's scope, evidence or level changed? | Yes | `features/protocol-event-capture-and-replay.md`, `features/rfc-9774-as-set-deprecation.md`, `docs/features.md`, `docs/features/bgp-protocol.md`, `docs/features/configuration.md` |
| 2 | Config syntax changed? | No | Config syntax unchanged |
| 3 | CLI command added/changed? | No | CLI commands unchanged |
| 4 | API/RPC added/changed? | No | `metrics-publish` RPC unchanged |
| 5 | Plugin added/changed? | No | No plugins added or removed |
| 6 | Has a user guide page? | Yes | `docs/guide/monitoring.md`, `docs/guide/bgp-peering.md`, `docs/guide/bmp.md`, `docs/guide/rpki.md`, `docs/guide/redistribution.md`, `docs/guide/configuration.md`, `docs/guide/plugins.md`, `docs/guide/add-path.md`, `docs/guide/bgp-policy.md`, `docs/guide/bgp-role.md`, `docs/guide/config-reload.md`, `docs/guide/operational-reports.md`, `docs/guide/route-policy.md`, `docs/guide/route-reflection.md`, `docs/guide/production-diagnostics.md` |
| 7 | Wire format changed? | No | BGP wire format unchanged |
| 8 | Plugin SDK/protocol changed? | No | SDK interface unchanged for external plugins; `NumberHistogram` is internal daemon subject support |
| 9 | RFC behavior implemented, changed, or newly proven? | No | Protocol state machines unchanged |
| 10 | Test infrastructure changed? | Yes | `internal/test/fixture/` and `internal/le/interoplab/bgp/` updated in Phase 6 |
| 11 | Adds, completes or removes something a comparison with other router software lists? | No | Searched `docs/comparison.md` and `website/compare/` for all 126 names: 0 hits |
| 12 | Internal architecture changed? | Yes | All 17 architecture docs citing Child 2 metric names listed in Phase 6 (plus the 10 `departs` pages in `## Design documents`) |
| 13 | Route metadata keys added/changed? | No | Route metadata keys unchanged; only `docs/architecture/meta/role.md` metric table updated |
| 14 | Prometheus counters added/changed? | Yes | `docs/plugin-development/metrics.md`, `docs/plugin-development/metric-names.tsv`, `docs/guide/monitoring.md` |
| 15 | Registered plugin, event type, send type, command, capability, or inventory changed? | Yes | `docs/plugin-development/metrics.md` Full Inventory and Scope-to-Prefix tables |
| 16 | Any changed source file referenced by existing doc source anchors? | Yes | Checked via `./le spec citation anchors`; matching pages listed in Phase 6 and `### Public Pages` |
| 17 | Existing docs show config/CLI/API examples for this area? | Yes | Prometheus query examples in `docs/guide/monitoring.md` and `docs/guide/*.md` updated to new names |

### Public Pages (BLOCKING when an operator sees the change)
| Surface | Page, or `none: <search run>` | What the change makes wrong or missing | Phase |
|---------|-------------------------------|----------------------------------------|-------|
| Feature declaration (`features/`) | `features/protocol-event-capture-and-replay.md`, `features/rfc-9774-as-set-deprecation.md` | Names `ze_bgp_capture_dropped_events_total` and `ze_bgp_as_set_withdrawn_total` | Phase 6 |
| User documentation (`docs/guide/`, `docs/features/`) | `docs/guide/monitoring.md`, `docs/guide/bgp-peering.md`, `docs/guide/bmp.md`, `docs/guide/rpki.md`, `docs/guide/redistribution.md`, `docs/guide/configuration.md`, `docs/guide/plugins.md`, `docs/guide/add-path.md`, `docs/guide/bgp-policy.md`, `docs/guide/bgp-role.md`, `docs/guide/config-reload.md`, `docs/guide/operational-reports.md`, `docs/guide/route-policy.md`, `docs/guide/route-reflection.md`, `docs/guide/production-diagnostics.md`, `docs/features.md`, `docs/features/bgp-protocol.md`, `docs/features/configuration.md` | Old Child 2 metric names, label lists, alert queries, and absent-on-zero notes | Phase 6 |
| Website-only (`website/use-cases/`, `faq/`, `labs/`, `guides/`) | `website/changes/fragments/compact-adj-rib-in-storage.md` (note: historical dated `website/changes/posts/` and `discord/` kept untouched; new `website/changes/fragments/metrics-one-form-2-bgp.md` added at closure) | Fragment mentions `ze_bgp_peer_routes_total` target name | Phase 6 / Closure |
| Comparison (`docs/comparison.md` with `website/compare/bgp.md`; `website/compare/nos.md`) | none: `rg` across `docs/comparison.md` and `website/compare/` for all 126 Child 2 names returned zero matches | Nothing | none |
| Wiki (`grep -il "<subject>" ../wiki/*.md`) | Derived wiki pages following `docs/guide/` and `docs/features/` (updated by wiki sync, never edited here) | Updated automatically by wiki sync after commit | wiki sync |

## Design presentation

### What changes

Every BGP peer, BGP plugin, System RIB, Loc-RIB, Import Policy, and Redistribute metric moves to Ze's uniform `ze_<target>_<type>` naming form and stays present throughout the life of its object. Peer metrics switch from unstable bare IP or `ip:port` labels to the configured peer name plus `network_instance`, NOTIFICATION subcodes are removed, peer dial/attempt/backoff histograms consolidate under `ze_peer_duration_seconds`, and per-family peer metrics share target `peer` names with peer-level metrics. `bgp-rib` and `bgp-adj-rib-in` unify their temporary `bgp_peer` target onto `peer`, `ze_gr_active_peers` and `ze_gr_stale_routes` are deleted, L3VPN counters separate cleanly by VRF without double-counting non-BGP exports, and `daemon/import-policy`, `loc-rib`, `system-rib`, `rpki`, `watchdog`, `bmp`, `role`, `filter-community`, `filter-path-asn`, and `redistribute` emit explicit states alongside zero-initialized counters.

### Before and after

1. **Peer session and lifecycle state (`about="session"`, `about="lifecycle"`):**
   Before: `ze_peer_fsm_state{network_instance="default",peer="192.0.2.2:179"} 6` and `ze_peer_state{network_instance="default",peer="192.0.2.2"} 3`.
   After: `ze_peer_state{about="session",network_instance="default",peer="upstream-1",state="established"} 1` (with `0` for `idle`, `connect`, `active`, `opensent`, `openconfirm`, `unreadable`) and `ze_peer_state{about="lifecycle",network_instance="default",peer="upstream-1",state="established"} 1`.

2. **Per-family RIB and prefix-limit metrics:**
   Before: `ze_rib_routes_in{network_instance="default",peer="192.0.2.2"}` (disappears when down) and `ze_bgp_prefix_warning_exceeded{family="ipv4/unicast",mode="installed",network_instance="default",peer="192.0.2.2"} 0`.
   After: `ze_peer_routes{about="rib-family",direction="in",family="ipv4/unicast",network_instance="default",peer="upstream-1"} 0` (stays present while configured) and `ze_peer_state{about="prefix-maximum",family="ipv4/unicast",network_instance="default",peer="upstream-1",state="not-configured"} 1`.

3. **System RIB and RPKI health states:**
   Before: `ze_rib_view_ready 1` and `ze_rpki_sessions_active 0` (ambiguous between unconfigured, down, and expired).
   After: `ze_daemon_state{about="system-rib",state="ready"} 1` (with 6 peer `0` series) and `ze_daemon_state{about="rpki-data",state="expired"} 1`.

4. **Daemon info and Loc-RIB:**
   Before: `ze_info{local_as="65001",network_instance="default",router_id="192.0.2.1",version="dev"} 1` and `ze_locrib_shard_depth{family="ipv4/unicast",shard="3",table="254"}`.
   After: `ze_daemon_info{about="build",version="dev"} 1` and `ze_route_table_prefixes{about="loc-rib",family="ipv4/unicast",route_table="254"}`.

### Alternatives set aside

| Alternative | Why set aside |
|-------------|---------------|
| Merge `about="session"` and `about="lifecycle"` into a single state set | Loses visibility when `lifecycle="idle-hold"` or `"passive"` coincides with `session="idle"` or when an established FSM waits on initial-sync gating, and departs from RFC 4273 state names |
| Replace the 3 peer timing histograms with scalar `_seconds_total` sum and count gauges | Loses latency tail distribution (`histogram_quantile`) even though `internal/core/metrics` only needs ~120 lines to support `NumberHistogram` cleanly |
| Keep per-CPU `shard` label on `locrib` and `bestprev` metrics | Creates up to 64x redundant series dependent on host core count rather than router configuration |
| Introduce separate `ze_peer_family_*` metric names | Rendered unnecessary by Child 1's unchecked `subjectSet` collector (`TestTwoSubjectsUnderOneName`), which supports optional `family` on `target="peer"` |

### Documents departed from

- `docs/architecture/behavior/fsm.md` ("States" and "ConnectRetryCounter"): replaces numeric RFC 4273 `ze_peer_fsm_state` with word-labeled `ze_peer_state{about="session",state}` and renames `ze_bgp_connect_retry_counter` to `ze_peer_attempts{about="session"}` (keeping gauge semantics).
- `docs/architecture/behavior/peer-lifecycle.md` ("The wait for the local address"): replaces binary wait gauges and standalone histograms with explicit `ze_peer_state` subjects (`local-address`, `import-filter-data`), `ze_peer_events_total{about="session",event="connect-attempted"}`, and `ze_peer_duration_seconds{about="lifecycle",phase}`.
- `docs/architecture/bgp/filter-path-asn.md` ("The counter"): replaces `ze_filter_path_asn_rejects_total` with `ze_network_instance_routes_total{network_instance,about="reject-asn",direction,result}`, dropping constant `reason="listed-asn"` and scoping per `network_instance`.
- `docs/architecture/pool-architecture.md` (Opening overview): converts `ze_attr_pool_intern_total` and `ze_attr_pool_dedup_hits_total` from gauges to `NumberRawTotal` counters under `ze_daemon_attributes_total{about="attribute-pool",pool,result}` and moves slots to `ze_daemon_attributes`.
- `docs/architecture/rib/unified-locrib.md` ("The decisions"): drops `shard` labels on Loc-RIB metrics under `ze_route_table_*` and converts policy metrics to `ze_daemon_paths*`.
- `docs/architecture/plugin/rib-storage-design.md` (Refresh wait and SRv6 resolvability): renames `ze_rib_srv6_sid_unresolvable_exclusions_total` (adding `network_instance`) and `ze_rib_selected_failed_destinations` to target `network_instance`.
- `docs/architecture/meta/role.md` (Metrics table): merges reject and suppression counters into `ze_network_instance_routes_total{network_instance,about="role",result}`.
- `docs/architecture/update-building.md` (Adj-RIB-Out suppression counters): merges Adj-RIB-Out counters into `ze_peer_routes_total{about="session",result}` alongside family-scoped `ze_peer_routes`.
- `docs/architecture/bgp/protocol-event-capture.md` ("The bounds"): converts capture drop counter to `ze_peer_records_total{about="capture",result="dropped"}` with `about="capture"` state.
- `docs/architecture/core-design.md` (Modify failures, buffer arity, redistribute replay): moves those 3 counters to `ze_network_instance_routes_total`, `ze_daemon_errors_total`, and `ze_service_routes_total`.

### Choices for Thomas

None open. Every open question from `plan/release/fixes/spec-metrics-one-form-0-umbrella.md` is settled against the existing owner rulings, RFC 4271/4273, and Child 1's shared collector; `network_instance/bgp` non-BGP daemon-fill waits cleanly for Child 3's shared daemon-filled target list.

## Implementation Steps

1. **Phase 1: Core `NumberHistogram` & Wiring**
   - Extend `internal/core/metrics` (`subject_declare.go`, `subject_number.go`, `subject_scrape.go`, `subject_owner.go`, `subject_publish.go`) with `NumberHistogram`, `Buckets`, `HistogramOf`, `dto.Histogram` serialization, and kind conflict enforcement on `subjectName`.
   - Update `internal/component/plugin/all/metric_subjects_test.go` (`assertSubjectForm`) and add `subject_histogram_test.go`.
   - Verify: `go test ./internal/core/metrics/... ./internal/component/plugin/all/...` and `./le go lint run scope "./internal/core/metrics ./internal/component/plugin/all"`.
2. **Phase 2: BGP Reactor, Announce, Loopdetect, and FilterAPI (61 TSV rows)**
   - Declare `peer`, `network_instance`, and `daemon` subjects across `reactor`, `loopdetect`, and `filterapi`; leave the 5 Child 5 metrics untouched; key peers by config/synthetic name and surface held peers via `plugin` + `config`.
   - Fix `fwdPool` instance attribution, prefix limit resets on session end, and `Reconcile` on `OnConfigComplete`; run blinded `ze-test-judge` on reversed unit tests before updating tests; remove 61 rows from `metric-names.tsv`.
   - Verify: `go test ./internal/component/bgp/reactor/... ./internal/component/bgp/filterapi/... ./internal/component/bgp/plugin/... ./internal/component/plugin/all/...`, `./le go lint run`, `./le arch metric-form check`.
3. **Phase 3: BGP RIB, Adj-RIB-In, and Graceful Restart (30 TSV rows + unify `bgp_peer`)**
   - Unify `rib` and `adj_rib_in` `bgp_peer` -> `peer`; declare `peer/rib-family`, `peer/adj-rib-in-family`, `peer/graceful-restart`, `network_instance/{bgp-rib,bgp-best-path,l3vpn}`, and `daemon/{attribute-pool,l3vpn-label}`.
   - Fix DirectBridge `rib_structured.go` counters, L3VPN VRF double-counting, peer-down retention, and delete dead `ze_gr_active_peers`/`ze_gr_stale_routes`; run blinded `ze-test-judge` on reversed unit tests before updating tests; remove 30 rows from `metric-names.tsv`.
   - Verify: `go test ./internal/component/bgp/plugins/rib ./internal/component/bgp/plugins/adj_rib_in ./internal/component/bgp/plugins/gr ./internal/component/plugin/all`, `./le go lint run`, `./le arch metric-form check`.
4. **Phase 4: Watchdog, RPKI, BMP, Role, Community Filter, Path-ASN Filter (17 TSV rows)**
   - Wire `OnConfigComplete` and declared subjects in all 6 plugins; fix RPKI data states and BMP client label; run blinded `ze-test-judge` on reversed unit tests before updating tests; remove 17 rows from `metric-names.tsv`.
   - Verify: `go test` across all 6 plugin packages + `plugin/all`, `./le go lint run`, `./le arch metric-form check`.
5. **Phase 5: System RIB, Loc-RIB, Import Policy, and Redistribute (18 TSV rows)**
   - Wire `sysrib` (`daemon/system-rib`), `locrib` (`route_table/loc-rib`), `policy` (`daemon/import-policy`), and `redistribute` (`service/redistribute`, `service/replay`); fix replay double-counting and aggregate across shards.
   - Run blinded `ze-test-judge` on reversed unit tests before updating tests; remove final 18 `child == 2` rows from `metric-names.tsv`.
   - Verify: `go test ./internal/component/sysrib/... ./internal/core/rib/locrib/... ./internal/component/policy/... ./internal/plugins/redistribute/... ./internal/component/plugin/all/...`, `./le go lint run`, `./le arch metric-form check`, and `cut -f7 docs/plugin-development/metric-names.tsv | grep -c '^2$'` equals `0`.
6. **Phase 6: Functional `.ci` Tests, Fixtures, Interop Checkers, and Documentation**
   - Run blinded `ze-test-judge` before changing reversed `.ci` tests/fixtures; update all 13 `internal/test/fixture/` files, 2 `internal/le/interoplab/bgp/` checkers, and all affected `.ci` suites; draft and promote `test/plugin/bgp-metrics-one-form.ci`.
   - Update all 17 architecture docs, 18 guide/feature/README docs, and `website/changes/fragments/compact-adj-rib-in-storage.md`; run `./le doc check links`, `./le doc check all`, and targeted `.ci` suites (plus Linux-only tests on `Rex Claude`).
7. **Phase 7: Mac Scrape Benchmark & Closure**
   - Add and run `BenchmarkScrapeFiveHundredPeers` in `internal/component/bgp/reactor/metric_bench_test.go` on Mac (`darwin/arm64`).
   - Execute `/ze-close` (closure template, news fragment, full `/ze-review` + `/ze-review-spec` over all `Spec-work:` files, umbrella table update, Commit A + Commit B).

### Critical Review Checklist

| Check | What to verify for this spec |
|-------|------------------------------|
| Completeness | All 126 `child == 2` rows converted or deleted, zero remaining `ze_bgp_peer_*`, all 6 AC rows verified |
| Feature completeness | Every subject publishes in both in-process and forked plugin execution modes |
| Correctness | Peer names never revert to IP/port; `not-configured` and `unreadable` never conflated with `0`; L3VPN non-BGP exports excluded from `exported` |
| Naming | Every declared subject passes `SubjectDeclaration.check()` and `TestEverySubjectHasTheForm` |
| Data flow | `Extend` on apply, `Reconcile` on `OnConfigComplete`; zero per-route heap allocation in hot paths |
| Operator errors and doctor codes | Existing `sysrib` and `bgp` doctor codes and fixes preserved intact |
| Rule: `ai/rules/testing.md` | Every reversed unit/`.ci` assertion reviewed and approved by blinded `ze-test-judge` prior to modification |

### Deliverables Checklist

| Deliverable | Verification method |
|-------------|---------------------|
| Zero remaining Child 2 rows in `docs/plugin-development/metric-names.tsv` | `cut -f7 docs/plugin-development/metric-names.tsv \| grep -c '^2$'` prints `0` |
| All Child 2 subjects conform to one form | `go test ./internal/component/plugin/all/...` and `./le arch metric-form check` exit 0 |
| No legacy `ze_bgp_peer_` target remaining | `rg -n 'ze_bgp_peer_' internal/ docs/ test/` prints empty |
| Mac 500-peer scrape within 1s budget | `go test -bench=BenchmarkScrapeFiveHundredPeers ./internal/component/bgp/reactor/...` < 1s |
| Documentation links and anchors valid | `./le doc check links` and `./le doc check all` clean on touched files |

### Security Review Checklist

| Check | What to look for |
|-------|-----------------|
| Unbounded cardinality from peer input | Verify NOTIFICATION `subcode` is omitted and BMP `client` contains only the connected router IP |
| UTF-8 / printable label sanitization | Confirm `ObjectName.printable()` guards all dynamic peer/table strings |
| Forked plugin limits | Verify `SeriesRoom` caps protect daemon memory from oversized `metrics-publish` payloads |

### Failure Routing

| Failure | Route To |
|---------|----------|
| Compilation error in foreign dirty file | Do not touch foreign file; report and hand back via `enter_plan_mode` |
| `ze-design-judge` refuses design | Address every judge finding in `spec-metrics-one-form-2-bgp.md` and re-judge |
| `ze-test-judge` refuses weakened assertion | Tighten replacement assertions to prove full state presence and failure semantics |
| Benchmark scrape > 1s on Mac | Profile allocations and adjust cell/slice reuse before closure |

## Design Insights
- Recorded as `Design documents`, `Key Design Decisions`, and `Known Limitations` below.

## Owned journal rows
| Class file | Date | Surface (short) |
|------------|------|-----------------|
| - | - | - |

## Key Design Decisions
| Decision | Alternatives Considered | Rationale |
|----------|------------------------|-----------|
| Add `NumberHistogram` to `internal/core/metrics` | Scalar `_seconds` gauges/counts | Preserves latency buckets (`histogram_quantile`) inside unified subject lifecycle while checking metric kind uniqueness |
| Keep `peer/session` and `peer/lifecycle` separate | Single merged state set | Preserves exact RFC 4273 protocol states beside orthogonal reactor hold/passive/backoff states |
| Share `ze_peer_*` names across peer and peer+family label sets | Separate `ze_peer_family_*` metric names | Child 1 unchecked collector already permits optional `family` label under one name without breaking scrapes |
| Drop `shard` label from Loc-RIB and BestPrev metrics | Keep per-CPU shard index `0..63` | Eliminates CPU-dependent cardinality explosion while keeping family-level operational visibility |
| Consolidate 3 dial/attempt/backoff histograms under `ze_peer_duration_seconds{about="lifecycle",phase}` | 3 separate subjects or artificial `dial` state | Zero artificial states and bounded series (`4` phases x `8` buckets) |

## Known Limitations
- `network_instance/bgp` emits `running` (and configured sub-numbers) only on BGP-configured instances in Child 2; non-BGP network instances receive daemon-filled `not-configured` once Child 3 (`spec-metrics-one-form-3-igp-ipsec`) adds the shared daemon-filled target list alongside OSPF and IS-IS.
- Five reactor lifecycle metrics (`ze_uptime_seconds`, `ze_plugin_startup_seconds`, `ze_api_ready_seconds`, `ze_config_reloads_total`, `ze_config_reload_errors_total`) belong to Child 5 (`metric-names.tsv` column 7 = `5`) and remain unchanged here.

## RFC Documentation (Scope: plugin)

| RFC / section | Default configuration and required behavior | Explicit options / extensions to preserve | Tests of default behavior | Tests preserving options / extensions |
|---------------|---------------------------------------------|-------------------------------------------|---------------------------|---------------------------------------|
| RFC 4271 / 4273 `bgpPeerState` and `ConnectRetryCounter` | `ze_peer_state{about="session"}` reflects exact FSM states; `ze_peer_attempts{about="connect-retry"}` zeroes on start/stop | Passive mode reflected in `about="lifecycle"` | `TestPeerFSMStateSubject`, `peer_stats_test.go` | `TestPassivePeerLifecycleSubject` |
| RFC 9234 BGP Role OTC | Exact reject/suppression reason taxonomy mapped onto `ze_network_instance_routes_total{about="role"}` | Strict mode and export set rules unchanged | `role/metrics_test.go` | `bgp-role-export-reload.ci` |

## Checklist

### Pre-Spec Verification (before the design is presented)
- [ ] Metadata table present, with a valid Status, Depends, Phase and Updated
- [ ] `ai/INDEX.md` keyword table checked
- [ ] `standards/rfc/short/` summaries exist for referenced RFCs
- [ ] Template format followed: the 🧪 emoji, tables rather than prose, `[ ]` never `[x]`
- [ ] No code snippets
- [ ] Subsystems changed names the directories of the feature code, not only test trees, and no file
- [ ] Current Behavior and Data Flow sections completed
- [ ] AC-N rows carry testable assertions
- [ ] Every assumption has a Basis and a validation method; every failure mode is a risk row
- [ ] Required Reading carries `→ Decision:` / `→ Constraint:` checkpoints
- [ ] Integration and Documentation checklists answered Yes/No/N-A with evidence
- [ ] Public Pages table filled from `./le doc pages list` and repo grep

### Goal Gates (MUST pass)
- [ ] AC-1..AC-6 all demonstrated
- [ ] Every user story has a working path and a passing test
- [ ] Wiring Test table complete: every row a concrete test name, none deferred
- [ ] The targeted tests for what changed pass, run in the main checkout by the main thread
- [ ] Feature code integrated (`internal/*`), not library-only
- [ ] Integration and Documentation checklists verified complete
- [ ] Architectural Verification table filled, including registration over hardcoding
- [ ] Critical Review passes, and `ai/rules/quality.md` satisfied
- [ ] Every A-N confirmed or refuted, none `unvalidated`
- [ ] Every item this spec did not do is named in Known Limitations or its own spec

### TDD
- [ ] Tests written
- [ ] Tests FAIL
- [ ] Tests PASS
- [ ] Boundary tests for all numeric inputs
- [ ] Functional `.ci` tests for end-to-end behavior
- [ ] Interop checker updates validated

### Closure
- [ ] Append `plan/templates/TEMPLATE-CLOSURE.md` and complete every section in it
- [ ] `/ze-review` gate clean, recorded via `internal/le/spec/review.go`
- [ ] Any lesson routed to its governing surface under `ai/rules/planning.md`
- [ ] **Commit A:** code + tests + docs + edited spec
- [ ] **Commit B:** `remove plan/release/fixes/spec-metrics-one-form-2-bgp.md` only

## Review Gate

### /ze-review Runs
| Run | Reviewer | Scope | Outcome | Artifact |
|-----|----------|-------|---------|----------|

### /ze-review-spec Runs
| Run | Reviewer | Scope | Outcome | Artifact |
|-----|----------|-------|---------|----------|
