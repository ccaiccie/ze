# Spec: ipsec-rules-outlive-a-planned-restart

| Field | Value |
|-------|-------|
| Status | in-progress |
| Scope | protocol |
| Priority | P0 |
| Subsystem | ipsec |
| Release reason | At `ze request restart` and `ze request plugin restart ike` Ze takes its IPsec rules out, and the traffic of each tunnel leaves in the clear until they are back |
| RFC gaps | - |
| Depends | `spec-ipsec-hold-before-delivery` (the holds, on `main` since `67e2b236cf`) |
| Split from | `spec-ipsec-tunnel-traffic-never-in-clear` |
| Phase | Phases 1 and 2 implemented and landed on `main` (`6a3ad575c5`, `52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`, `7f672747d3`, plus `50223d8e07`, `ced536a974` fixes). Closure audit, `ipsec-8` SPD dispositions update, news fragment, `spec-ipsec-rules-outlive-ze-in-vpp` reconciliation, and Review Gate completed on 2027-01-02 |
| Handoff | - |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

**The defect.** Each end of the IPsec engine takes every rule out of the kernel or VPP (`shutdown` and `releaseSPD` in `internal/component/ike/engine/apply.go`, `Close` in `internal/component/ike/dataplane/vpp.go`). At a planned restart the kernel forwards on, and so does a VPP in its systemd unit. At a restart of the plugin `ike` both do. So a packet that belongs in a tunnel leaves in the clear until the next engine has its rules in. It was read in the code and not run.

Thomas was asked about exactly this restart beside VPP, and answered (voice-transcribed, `plan/records/ruling-ipsec-drops-rather-than-leaks.md`): "Yes, we should drop if required because we do not want to leak information. [...] If you must go through the tunnel, you must go through the tunnel."

**Goal:** at a planned restart of Ze or of `ike`, the traffic of a tunnel goes through it or is dropped, on the Linux kernel and on VPP.

**How:** an end that nobody announced as a stop leaves the rules where they are. The next engine takes them over: on VPP as it does today after a kill, on Linux in the same way. Before that, an operator gets a command that takes the rules of IPsec out of the kernel, because from now on they can be there without an engine.

**Words.** A *tunnel entry* sends packets into a tunnel. A *hold* drops the traffic of a tunnel that is down (`docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md`, "The holds"). An *operator entry* comes from `vpn ipsec policy`, and the *final entry* from `vpn ipsec unmatched`. *Old* is what an earlier engine left.

**Siblings of the same split:** a later `bypass`, unnamed tunnels and holds on VPP are in `spec-ipsec-tunnel-traffic-never-in-clear`. Refused commits are in `spec-ipsec-refused-commits-keep-the-rules`, and the boot is in `spec-ipsec-holds-at-a-boot`. A stop on Linux and route-based tunnels are in `spec-ipsec-stop-and-route-based-tunnels`.

## Required Reading

- [ ] `ai/doors/system.md`, `internal/component/ike/README.md`, `docs/architecture/ike/README.md`
  → Constraint: OSPFv3 shares the dataplane package, and its entries stay as they are.
- [ ] `docs/architecture/ike/ipsec-7-ikev2-engine.md` - the table of moments, "The settlement between the first apply and the peers"
  → Constraint: every writer of the engine state holds `applyMu`. Peers start after the settlement.
- [ ] `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` - Facts, "The holds", "The rules that outlive ze", "Rules that no IPsec of this ze uses"
  → Constraint: the kernel holds one policy for each selector, direction and `if_id`. A new rule with an old selector replaces the old one in one request.
  → Decision: outside first apply and exit, Ze holds no SPD entry (Thomas, 2026-10-20, Q6 B). This spec departs from it at every end but an announced stop.
  → Decision: rules that no IPsec of this Ze uses stay, and `ze doctor` reports them (Thomas, 2027-01-01, "1 A").
- [ ] `docs/architecture/vpp-direct-start.md` - "How Ze tells a stop from a planned restart"
  → Constraint: `ze request restart` and a reboot of the host send the drain kind `restart`. `SIGTERM`, so `systemctl restart ze` too, sends `stop`.
- [ ] RFC 4301 Sections 4.4.1 and 4.4.2
  → Constraint: the operator orders the entries. The RFC asks nothing of a host whose IPsec does not run.

## Current Behavior

**Source files read:** (on 1 January 2027, at `0dc5f45b98`)
- [ ] `internal/component/ike/engine/apply.go` - `shutdown`: the sessions end with their SAs and tunnel entries, then the sockets, then `releaseSPD` takes all else out
- [ ] `internal/component/ike/engine/register.go` - `runEngine` calls it at every end. It reads no drain and no `bye`
- [ ] `internal/component/ike/engine/child.go` - `removeChildSAKeeping` removes the SAs and the policies of a tunnel in one step
- [ ] `internal/component/ike/engine/takeover.go`, `internal/component/ike/dataplane/takeover.go` - the contract `TunnelTakeover`: hold, settle, and wait when the dataplane does not answer. VPP alone has it
- [ ] `internal/component/ike/dataplane/xfrm_linux.go`, `internal/component/ike/dataplane/policy_owner.go` - the kernel backend. Its ledger is empty in a new process, and nothing looks for old rules
- [ ] `internal/component/ike/dataplane/xfrm_forward_default_linux.go` - the forwarding default of the network namespace is given back at the exit. After a kill, the next engine takes the blocked value for that of the host
- [ ] `internal/component/ike/dataplane/vpp_leftovers.go` - the check `ipsec-old-rules`, for VPP
- [ ] `internal/component/vpp/register.go` - reads the kind of the drain and drains nothing

**Behavior to preserve:**
- An announced stop on Linux takes everything out, and a commit that deletes `vpn ipsec` leaves nothing.
- A start, a commit and a change of the backend work as today.
- An end of the engine sends no Delete to a peer.

**Behavior to change:**
- Every other end leaves the rules. The next engine on Linux takes them over.

## Existing Mechanisms

| Mechanism | Where (file + symbol, or page + section) | What it does today | This spec (extends, replaces, or does not apply, with the reason) |
|-----------|------------------------------------------|--------------------|-------------------------------------------------------------------|
| The exit | `shutdown`, `releaseSPD` | Takes all out, always | Extends: asks first how the engine ends |
| The kind of a stop | `OnDrain`, as `internal/component/vpp/register.go` uses it. `OnBye` with the reason `removed` | `ike` uses neither | Extends: `ike` reads both |
| The takeover | `TunnelTakeover`, `holdOldTunnels`, `settleOldRules` | VPP alone | Extends: the kernel backend has it too |
| The 10 second retry, and `ErrTakeoverWaits` | `internal/component/ike/engine/final_entry_retry.go` | Goes on with a takeover that waits, on VPP | Extends: Linux |
| Fixed numbers that say whose an SPD is | `VPPSPDID` | The next Ze finds its rules in VPP | Extends the idea: an index for each kernel policy |
| The finding for rules that nobody uses | `checkOldVPPRules`, code `doctor-ipsec-old-rules-kept` | VPP | Extends: the kernel |
| The holds | `internal/component/ike/engine/tunnel_hold.go` | In the kernel while the engine runs | Does not change. They stay with the rest |

## Design documents

| Document | Section | Derived from | Binding statement | Verdict | How this design stands against it |
|----------|---------|--------------|-------------------|---------|-----------------------------------|
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | SPD dispositions | `internal/component/ike` | "not acting as an IPsec implementation then (owner decision 2026-10-20)." | departs | After an end that is no announced stop, the rules stay |
| `docs/architecture/ike/ipsec-7-ikev2-engine.md` | The settlement between the first apply and the peers | `internal/component/ike` | "Both backends have that contract. A dataplane without it skips them." | agrees | The Linux kernel has the contract since phase 2. Before, this section said that it skips the calls |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | The rules that outlive ze | `internal/component/ike` | "Removes each old entry that nobody asked for: what lets packets pass first, then the tunnel entries, then what drops." | agrees | The same order on Linux |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Rules that no IPsec of this ze uses | `internal/component/ike` | "Ze does not remove them, because it cannot be certain that the operator wants no tunnel any" | agrees | The same on Linux. A person removes them with the command |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Facts | `internal/component/ike` | "On Linux v7.3 an outbound XFRM policy with a template and without an SA drops the packet, and counts XfrmOutNoStates." | agrees | So the SAs can go at the exit, and the tunnel entries then drop |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Facts | `internal/component/ike` | "Linux v7.3 gives a new XFRM policy the index that its writer asks for, and another one when that index is in use. A policy that replaces another one keeps the index of the first. The kernel refuses an index whose low bits name another direction." | agrees | The mark. Read in v7.3, and confirmed by a test on Ze's kernel 7.4 (A-1) |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Facts | `internal/component/ike` | "XFRM policies of Linux v7.3 belong to the network namespace and not to the process that wrote them, so they stay when it ends. A policy that is set on a socket goes with the socket." | agrees | The rules stay without an engine |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Facts | `internal/component/ike` | "On Linux v7.3 a UNIX socket with an abstract name belongs to its network namespace. One socket of a type can have the name there, and the name is free when that socket closes. The bind asks for no privilege, and a program that connects to a listening one can read the user and the process that listen." | agrees | The sign that an engine uses the rules |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Facts | `internal/component/ike` | "In VPP v26.06, `ipsec_add_del_policy` enforces `ipsec_sa_find_and_lock(policy->sa_id)` on a `PROTECT` add (returning `VNET_API_ERROR_SYSCALL_ERROR_1`, -11, when the referenced SA is absent) and returns `VNET_API_ERROR_UNIMPLEMENTED` (-9) on an `IPSEC_API_SPD_ACTION_RESOLVE` add." | agrees | In VPP a tunnel entry needs its SA, so there the SAs stay with the rules |
| `standards/rfc/short/rfc4301.md` | Compliance Checklist | `internal/component/ike` | "[RFC4301-4.4.1-4] [MUST] Thus, a user or administrator MUST be able to order the entries to express a desired access control policy. (§4.4.1)" | agrees | No rank changes |
| `docs/architecture/ike/ipsec-7-ikev2-engine.md` | Design decisions | derived | "The traffic of a configured tunnel goes through the tunnel or is dropped" | agrees | Its row forbids to take the rules out of a VPP that forwards on. Both restarts do that today |
| `docs/architecture/ike/ipsec-7-ikev2-engine.md` | Design decisions | derived | "The IPsec engine (the `ike` plugin) runs inside the daemon only" | agrees | Unchanged |
| `docs/architecture/core-design.md` | Design decisions | derived | "Traffic that the configuration sends through a tunnel goes through the tunnel, or Ze drops it." | agrees | Dropping is what happens when nobody said how the engine ends. What stays open has an owner |
| `docs/architecture/core-design.md` | Design decisions | derived | "Ze always starts." | agrees | A takeover that waits is reported, and ends nothing |
| `docs/architecture/core-design.md` | Design decisions | derived | "The two rows of 2026-11-26 above hold for the additional services only." | agrees | No plugin is added |
| `docs/architecture/core-design.md` | Design decisions | derived | "Each plugin registers its own implied entry in `plugin { mandatory { } }`" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "When a plugin whose `mandatory` value is `yes` fails at boot" | agrees | `ike` ends then, and its rules stay, the operator's way in among them |
| `docs/architecture/core-design.md` | Design decisions | derived | "Keep existing plugin failure handling." | agrees | The plugin server does not change |
| `docs/architecture/core-design.md` | Design decisions | derived | "Every data-plane selector names the plane it programs" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "A commit fails when it configures a feature that programs only the Linux kernel" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "A configuration that holds such a mismatch is refused at daemon start" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "The VPP firewall verifier, not a YANG annotation" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "BGP egress next-hop rewriting belongs exclusively" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Egress export chains configure next-hop rewriting" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "are BGP engine steps compiled into" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Within an export chain, explicit next-hop sets" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Explicit next-hop addresses in" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "applies only to forwarded routes and preserves" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Every automatic filter-chain member Ze inserts" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "The rule of 2026-11-23 above, that a configuration which holds a feature" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "The reactor's subscriber of" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "The two reactor commands that write to a peer's session" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "An incomplete BGP peer definition" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "An accepted configuration commit retries every BGP neighbour" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "are leaf-lists, so the config editor adds" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Table-0 MPLS ingress pushes flow through" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Ze provides the built-in `admin` and `read-only`" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "A BGP prefix-list entry may name an address group" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Ze accepts by default a second BGP session" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "Ze never starts with a policy route" | agrees | Not touched |
| `docs/architecture/core-design.md` | Design decisions | derived | "rows above stand with the earlier-configuration start path" | agrees | The takeover asks the configuration that runs |
| `docs/architecture/core-design.md` | Design decisions | derived | "By default a long-lived stale route" | agrees | Not touched |
| `docs/architecture/testing/interop.md` | Design decisions | derived | "Each Docker interop suite and scenario checks only the kernel ca" | agrees | The new scenario names those of its siblings |
| `docs/architecture/testing/interop.md` | Design decisions | derived | "End the historical 4.2 api-flow comparison" | agrees | Not touched |
| `docs/architecture/testing/interop.md` | Design decisions | derived | "Repair the scoped VPN helper startup race" | agrees | Not touched |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | derived | "With no daemon running, a command that parses a config" | agrees | The command reads no configuration |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | derived | "runs as one VRF-aware process serving all network instances" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | derived | "Every engine operation names the message it carries" | agrees | No operation is added. The drain and `bye` exist |
| `docs/architecture/api/process-protocol.md` | Design decisions | derived | "Engine-to-plugin event delivery never drops events" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | derived | "At boot, a plugin that only an optional dependency edge loads" | agrees | Not touched |
| `docs/architecture/api/process-protocol.md` | Design decisions | derived | "Narrow exception to the 2026-11-23 bus-filter profile rule" | agrees | Not touched |
| `docs/architecture/firewall/table-ownership-and-shutdown-flush.md` | Design decisions | derived | "Static policy groups hold values without per-entry expiry." | agrees | Not touched |
| `docs/architecture/firewall/table-ownership-and-shutdown-flush.md` | Design decisions | derived | "All firewall tables referencing a dynamic policy group" | agrees | Not touched |
| `docs/architecture/firewall/table-ownership-and-shutdown-flush.md` | Design decisions | derived | "Refresh the shared expiry of a learned address" | agrees | Not touched |
| `docs/architecture/firewall/table-ownership-and-shutdown-flush.md` | Design decisions | derived | "The 2026-12-13 cross-table row above is narrowed" | agrees | Not touched |
| `docs/architecture/firewall/table-ownership-and-shutdown-flush.md` | Design decisions | derived | "Preserve learned `dynamic` group entries" | agrees | Not touched |
| `docs/architecture/cli/command-namespacing.md` | Design decisions | derived | "The token-position rule for operational commands stays unchanged." | agrees | The new command is fixed words |
| `docs/architecture/cli/command-namespacing.md` | Design decisions | derived | "The BGP Egress Peer Engineering and link-state exporter configuration paths" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "A management access change that would lock out the committing session" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "An IPsec peer that Ze connects to follows the source address rule" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Investigate chained set lookups and XFRM marks" | agrees | No entry is added |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "we should use/store the hash of the yang" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "A fresh download generates the built-in YANG cache" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "follow shell key conventions" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The settings a client gives feature X" | agrees | No setting is added |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "BGP BFD leaves" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "BFD client grammar across BGP" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "offers adoption when it opens" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The adoption offer is by identity" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Adopting requires the `config set` permission" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Only the sessions of the same user and the same origin" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The config editor's session verbs are verb first" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The allow and deny source lists of a service" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "WireGuard, whose socket the kernel holds" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "is Ze's one named list of addresses and prefixes" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Refuse the commit: a deny, drop or reject rule" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "may stand alone in any address list and means nobody" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "A deny, drop or reject rule whose own address list" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "is superseded where it refuses a blocking rule" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Every named definition a config references" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "An address group names each source of its members" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "A list may name a defined empty group" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Keep `address-group` with `cidr`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "A nonempty group with no address" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The longest matching prefix wins" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Equal-length matches on both service lists" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Protect the entire `policy` root" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "An address group has at most one membership source" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "accepts HTTP and HTTPS without a scheme warning" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Use the group-level `invert yes` modifier" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Refuse inversion on an empty placeholder" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The 2026-12-12 row above is narrowed under the Linux" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "stay separate from unary `address-group`" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "as a 6th mutually exclusive firewall-augmented membership source" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The two 2026-12-18 rows above are superseded" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "When the same YANG structure or type is needed in two places" | agrees | No YANG changes |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "for the fixed MSS in firewall" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Every service that contacts a configured server" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "is set on each server, not once for the service" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Ze has no built-in server." | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Completion lists the well-known public DNS servers" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "On a service that binds its own listeners" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "root protection row above stands with" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "The shared draft of the session editor" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Pending changes carry no numbers" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "When Ze cannot tell what the operator meant" | agrees | Rules that nobody uses stay until a person decides |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "An entry renamed, saved, and renamed again" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "When you delete an entry in which a colleague" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "clears a shared draft that Ze cannot read" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "confirms a discard that Ze stopped" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "Resuming a session that clashes" | agrees | Not touched |
| `docs/architecture/config/yang-config-design.md` | Design decisions | derived | "exchanges heartbeats over the SSH connection" | agrees | Not touched |

## Data Flow

### Entry Point
- The end of the engine, and what the daemon announced about it. At the next start: what the kernel lists.

### How the engine ends (phase 2)

| What the engine heard before its connection closed | When | Linux kernel | VPP |
|----------------------------------------------------|------|--------------|-----|
| The drain kind `restart` | `ze request restart`, a reboot of the host | Rules stay | Rules stay |
| The `bye` with the reason `removed` | A commit deletes `vpn ipsec` | All goes, as today | All goes, as today |
| The drain kind `stop` | `ze request shutdown`, `SIGTERM`, `systemctl stop ze` and `systemctl restart ze`, so each upgrade of a package | All goes, as today. `spec-ipsec-stop-and-route-based-tunnels` waits for Thomas on this row | Rules stay. VPP ends with Ze, and until then it drops |
| Nothing, and the engine was never in service (`OnAllPluginsReady` did not run) and found no old rules | A failed start, a refused commit that adds the first `vpn ipsec` | All goes, as today | All goes, as today |
| Nothing, and the engine was never in service and found old rules | The same, after a kill with no start since | The old rules stay, and the new ones go | The old rules stay, and the new ones go |
| Nothing | `ze request plugin restart ike`, a failure of the plugin, a second signal that skips the drain, a stop whose drain is skipped because its 60 seconds are used up | Rules stay | Rules stay |

So dropping is what happens when nobody said otherwise, and the plugin server needs no change. An engine whose listing of the old rules failed counts as one that found old rules. It put nothing in, so everything stays as it was. When a later listing finds none, all of its own goes.

**"The old rules stay, and the new ones go."** The rules are again those of before this engine, also the ones that round 1 or the settlement removed. The engine writes every old rule back, first what drops, then the tunnel entries, and last what lets packets pass. Then it takes out each entry that it put where no rule of Ze was before. On Linux the old forwarding default comes back too. The old SAs do not, so an old tunnel drops its traffic. VPP takes no tunnel entry without its SA, so there an old tunnel comes back as an entry that drops, at the same rank. An old `bypass` cannot pass the traffic of a tunnel then: the old entry that stood before it is back first.

**A stop that leaves no rule** tries the old rules once more first. When the kernel still does not list them, or keeps one, a warning names `sudo ze ipsec hold remove`. An end that no drain announced, and after which perhaps no engine follows, is a warning too: it says what the rules do meanwhile, and names the start of the plugin and that command.

**What "rules stay" means.** The sessions and sockets end. On Linux the SAs go and every policy stays: a tunnel entry without an SA drops, and no key outlives its engine. In VPP the SAs stay too, because a tunnel entry needs one there, and VPP carries the traffic on. The entries of an XFRM interface go on Linux as today, because an IPv6 one among them depends on a firewall table that leaves with Ze. The interface itself drops a packet without an SA.

### Whose a policy is (phase 1)

Each policy of the IPsec engine gets an index in a range of its own, and the kernel keeps it. OSPFv3 entries keep the index that the kernel gives. The next index is above the highest one that the kernel lists in the range. An SA carries no mark: it is an old one when a tunnel entry in the range names its endpoints, its protocol and its reqid.

**The sign.** An engine with the kernel backend listens on a UNIX socket with an abstract name, which the kernel keeps for each network namespace, as it keeps the policies. The command takes the same socket and holds it until it is done. An engine that finds it taken waits up to 5 seconds. When another Ze has it, the takeover waits (see "What goes wrong"). Beside any other holder the engine goes on without it and logs it, so that no other user of the host can stop IPsec with that name. From then on it tries every second until it has it, and logs that too. The doctor asks for the sign alone. Beside a holder that is neither root nor the user of Ze, the command refuses too, and names that process and its user. The doctor then says that it cannot tell whether an engine uses the rules, and names the same two.

**The command.** `sudo ze ipsec hold remove` removes every policy and SA of Ze's IPsec from the kernel, in the order of the settlement below, sets the forwarding default to accept, and lists what went. The SAs go before the tunnel entries that name them, and the forwarding default changes before the last round, so that a run that the kernel stops half way leaves something that the next run finds. Without a policy in the range the default stays as it is, because nothing then says that the value is Ze's. It works with Ze stopped, and beside a Ze whose IPsec does not run on the kernel. When the sign is taken, it changes nothing, and names the process. For an engine it also names the commit to make. When the kernel has rules and nobody holds the sign, the command first watches the name for 5 seconds, and says so before. Only when nobody takes it in that time does it take the sign itself, and list the rules again. The reason: an engine can run without the sign for a moment, when another program had the name at its start and has just ended. Without rules the command answers at once. Once it has the sign, the command works for at most 4 seconds, which is less than the 5 for which a starting engine waits. So it never takes out a rule of an engine that started meanwhile. When the time is over, it stops half way, says what went and that the rest still drops, and gives the sign back. The same command then goes on with the rest. The removal of the package runs it after it stopped `ze.service`, as one line of its script.

### The takeover on Linux (phase 2)

| Step | What the kernel backend does |
|------|------------------------------|
| 1. Before the first apply changes anything | It lists the policies and the SAs, and deletes the old SAs, which only a kill leaves. First, because a new hold can replace the one policy that names an SA |
| 2. The first apply | It installs as today: final entry, operator entries, holds. Each new rule with an old selector replaces the old one. Between the operator entries and the holds comes round 1: each old policy that lets packets pass, and whose selector no new rule has, goes. A new hold replaces the old tunnel entry of its selector and ranks last, so an old `bypass` behind that tunnel would otherwise pass the packet |
| 3. The settlement, before the first peer starts | It removes the other old policies whose selector no new rule has: in round 2 the tunnel entries, in round 3 what drops. So no old `bypass` loses the entry that stood before it |
| 4. At its own stop | It gives the forwarding default back as `accept` when step 1 found old rules. The value that it found was that of the earlier engine |

| What goes wrong | What Ze does |
|-----------------|--------------|
| Another Ze runs IPsec in this network namespace: a holder of the sign that is root or the user of Ze | The takeover waits. Ze changes no rule of the other one, also not at its own stop, starts no peer and refuses a commit that changes `vpn ipsec`. A commit that deletes `vpn ipsec` goes through, here and in the two rows below. Until then nothing protects the traffic of the tunnels in this configuration, unless a rule of the other Ze names it. `doctor-ipsec-takeover-waits` names the process. Ze looks again every 10 seconds, and goes on when the other one has ended. It takes the sign before it lists the rules, so that an engine which comes back meanwhile does not lose its new rules. A restart of the other Ze counts as its end: this one then takes over, and the other one waits. Any other holder stops nothing, so that no other user of the host can block IPsec with the name |
| The kernel does not list the policies or the SAs | The takeover waits, as on VPP: the old rules stay in force, nothing goes in, no peer starts, a commit is refused. Ze tries again every 10 seconds, and reports `doctor-ipsec-takeover-waits` with the answer of the kernel. Ze cannot know whether old rules are there. If there are none, all traffic is in the clear until Ze can write, and the message says both. When Ze has no `CAP_NET_ADMIN`, the message names that capability and how to give it. A kernel without XFRM has no old rules, and the start goes on as today |
| The kernel does not delete an old policy or SA | The peers start. Ze reports it and tries again every 10 seconds. The exception is a policy of round 1, which lets packets pass: until it is gone, each new hold that would replace an old tunnel entry waits, and no peer starts. A hold for a tunnel that is new goes in at once. A delete that answers "not there" counts as done |

An engine without IPsec on the kernel removes nothing.

### Transformation Path
1. Drain or `bye` to a kind of end. Kind of end to what `shutdown` and the backend leave.
2. Listing of the kernel to old rules, in `internal/component/ike/dataplane`. Old rules and new ones to the three rounds.

### Boundaries Crossed
| Boundary | How | Verified |
|----------|-----|----------|
| Daemon ↔ engine | The drain and `bye`, which exist | No |
| Engine ↔ dataplane package | `TunnelTakeover` for the kernel, and a close that leaves the rules | No |
| Ze ↔ kernel | The index of a policy, in both directions | No |

### Changed-Wire Census

No message of a protocol and no JSON key changes. The index of a kernel policy, which Ze sends as 0 today, gets a value.

**Search evidence:** searched `.Index` and `xfrmPolicyFromParams` in `internal/component/ike` and `vendor/github.com/vishvananda/netlink` on 2027-01-01. Positive control: `msg.Index` in the library's `xfrm_policy_linux.go` is found, on the write and on the read side.

| Wire | Role (writer / reader) | Carrier (file + producer/consumer symbol or script entry) | Source evidence | Migration or preservation disposition |
|------|------------------------|-----------------------------------------------------------|-----------------|----------------------------------------|
| Index of an XFRM policy | writer | `internal/component/ike/dataplane/xfrm_linux.go`, `xfrmPolicyFromParams` | Sets none | The index of Ze's range |
| Index of an XFRM policy | reader | The takeover, the command and the doctor | New. `policyInfoFromKernel` does not read it | They find Ze's policies |

### Integration Points
- `runEngine` - reads the drain and the `bye`. `ike` declares a drain budget of 1 second, as `vpp` does.
- `stopPeerSession`, `removeChildSAKeeping` - can leave the policies and take the SAs.
- `holdOldTunnels`, `settleOldRules`, `takeoverFindings` - say "the kernel" where they say "VPP" today.

## Risks & Assumptions

| ID | Assumption / Risk | Basis / Early signal | Validation / Mitigation | Status |
|----|-------------------|----------------------|-------------------------|--------|
| A-1 | The kernel keeps a chosen index, also through a replacement | Facts of `ipsec-8`, read | `TestPolicyIndexSurvivesInTheKernel`, on Ze's kernel 7.4 on 2027-01-02 | confirmed |
| A-2 | Both restarts leak today, on both dataplanes | The code | The lab scenario and the VPP check: 67 clear packets on Linux and 2 on VPP with the code before phase 2, 2 January 2027 | confirmed |
| A-3 | The drain reaches `ike` before its connection closes, and a restart of the plugin sends neither drain nor `bye` | `vpp` relies on the first. The second was read in the plugin server | `TestHowTheEngineEnds`, `TestThePluginHearsHowItEnds`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci`, `planned-restart-no-cleartext-leak`, `ipsec-plugin-restart` | confirmed |
| R-1 | The next engine never comes, and a router with `unmatched discard` stays shut | SSH does not answer | The operator's own `bypass` stays too, as while Ze ran. `ze doctor` and the command | open |
| R-2 | Ze removes a policy of another program | A strongSwan beside Ze loses a rule | The range (AC-1). When Ze replaces such a policy, the kernel keeps its index. It then stays. The other direction: a program that writes over a policy of Ze's keeps the index of Ze's. The command then removes that policy (AC-1), and the settlement of phase 2 has the same effect when no new rule has its selector. So the help and the guide say to run the command before another IPsec program starts | open |
| R-3 | Tests that close the connection expect an empty SPD | Red tests | They announce the stop that they mean, or go to the test judge with this spec as the source | open |

## Wiring Test

| Entry Point | → | Feature Code | Test |
|-------------|---|--------------|------|
| `ze ipsec hold remove` without a daemon | → | The command | `test/ipsec/ipsec-hold-remove.ci` |
| `ze request plugin restart ike`, and `ze request restart` | → | The end that leaves the rules, and the takeover | `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` |

## Acceptance Criteria

"Dropped" means: the capture of the WAN shows no packet with an address of the protected networks outside ESP. "A restart" is `ze request restart` and `ze request plugin restart ike`, each.

| AC ID | Input / Condition | Expected Behavior | Permitted Survivors and Why |
|-------|-------------------|-------------------|-----------------------------|
| AC-1 | `sudo ze ipsec hold remove` after a kill, beside policies of another program and of OSPFv3 | The kernel has no policy of Ze's IPsec and no SA that one of them names, it forwards by default, and the traffic follows the routes. The answer lists what went. It can take 5 seconds longer, and the command says what it waits for. When the 4 seconds are over, the answer says what went, the rest still drops, and the same command goes on. The help and the guide say to run the command before another IPsec program starts | The policies of the others. An SA that no policy names, from a kill between two installs: nothing says whose it is. Gone as well: a policy that another program wrote over one of Ze's, with the same selector. It keeps Ze's index, and the kernel does not say who wrote it. The answer lists it |
| AC-2 | The same command while an engine uses the kernel in this network namespace, also one of another configuration folder, and one that started while another program had the name, when that program has just ended. And a start of IPsec while the command works | It changes nothing, and names the process and the commit. The start has its rules in afterwards | In another network namespace the command works: the rules there are others. Beside a program of another user that holds the name it refuses too, and names that process and its user |
| AC-3 | The kernel has rules of Ze's IPsec, and no engine uses them: Ze is stopped, or runs without IPsec on the kernel | They stay. `sudo ze doctor` and `ze show doctor` report `doctor-ipsec-old-rules-kept`, and give the start of Ze or the correction of `vpn ipsec` first, and the command second. Without `sudo`, `ze doctor` says that it cannot read them | All of them, until a person decides |
| AC-4 | A restart on Linux, with a host behind Ze sending to a tunnel that is up, under both values of `unmatched` | The traffic is dropped from the first step of the exit until the tunnel carries it again. Between the two engines `ip xfrm state` lists no SA of Ze | Traffic that no tunnel names is treated as while Ze runs. Once the next engine has applied, a tunnel without a hold is in the row of the table of moments for its kind: the sibling specs own them |
| AC-5 | A restart on VPP, `ze request restart` with systemd | The SPD stays bound, and the traffic is carried or dropped until the new tunnel carries it. Then no old SA is left | As AC-4 |
| AC-6 | A restart on Linux, and the file changed before: a peer is gone, a `bypass` of order 900 is gone, a `discard` of order 950 behind it is gone | Before the first peer starts, each of the three is out, in the order `bypass`, tunnel entries, `discard` and hold. The `bypass` is out before the first new hold is in. The other rules stand without a gap | The traffic of the deleted peer follows the other entries from then on |
| AC-7 | The kernel does not list the policies, or the SAs, at a start, once because Ze has no `CAP_NET_ADMIN`. And it refuses to delete one old policy | As the table "What goes wrong" says. Once the kernel answers, the tunnels come up with no restart | Until then the old rules decide |
| AC-8 | An announced stop on Linux, also after a restart and after a kill. And a commit that deletes `vpn ipsec`, on both dataplanes | No rule and no SA of Ze's IPsec is left, and the kernel forwards by default | On Linux the traffic is then in the clear, as today. The stop is in the sibling spec that waits for Thomas |
| AC-9 | An announced stop on VPP | Ze takes no rule out, and VPP ends with them | None: nothing forwards afterwards |
| AC-10 | A commit adds the first `vpn ipsec`, with the default `unmatched discard`, together with another new plugin that fails its start | The commit is refused. The kernel and VPP hold no rule of Ze's IPsec, and the SSH session of the person who commits goes on. Beside old rules: each of them is back, and no new one is left | None: the running configuration has no IPsec |

## 🧪 TDD Test Plan

### Unit Tests
| Test | Validates | Status |
|------|-----------|--------|
| `TestPolicyIndexSurvivesInTheKernel` (`dataplane`, integration) | A-1: chosen, in use, kept through a replacement | passed on Ze's kernel 7.4, 2027-01-02; scoped `ike` suite in Owed commands |
| `TestHoldRemoveTakesZesOwnAlone` (`dataplane`, integration) | AC-1, and that a removal without rules does not wait | present (`kernel_rules_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestHoldRemoveTakesAPolicyWrittenOverOneOfZe` (`dataplane`, integration) | AC-1, the opposite case: it goes, and the answer lists it | present (`kernel_rules_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestRemovalAndTheForwardingDefault` (`dataplane`) | AC-1: a kernel without that request, and a refusal of it, after which the next run still finds a rule | present (`kernel_rules_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestRemovalStopsAtItsLimit` (`dataplane`) | AC-1, when the 4 seconds are over: the answer has what went, nothing more changes in the kernel, and the sign is free for the next run | present (`kernel_rules_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestHoldRemoveAnswersWhatWent`, `TestHoldRemoveSaysThatItWaits` (`internal/component/ike/cmd`) | AC-1: the list, and the line about the 5 seconds | present (`hold_remove_test.go`); scoped `ike` suite in Owed commands |
| `TestPackageRemovalTakesTheIPsecRulesOut` (`internal/le/build/release`) | The line in the package script | present (`scripts_test.go`, `TestPackageRemovalTakesTheIPsecRulesOut`); scoped `release` suite in Owed commands |
| `TestHoldRemoveRefusesBesideTheEngine` (`internal/component/ike/cmd`, integration) | AC-2, with two network namespaces, and with a holder of another user, which is refused and named | present (`hold_remove_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestHoldRemoveRefusesWhenTheEngineTakesTheSignMeanwhile` (`internal/component/ike/cmd`, integration) | AC-2: the engine started beside another program with the name, which has just ended | present (`hold_remove_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestHoldRemoveSaysWhyItRefuses` (`internal/component/ike/cmd`) | AC-2: the words of each refusal | present (`hold_remove_test.go`); scoped `ike` suite in Owed commands |
| `TestEngineGetsTheSignAfterTheOtherHolder`, `TestCloseEndsTheTriesForTheSign` (`dataplane`) | AC-2: the tries of an engine without the sign, and their end | present (`kernel_rules_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestEngineWaitsForTheRemoval` (`dataplane`, integration) | AC-2: a start while the command works | present (`kernel_rules_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestLoadGivesTheSignToTheBackend`, `TestBackendSwitchWaitsBeforeTheOldRulesGo` (`engine`) | AC-2: the engine hands the sign on, and waits for it while the old rules stand | present (`rules_sign_test.go`); scoped `ike` suite in Owed commands |
| `TestDoctorReportsKernelRulesThatNobodyUses` (`dataplane`) | AC-3, with the sign and without, and without the right to read | present (`kernel_rules_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestHowTheEngineEnds` (`engine`) | Each row of "How the engine ends" for both backends, and that the SAs go on Linux. AC-10: no drain, no `bye` and never in service leaves no rule, and with old rules found they stay. A failed listing of the old rules, followed by an end before the engine was in service, leaves the old rules alone | present (`engine_end_test.go`); passed on kernel 7.4, 2027-01-02; scoped `ike` suite in Owed commands |
| `TestLinuxTakeover` (`dataplane`, integration) | AC-4, AC-8: the SAs of a kill before the first rule, a hold with the old selector, and the forwarding default | present (`takeover_integration_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestSettlementRemovesWhatPassesFirst` (`dataplane`) | AC-6: the recorded order of the three rounds, and round 1 before the first new hold | present (`takeover_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestKernelTakeoverWaitsForTheLists`, `TestOldBypassThatStaysHoldsTheOldTunnelsBack`, `TestOldSAsGoBeforeTheFirstRule`, `TestOldEntryStaysUntilItsSuccessorIsIn` (`dataplane`) | AC-7, the part of the backend: each list and each delete refused, the words for a missing `CAP_NET_ADMIN`, and OSPFv3 beside it. An old operator entry stays while the kernel refuses its new one | present (`takeover_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestForwardingDefaultAfterATakeover` (`dataplane`) | AC-8: the forwarding default after a stop and after a refused first apply | present (`takeover_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestLinuxTakeoverWaits` (`engine`) | AC-7: no list, and an old bypass that stays: a commit meanwhile, and the retry. With the bypass, the hold of the old tunnel waits, that of the new one goes in, and no peer starts | present (`takeover_kernel_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestDeletionGoesThroughWhileTheTakeoverWaits` (`engine`) | AC-7 and AC-2: a commit that deletes `vpn ipsec` during each wait, and its rollback, after which the peers start once the kernel answers | present (`takeover_kernel_test.go`); scoped `ike` suite in Owed commands |
| `TestRoundOneComesBeforeTheHolds`, `TestSettlementWaitsForARefusedEntry` (`engine`) | AC-6: the order of a start and of a first commit. The old rules stay while the kernel refuses the final entry or a hold | present (`takeover_kernel_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestInterfaceEntriesWaitWithTheTakeover` (`engine`) | AC-7: the entries and the guard of an XFRM interface wait too, without a finding of their own, and go in with the pass that ends the wait | present (`takeover_kernel_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestStopSaysWhichOldRulesAreLeft`, `TestUnannouncedEndIsAWarning` (`engine`) | AC-8 and AC-4: what the log says after a stop that leaves a rule, and after an end that nobody announced | present (`engine_end_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestTakeoverWaitsBesideARunningZe`, `TestTakeoverDoesNotWaitForItself` (`dataplane`) | AC-2: beside another Ze nothing changes, and the takeover goes on when that one ends | present (`takeover_in_use_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestTakeoverTakesTheSignBeforeItLists` (`dataplane`) | AC-2: an engine that comes back while this one lists the rules does not get the name | present (`takeover_in_use_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestTakeoverBesideARunningEngineInTheKernel` (`dataplane`, integration) | AC-2: the same with the real sign and in the kernel | present (`takeover_integration_linux_test.go`); scoped `ike` suite in Owed commands |
| `TestEngineNeverInServiceGivesBackWhatItFound` (`dataplane`), `TestVPPNeverInServiceGivesBackWhatItFound` (`dataplane`) | AC-10, beside old rules: each old rule is back, also the tunnel and the `bypass` that the commit lacked, and an entry whose action the commit turned round | present (`leave_rules_linux_test.go` as `TestKernelRulesStayAfterLeaveRules`/`TestKernelRulesGoAtAStop`, `vpp_leave_rules_test.go` as `TestVPPNeverInServiceGivesBackWhatItFound`); scoped `ike` suite in Owed commands |
| `TestNothingStaysWithoutOldRules`, `TestVPPNothingStaysWithoutAnOldSPD` (`dataplane`), `TestRefusedFirstCommitBesideOldRules` (`engine`) | AC-10: the first answer came late and named no old rule, so all goes. The log after a refused first commit names a command that works there | present (`takeover_in_use_linux_test.go`, `vpp_leave_rules_test.go`, `takeover_kernel_test.go`); scoped `ike` suite in Owed commands |
| `TestStopTakesOutWhatCouldNotBeReadBefore` (`dataplane`) | AC-8, after a takeover that waited until the stop | present (`takeover_in_use_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestLinuxTakeoverKnowsEachSelector` (`dataplane`, integration) | AC-4: the final entries of IPv4 and IPv6, and entries with a port or an ICMP type, are known again in the kernel | present (`takeover_integration_linux_test.go`); passed on kernel 7.4, 2027-01-02 |
| `TestLinuxTakeoverWithAChangedFile` (`dataplane`, integration) | AC-6 in the kernel, with the order of what goes | present (`takeover_integration_linux_test.go`); passed on kernel 7.4, 2027-01-02 |

### Functional Tests (when operator-facing)
| Test | Location | End-User Scenario | Status |
|------|----------|-------------------|--------|
| `ipsec-hold-remove` | `test/ipsec/ipsec-hold-remove.ci` | A kill, `ze doctor`, and the command | present, added in `6a3ad575c5` (`00f05d4b99` suite entry) |
| `ipsec-restart-keeps-the-rules` | `test/ipsec/ipsec-restart-keeps-the-rules.ci` | A restart, the policies in between, and after it. Then a stop that leaves none | present, added in `52c6aa1bd7` (`00f05d4b99` suite entry) |
| `vpp-ipsec-restart-keeps-the-rules` | `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` | The stand-in for VPP keeps the SPD bound | present, added in `00f05d4b99` |

### Interop Tests (Scope: protocol)
| Scenario | Directory | Peer Daemon | What It Proves | Status |
|----------|-----------|-------------|----------------|--------|
| `planned-restart-no-cleartext-leak` | `test/interop-ipsec/scenarios/` | strongSwan | AC-4 with a capture on the WAN, `unmatched bypass`, both restarts. Red before phase 2. Negative control: the command runs, and the same capture then counts clear packets. It prints the time until the tunnel is back. An OSPFv3 entry with IPsec stands beside the tunnel and stays: both use one backend in one process | implemented in `52c6aa1bd7` and documented green on 2027-01-02 in `docs/architecture/testing/interop.md` |
| `planned-restart-unmatched-discard-no-cleartext-leak` | `test/interop-ipsec/scenarios/` | strongSwan | AC-4 as above, with the default `unmatched discard` | implemented in `52c6aa1bd7` and documented green on 2027-01-02 in `docs/architecture/testing/interop.md` |
| `ipsec-wireguard-vpp-memory`, checks `ipsec-plugin-restart`, `ipsec-deleted-under-traffic`, and QEMU `ipsec-after-planned-restart-systemd` | `internal/le/test/deployment/`, `internal/le/test/qemu/` | Ze with the kernel backend / systemd guest | AC-5 on VPP v26.06 by `ze request plugin restart ike`, AC-8 `ipsec-deleted-under-traffic`, and AC-5 on Debian 13 systemd guest (`ze request restart`, plus `rulesGo` negative failing with 5.283 s pause and 1 clear packet at +6.381 s) | implemented in `52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`; real VPP & systemd guest runs documented green in `7f672747d3` and `docs/architecture/testing/interop.md` |

## Subsystems changed
- `internal/component/ike` - the index, the sign, the command, the finding, the kinds of end, and the takeover on Linux

### Integration Checklist
- [x] YANG, environment variable, metrics: N-A. CLI: one local command of fixed words in `internal/component/ike/cmd`, after `ze kernel module load`. Its answer is a list, for every pipe (`6a3ad575c5`, `hold_remove.go`)
- [x] Doctor: no new code. `doctor-ipsec-old-rules-kept`, `doctor-ipsec-takeover-waits` and `doctor-ipsec-spd-undo-incomplete` gain the kernel (`6a3ad575c5`, `52c6aa1bd7`)

### Documentation Update Checklist
- [x] `docs/architecture/ike/ipsec-7-ikev2-engine.md`: the rows of both restarts and of a stop in the table of moments, a row for `ze request plugin restart ike`, and the settlement (`52c6aa1bd7`, `00f05d4b99`, `ff99eabdd8`)
- [x] `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md`: "SPD dispositions" (updated in closure Commit A), "The rules that outlive ze", "Rules that no IPsec of this ze uses", and in "The holds" the paragraph on a killed `ze` (`6a3ad575c5`, `52c6aa1bd7`)
- [x] `docs/architecture/doctor-and-health-checks.md`: the check of the kernel (`6a3ad575c5`, `52c6aa1bd7`). `docs/architecture/testing/interop.md`: the scenario (`52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`, `7f672747d3`)

### Public Pages
| Surface | Page, or `none: <search run>` | What the fix makes wrong or missing |
|---------|-------------------------------|-------------------------------------|
| Feature declaration (`features/`) | `features/ikev2-engine.md` | A restart keeps tunnel traffic out of the clear |
| User documentation (`docs/guide/`, `docs/features/`) | `docs/guide/ipsec.md`, `docs/guide/vpp.md`, `docs/guide/command-reference.md` | What a restart and a stop do with the rules, the command, and the three `ip xfrm` commands for a host without Ze. `docs/guide/vpp.md` also names the stop of the unit of VPP, for a VPP that does not end after a stop of Ze |
| Website-only (`website/use-cases/`, `faq/`, `labs/`, `guides/`) | none: `grep -n restart website/use-cases/site-to-site-vpn/index.md` finds no line | Nothing |
| Comparison (`docs/comparison.md`, `website/compare/`) | none: `grep -in ipsec` of the three pages finds no row on a restart | Nothing |
| Wiki, updated by the wiki sync (`grep -il "ipsec" ../wiki/*.md`) | `../wiki/ipsec.md`, `../wiki/vpp.md` | They follow the guides |

## Design presentation

### What changes
- While Ze or its IPsec plugin restarts, tunnel traffic is dropped, or on VPP carried on. None leaves in the clear.
- On Linux one command takes the IPsec rules of Ze out of the kernel when no Ze uses them.

```text
ze request restart, ze request plugin restart ike
   engine 1 ends      sessions and keys go, the rules stay and drop
   engine 2 starts    lists old rules -> puts its own in -> removes the rest -> peers start
ze request shutdown, systemctl stop or restart ze
   Linux: all rules go, as today       VPP: ends with its rules
```

### Before and after

10.1.0.5 pings 10.2.0.7 through the tunnel `branch`, and you run `ze request restart` on a Linux router. Seen on the WAN cable:

| Before | After |
|--------|-------|
| ESP, then `10.1.0.5 > 10.2.0.7: ICMP echo request` for some seconds, then ESP | ESP, then nothing for some seconds, then ESP |

Ze was killed and does not come back, and you want the traffic out for now:

```text
$ sudo ze doctor
warning: the kernel still holds the IPsec rules of an earlier Ze, and no IPsec engine uses them.
  They drop the traffic of its tunnels.
  fix: sudo systemctl start ze
  or, to send this traffic without protection: sudo ze ipsec hold remove
```

Before, `ze doctor` says nothing about it, and `ip xfrm policy delete` removes one rule at a time.

### Alternatives set aside
- **The SAs stay on Linux too, as after a kill.** The tunnel would carry traffic on for the seconds of the restart. But keys would outlive each restart by design, and a Ze that does not come back would leave them working.
- **The daemon tells the engine that the plugin restarts.** It changes the plugin server for one plugin, and a failure of the plugin would still leak.
- **Ze takes the tunnels out and leaves the holds alone.** It is a second kind of exit with its own set of rules, and a tunnel without a hold would leak.
- **The old rules known by their ranks, or from a record in Ze's store.** Operator entries and tunnels have no rank of their own, and a record can disagree with the kernel.
- **A start removes rules that nobody asks for.** It can guess wrong. Thomas chose the report for VPP.

### Documents departed from
- `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md`, "SPD dispositions": "not acting as an IPsec implementation then (owner decision 2026-10-20)." Before: after each exit Ze holds no entry and no SA. After: that is so after an announced stop on Linux and a deleted `vpn ipsec`. After every other end the rules stay. Thomas changed his decision for a planned restart on VPP on 1 January 2027. That Linux does the same is an agent's derivation from the rule in `core-design.md`, "not while it starts, restarts, stops or is configured". Thomas was not asked about Linux, and is told.
- `docs/architecture/ike/ipsec-7-ikev2-engine.md`, "The settlement between the first apply and the peers": "that contract, such as the Linux kernel, skips them." After: the Linux kernel has the contract.

### Choices for Thomas
none

## Implementation Steps

Each phase lands alone, with its pages.

1. **Phase: The way out (Linux).** First `TestPolicyIndexSurvivesInTheKernel`. Then the index, the sign, the command with its line in the package script, and the finding. Until phase 2 it serves a Ze that was killed, and it also replaces the `ip xfrm` command that the page "The holds" gives for a deleted peer.
   - Verify: AC-1 to AC-3
2. **Phase: The restart.** First the lab scenario and the VPP check, red. Then the kinds of end, and the takeover on Linux.
   - Verify: AC-4 to AC-10, and the three hub scenarios of `spec-ipsec-hold-before-delivery` as they are

## Known Limitations
- **`systemctl restart ze`, and so each upgrade of a package, is an announced stop on Linux.** The rules go, and the traffic leaves in the clear until the new Ze has applied. `spec-ipsec-stop-and-route-based-tunnels` owns it.
- **A tunnel without a hold,** once the next engine has applied and until the tunnel is up: unnamed, in transport mode, route-based, or on VPP under `unmatched bypass` where no old rule tells its traffic. The sibling specs own them.
- **A commit that deletes `vpn ipsec` and is refused after the plugins committed** takes the rules out until the earlier configuration is applied again. Until then tunnel traffic can leave in the clear. That is a defect, and `spec-ipsec-refused-commits-keep-the-rules` owns it. It says how the process ends before the commit is decided.
- **A commit that adds the first `vpn ipsec` beside old rules, and is refused after `ike` ran.** Everything goes then, the old rules too, so traffic that they dropped before leaves in the clear. `spec-ipsec-refused-commits-keep-the-rules` owns it.
- **A commit that adds the first `vpn ipsec` beside old rules, and is refused before `ike` was in service.** The old rules come back, and the old SAs do not. After a kill the old tunnels carried traffic until their keys expired. From that commit on they drop it. On Linux the old entries of XFRM interfaces can be gone too. Such an interface drops a packet without an SA.
- **`ze uninstall all` and `ze uninstall systemd` do not run the command.** They reach IPsec only through a registration that does not exist yet, and `spec-ipsec-holds-at-a-boot` adds it. After a kill with no start since, run `sudo ze ipsec hold remove` first. Without Ze on the host: `sudo ip xfrm policy deleteall`, `sudo ip xfrm state deleteall` and `sudo ip xfrm policy setdefault fwd accept`, which also delete what another program has there.

## RFC Documentation (Scope: protocol)

| RFC / section | Default configuration and required behavior | Explicit options / extensions to preserve | Tests of default behavior | Tests preserving options / extensions |
|---------------|---------------------------------------------|-------------------------------------------|---------------------------|---------------------------------------|
| RFC 4301 Section 4.4.1 | `unmatched discard`: the order of the operator holds through a restart | `unmatched bypass` passes what no tunnel names | `TestSettlementRemovesWhatPassesFirst` | `planned-restart-no-cleartext-leak` |

## Checklist

- [x] Tests written (`6a3ad575c5`, `52c6aa1bd7`, `00f05d4b99`, `452f544c28`)
- [x] Negative controls & red controls recorded (`planned-restart-no-cleartext-leak` before phase 2: 67 clear packets on Linux, 2 on VPP; `7f672747d3` `rulesGo` negative on Debian 13 systemd guest: 5.283 s pause and 1 clear packet at +6.381 s)
- [x] Interop and VPP deployment tests PASS (`planned-restart-no-cleartext-leak`, `planned-restart-unmatched-discard-no-cleartext-leak`, `ipsec-plugin-restart`, `ipsec-deleted-under-traffic`, `ipsec-after-planned-restart-systemd`, documented green in `7f672747d3` & `docs/architecture/testing/interop.md`)
- [ ] Scoped verification run by main thread: `./le test unit pkg path ./internal/component/ike/...`, `./le test unit pkg path ./internal/le/build/release/`, `./le go lint run scope "./internal/component/ike/..."`, `./le rfc check` (placed in `Owed commands` at hand-back)
- [x] Closure: append `plan/templates/TEMPLATE-CLOSURE.md`, complete `/ze-review` + `/ze-review-spec` gate, prepare Commit A + Commit B (`remove plan/release/fixes/spec-ipsec-rules-outlive-a-planned-restart.md`)

## Review Gate

### Run 1
| # | Severity | Finding | Location | Status |
|---|----------|---------|----------|--------|
| 1 | NOTE | Initial implementation commits landed under `Spec-work: vpp-runs-from-the-ze-binary`, plus W3 fixes in `50223d8e07` and `ced536a974` and systemd/VPP doc records in `452f544c28`, `ff99eabdd8`, `7f672747d3`; full inline `/ze-review` + `/ze-review-spec` audit completed in closure `## Review Gate` below | See appended `## Review Gate` | Closed (CLEAN) |

---

## Implementation Summary

### What Was Implemented
- **Phase 1 (`6a3ad575c5`, `ike: ze ipsec hold remove takes out the rules of a killed Ze`):**
  - Assigned Ze-managed kernel XFRM policies a dedicated index range (`policy_index_linux.go`, `kernel_rules_linux.go`), leaving OSPFv3 entries untouched and allowing takeover and cleanup to identify Ze's policies and matching SAs.
  - Added an abstract UNIX domain socket namespace sign (`rules_sign_linux.go`) so an active IKE engine claims ownership of kernel IPsec rules without allowing another unprivileged host user to block IPsec (`TestEngineGetsTheSignAfterTheOtherHolder`, `TestCloseEndsTheTriesForTheSign`, `TestLoadGivesTheSignToTheBackend`).
  - Added `sudo ze ipsec hold remove` (`internal/component/ike/cmd/hold_remove.go`) with 5-second namespace watch, 4-second bounded batch removal, refusal naming running Ze/foreign user holder, forwarding default restore (`accept`) only when Ze rules existed, and integration into `internal/le/build/release/scripts/preremove.sh`.
  - Extended `doctor-ipsec-old-rules-kept` to the Linux kernel (`doctor_takeover.go`, `kernel_rules_linux.go`) and added `test/ipsec/ipsec-hold-remove.ci`.
- **Phase 2 (`52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`, `7f672747d3`, `50223d8e07`, `ced536a974`):**
  - Engine exit disposition classification (`engine_end.go`, `register.go`, `apply.go`): `engineEnd` records `OnDrain` (`Restart` vs `Stop`) and `OnBye` (`removed` vs other). `rulesAtEnd` returns `rulesGo` on `removed`, `stop` on Linux (`!StopLeavesRules()`), or never-in-service without `oldRulesFound`; `rulesStay` on `restart`, any unannounced end after `OnAllPluginsReady` (`ze request plugin restart ike` / plugin crash), and `stop` on VPP (`StopLeavesRules()`); and `oldRulesStay` on never-in-service with `oldRulesFound`.
  - `RulesLeaver` backend contract (`leave_rules.go`, `leave_rules_linux.go`, `vpp_leave_rules.go`): `LeaveRules()` keeps policies in the kernel while letting Child SAs delete (so tunnel entries drop without keys outliving restarts) and keeps bound SPD, entries, and SAs on VPP; `LeaveOldRules()` restores pre-existing entries on failed first apply/start and removes newly added entries where no old rule stood (converting VPP PROTECT policies into DISCARD at matching rank and rebinding found WAN interfaces without a zero-bound window).
  - Linux kernel `TunnelTakeover` (`takeover_linux.go`, `engine/takeover.go`, `engine/apply.go`): acquires the sign before listing, cleans orphan old SAs before first apply, installs catch-all/operator/holds (replacing matching selectors atomically) with round-1 bypass removal before holds and round-2/round-3 settlement before peer start, handles missing `CAP_NET_ADMIN` and kernel errors with 10-second retries and `doctor-ipsec-takeover-waits`, and leaves the forwarding default untouched until an announced stop when old rules were found.
  - Added `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci`, strongSwan interop scenarios (`planned-restart-no-cleartext-leak`, `planned-restart-unmatched-discard-no-cleartext-leak`), VPP memory-lab checks (`ipsec-plugin-restart`, `ipsec-deleted-under-traffic`), and QEMU systemd guest checks (`ipsec-after-planned-restart-systemd`, `ipsec-after-ze-killed-systemd`).

### Bugs Found/Fixed
- **VPP interface unbind order (`ff99eabdd8`):** When releasing an SPD on VPP, taking entries out while the interface stayed bound caused VPP to drop non-matching outbound traffic during teardown; `leavePolicyInterface` in `apply.go` now detaches the SPD from its interface before deleting SPD entries (`TestReleaseTakesTheSPDOffItsInterfaceFirst`).
- **Pre-takeover sign order (`rules_sign_linux.go`, `takeover_linux.go`):** Acquiring the namespace sign before listing existing kernel rules prevents a starting Ze from racing against a concurrently exiting/restarting engine (`TestTakeoverTakesTheSignBeforeItLists`).
- **VPP catch-all bind, reload `desiredFinals`, and rollback window (`50223d8e07`, `ced536a974`):** Fixed `apply.go`, `vpp_policy.go`, `vpp_restored.go`, `vpp_takeover.go`, and `vpp_leave_rules.go` so VPP catch-all entries install cleanly before bind, `desiredFinals` survives reload rollback, and `LeaveOldRules` rebinds found WAN interfaces without a zero-bound drop window (`TestVPPLeaveOldRulesRebindsFoundInterfacesWithoutZeroBoundWindow`), with RFC 4301 audits (`RFC4301-5-1`, `RFC4301-5.2-1`, `RFC4301-5.2-9`) re-judged on 2027-01-02 (`0da6bde815`).

### Documentation Updates
- Architecture docs updated against code:
  - `docs/architecture/ike/ipsec-7-ikev2-engine.md` (`52c6aa1bd7`, `00f05d4b99`, `ff99eabdd8` -- table of moments, `ze request plugin restart ike`, settlement, `leavePolicyInterface`)
  - `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` (`6a3ad575c5`, `52c6aa1bd7`, plus closure Commit A update to `## SPD dispositions` covering `rulesGo`, `rulesStay`, `oldRulesStay`, `rulesAtEnd`, `leaveRules`, `leaveSPD`, `takeOldRulesOut`, `LeaveOldRules`, `shutdown`, `releaseSPD`, `leavePolicyInterface`, with source/test anchors)
  - `docs/architecture/doctor-and-health-checks.md` (`6a3ad575c5`, `52c6aa1bd7`)
  - `docs/architecture/testing/interop.md` (`52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`, `7f672747d3`)
  - `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md` (closure Commit A reconciles stale C-1 lines against `plan/records/ruling-ipsec-drops-rather-than-leaks.md` and `spec-ipsec-rules-outlive-a-planned-restart`)
- `./le doc check` results (ran before closure final step and re-verified after): `./le doc check links` exit 0 (`1106 citation pair(s) baselined, 931 stale baseline entry(s)`), `./le doc check retired-commands` exit 0 (`0 tracked line(s) name a retired name; 0 cited le command(s) le does not hold`), `./le doc check retired-selector-values` exit 0 (`0 tracked occurrence(s)`). `./le doc check all` (slow aggregate) placed in main thread's `Owed commands`.
- Public pages (`### Public Pages`):
  - `features/ikev2-engine.md`: updated by `52c6aa1bd7` and `00f05d4b99` (`Docs: docs/guide/ipsec.md`, restart paragraph and `Doc review` entry present)
  - `docs/guide/ipsec.md`: updated by `6a3ad575c5` and `52c6aa1bd7` (section on restarts, stops, `sudo ze ipsec hold remove`, fallback `ip xfrm` commands)
  - `docs/guide/vpp.md`: updated by `52c6aa1bd7` (stop of VPP systemd unit beside Ze)
  - `docs/guide/command-reference.md`: updated by `6a3ad575c5` and `52c6aa1bd7` (`ze ipsec hold remove` entry)
  - `website/changes/fragments/ipsec-rules-outlive-a-planned-restart.md`: created in closure Commit A; names `pages: none: docs/guide/ipsec.md was updated by commits 6a3ad575c5 and 52c6aa1bd7 ...` because implementation commits carried `Spec-work: vpp-runs-from-the-ze-binary`
  - `website/use-cases/site-to-site-vpn/index.md` & `website/labs/ipsec-interop/index.html`: `rg -n "ipsec-8-ikev2-child-xfrm|spec-ipsec-rules-outlive-ze-in-vpp" website/` returns exit 1 (0 matches), `rg -n restart website/use-cases/site-to-site-vpn/index.md` returns 0 matches (`none`)
  - `docs/comparison.md` & `website/compare/`: `grep -in ipsec` finds no comparison row covering IPsec rule retention across restarts (`none`)
- Wiki pages left behind until next wiki sync: `../wiki/ipsec.md`, `../wiki/vpp.md` (verified via `./le doc pages list commit 6a3ad575c5` & `52c6aa1bd7` owed in main thread outside sandbox).

### Deviations from Plan
- **Commit `Spec-work` lineage:** Implementation commits (`6a3ad575c5`, `52c6aa1bd7`, `00f05d4b99`, `452f544c28`, `ff99eabdd8`, `7f672747d3`) were landed under `Spec-work: vpp-runs-from-the-ze-binary` rather than `ipsec-rules-outlive-a-planned-restart`. Closure Commit A includes the `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` `## SPD dispositions` update (satisfying the spec's `departs` row), the `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md` update, and the news fragment acknowledging the prior doc commits.
- **VPP systemd guest scenario:** `452f544c28` added standalone systemd guest tests `ipsec-after-planned-restart-systemd` and `ipsec-after-ze-killed-systemd` in `internal/le/test/qemu/vppunitipsec.go` alongside the VPP memory deployment checks `ipsec-plugin-restart` and `ipsec-deleted-under-traffic`, giving direct systemd restart proof for AC-5 in addition to `ze request plugin restart ike`.

## Mistake Log

| Kind | What happened | What was true instead | How discovered | Action |
|------|---------------|----------------------|----------------|--------|
| approach | `ipsec-8-ikev2-child-xfrm.md` `"SPD dispositions"` still described only two outcomes (`All goes` and `The rules stay`), omitting `oldRulesStay` / `LeaveOldRules` and `leavePolicyInterface` | `rulesAtEnd` implements three outcomes (`rulesGo`, `rulesStay`, `oldRulesStay`), and `ff99eabdd8` added `leavePolicyInterface` before deleting VPP SPD entries | Reading `engine_end.go`, `apply.go`, and `ipsec-8-ikev2-child-xfrm.md` during `/ze-close` audit | Updated `## SPD dispositions` in Commit A with exact symbols and anchors |
| approach | `spec-ipsec-rules-outlive-ze-in-vpp.md` still stated C-1 (`ze request restart` with systemd keeps VPP rules) was Open and `ze` took them out | `plan/records/ruling-ipsec-drops-rather-than-leaks.md` resolved C-1 as `(a)` and `spec-ipsec-rules-outlive-a-planned-restart` implemented and tested it (`ipsec-after-planned-restart-systemd`) | Closure cross-spec audit | Updated `spec-ipsec-rules-outlive-ze-in-vpp.md` in Commit A referencing ruling and bare stem |

## Implementation Audit

### Requirements from Task
| Requirement | Status | Location | Notes |
|-------------|--------|----------|-------|
| Ze policy index range & OSPFv3 preservation | Done | `internal/component/ike/dataplane/policy_index_linux.go`, `kernel_rules_linux.go` | Dedicated index range `zePolicyIndexMin`..`zePolicyIndexMax`; OSPFv3 entries stay untouched |
| Namespace ownership sign (`rules_sign_linux.go`) | Done | `internal/component/ike/dataplane/rules_sign_linux.go` | Abstract UNIX domain socket per netns; root/Ze user blocks takeover; non-root third-party user logged & retried |
| `sudo ze ipsec hold remove` CLI & preremove hook | Done | `internal/component/ike/cmd/hold_remove.go`, `internal/le/build/release/scripts/preremove.sh` | 5 s watch, 4 s deletion cap, forwarding default `accept` restore, called in `preremove.sh` |
| `doctor-ipsec-old-rules-kept` on Linux kernel | Done | `internal/component/ike/dataplane/kernel_rules_linux.go`, `engine/doctor_takeover.go` | Reports orphaned Ze XFRM rules and missing `CAP_NET_ADMIN` |
| `engineEnd` drain & `bye` disposition routing | Done | `internal/component/ike/engine/engine_end.go`, `register.go`, `apply.go` | Handles `DrainKindRestart`, `DrainKindStop`, `byeRemoved`, and `!pluginsReady` (`rulesGo`/`rulesStay`/`oldRulesStay`) |
| `RulesLeaver` (`LeaveRules`, `LeaveOldRules`, `StopLeavesRules`) | Done | `internal/component/ike/dataplane/leave_rules.go`, `leave_rules_linux.go`, `vpp_leave_rules.go` | Linux keeps policies and deletes SAs on `LeaveRules`; VPP keeps bound SPD+SAs and converts PROTECT->DISCARD on `LeaveOldRules` |
| Linux kernel `TunnelTakeover` & 3-round settlement | Done | `internal/component/ike/dataplane/takeover_linux.go`, `takeover_in_use_linux_test.go`, `engine/takeover.go`, `engine/apply.go` | Sign-first listing, old SA cleanup, round 1 bypass removal before holds, round 2/3 settlement before peer start, 10 s retries |

### Acceptance Criteria
| AC ID | Status | Demonstrated By | Notes |
|-------|--------|-----------------|-------|
| AC-1 | Done | `TestHoldRemoveTakesZesOwnAlone`, `TestHoldRemoveTakesAPolicyWrittenOverOneOfZe`, `TestRemovalAndTheForwardingDefault`, `TestRemovalStopsAtItsLimit`, `TestHoldRemoveAnswersWhatWent`, `TestHoldRemoveSaysThatItWaits`, `TestPackageRemovalTakesTheIPsecRulesOut`, `test/ipsec/ipsec-hold-remove.ci` | Removes Ze XFRM policies & referenced SAs, leaves OSPFv3/others, stops at 4 s, wired into `preremove.sh` |
| AC-2 | Done | `TestHoldRemoveRefusesBesideTheEngine`, `TestHoldRemoveRefusesWhenTheEngineTakesTheSignMeanwhile`, `TestHoldRemoveSaysWhyItRefuses`, `TestEngineGetsTheSignAfterTheOtherHolder`, `TestCloseEndsTheTriesForTheSign`, `TestEngineWaitsForTheRemoval`, `TestLoadGivesTheSignToTheBackend`, `TestBackendSwitchWaitsBeforeTheOldRulesGo`, `TestTakeoverWaitsBesideARunningZe`, `TestTakeoverDoesNotWaitForItself`, `TestTakeoverTakesTheSignBeforeItLists`, `TestTakeoverBesideARunningEngineInTheKernel`, `test/ipsec/ipsec-hold-remove.ci` | Cross-netns isolation, user/process reporting, sign-before-list race fix |
| AC-3 | Done | `TestDoctorReportsKernelRulesThatNobodyUses`, `test/ipsec/ipsec-hold-remove.ci` | `doctor-ipsec-old-rules-kept` with/without sign and unprivileged error message |
| AC-4 | Done | `TestHowTheEngineEnds`, `TestLinuxTakeover`, `TestLinuxTakeoverKnowsEachSelector`, `TestUnannouncedEndIsAWarning`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `planned-restart-no-cleartext-leak`, `planned-restart-unmatched-discard-no-cleartext-leak` | Tunnel traffic drops rather than leaks under both `unmatched bypass` and `unmatched discard`; no SAs outlive restart on Linux; 0 clear packets in strongSwan WAN capture |
| AC-5 | Done | `TestHowTheEngineEnds`, `TestVPPRulesStayAfterLeaveRules`, `TestVPPRulesStayAtAStop`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci`, `ipsec-plugin-restart`, `ipsec-after-planned-restart-systemd` | VPP keeps SPD bound & carries/drops across `ze request restart` (Debian 13 systemd guest green; `rulesGo` negative failed with 5.283 s pause and 1 clear packet) and `ze request plugin restart ike` |
| AC-6 | Done | `TestSettlementRemovesWhatPassesFirst`, `TestRoundOneComesBeforeTheHolds`, `TestSettlementWaitsForARefusedEntry`, `TestLinuxTakeoverWithAChangedFile` | Removes deleted bypass (round 1 before holds), deleted peer (round 2), deleted discard/hold (round 3) in strict order before peers start |
| AC-7 | Done | `TestKernelTakeoverWaitsForTheLists`, `TestOldBypassThatStaysHoldsTheOldTunnelsBack`, `TestOldSAsGoBeforeTheFirstRule`, `TestOldEntryStaysUntilItsSuccessorIsIn`, `TestLinuxTakeoverWaits`, `TestDeletionGoesThroughWhileTheTakeoverWaits`, `TestInterfaceEntriesWaitWithTheTakeover` | Handles missing `CAP_NET_ADMIN` / list refusal / delete refusal with 10 s retry while allowing `vpn ipsec` deletion |
| AC-8 | Done | `TestHowTheEngineEnds`, `TestKernelBackendLeavesNoRuleAtAStop`, `TestStopSaysWhichOldRulesAreLeft`, `TestReleaseTakesTheSPDOffItsInterfaceFirst`, `TestLinuxTakeover`, `TestForwardingDefaultAfterATakeover`, `TestStopTakesOutWhatCouldNotBeReadBefore`, `TestKernelRulesGoAtAStop`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `ipsec-deleted-under-traffic` | Linux announced stop & `vpn ipsec` delete on both dataplanes leave zero Ze IPsec rules (`releaseSPD`, `leavePolicyInterface`, `takeOldRulesOut`); real VPP `ipsec-deleted-under-traffic` green at `b552b7dddb` (`7f672747d3`) |
| AC-9 | Done | `TestHowTheEngineEnds`, `TestVPPRulesStayAtAStop` (`StopLeavesRules() == true`), `vpp_leave_rules.go` | Announced stop on VPP leaves SPD/entries/SAs in place because VPP ends with Ze |
| AC-10 | Done | `TestHowTheEngineEnds` (`engine_end_test.go`), `engine.go`/`apply.go`, `TestEndWhileTheTakeoverWaitsClaimsNoRules`, `TestKernelRulesStayAfterLeaveRules`, `TestVPPNeverInServiceGivesBackWhatItFound`, `TestNothingStaysWithoutOldRules`, `TestVPPNothingStaysWithoutAnOldSPD`, `TestRefusedFirstCommitBesideOldRules` | Verified at Go unit/engine level (`!pluginsReady` -> `rulesGo` without `oldRulesFound`, `oldRulesStay` / `LeaveOldRules` when `oldRulesFound`); no separate full-daemon `.ci` wrapper for failed multi-plugin commit |

### Tests from TDD Plan
| Test | Status | Location | Notes |
|------|--------|----------|-------|
| `TestPolicyIndexSurvivesInTheKernel`, `TestHoldRemoveTakesZesOwnAlone`, `TestHoldRemoveTakesAPolicyWrittenOverOneOfZe`, `TestEngineWaitsForTheRemoval` | Done | `internal/component/ike/dataplane/` (`policy_index_integration_linux_test.go`, `kernel_rules_integration_linux_test.go`) | Re-run in main thread `Owed commands` |
| `TestRemovalAndTheForwardingDefault`, `TestRemovalStopsAtItsLimit`, `TestEngineGetsTheSignAfterTheOtherHolder`, `TestCloseEndsTheTriesForTheSign`, `TestDoctorReportsKernelRulesThatNobodyUses` | Done | `internal/component/ike/dataplane/kernel_rules_linux_test.go` | Re-run in main thread `Owed commands` |
| `TestHoldRemoveAnswersWhatWent`, `TestHoldRemoveSaysThatItWaits`, `TestHoldRemoveSaysWhyItRefuses`, `TestHoldRemoveRefusesBesideTheEngine`, `TestHoldRemoveRefusesWhenTheEngineTakesTheSignMeanwhile` | Done | `internal/component/ike/cmd/` (`hold_remove_test.go`, `hold_remove_integration_linux_test.go`) | Re-run in main thread `Owed commands` |
| `TestPackageRemovalTakesTheIPsecRulesOut` | Done | `internal/le/build/release/scripts_test.go` | Re-run in main thread `Owed commands` |
| `TestLoadGivesTheSignToTheBackend`, `TestBackendSwitchWaitsBeforeTheOldRulesGo`, `TestHowTheEngineEnds`, `TestKernelBackendLeavesNoRuleAtAStop`, `TestStopSaysWhichOldRulesAreLeft`, `TestUnannouncedEndIsAWarning`, `TestReleaseTakesTheSPDOffItsInterfaceFirst`, `TestEndWhileTheTakeoverWaitsClaimsNoRules`, `TestThePluginHearsHowItEnds` | Done | `internal/component/ike/engine/` (`rules_sign_test.go`, `engine_end_test.go`) | Re-run in main thread `Owed commands` |
| `TestLinuxTakeoverWaits`, `TestInterfaceEntriesWaitWithTheTakeover`, `TestDeletionGoesThroughWhileTheTakeoverWaits`, `TestRefusedFirstCommitBesideOldRules`, `TestRestoredBackendThatWaitsIsTriedAgain`, `TestRoundOneComesBeforeTheHolds`, `TestSettlementWaitsForARefusedEntry` | Done | `internal/component/ike/engine/takeover_kernel_test.go` | Re-run in main thread `Owed commands` |
| `TestSettlementRemovesWhatPassesFirst`, `TestKernelTakeoverWaitsForTheLists`, `TestOldBypassThatStaysHoldsTheOldTunnelsBack`, `TestOldSAsGoBeforeTheFirstRule`, `TestOldEntryStaysUntilItsSuccessorIsIn`, `TestForwardingDefaultAfterATakeover`, `TestTakeoverWaitsBesideARunningZe`, `TestTakeoverDoesNotWaitForItself`, `TestTakeoverTakesTheSignBeforeItLists`, `TestNothingStaysWithoutOldRules`, `TestStopTakesOutWhatCouldNotBeReadBefore`, `TestKernelRulesStayAfterLeaveRules`, `TestKernelSAGoesAfterLeaveRules`, `TestKernelRulesGoAtAStop`, `TestVPPRulesStayAfterLeaveRules`, `TestVPPNeverInServiceGivesBackWhatItFound`, `TestVPPNothingStaysWithoutAnOldSPD`, `TestVPPRulesStayAtAStop`, `TestVPPLeaveOldRulesRebindsFoundInterfacesWithoutZeroBoundWindow` | Done | `internal/component/ike/dataplane/` (`takeover_linux_test.go`, `takeover_in_use_linux_test.go`, `leave_rules_linux_test.go`, `vpp_leave_rules_test.go`) | Re-run in main thread `Owed commands` |
| `TestLinuxTakeover`, `TestLinuxTakeoverKnowsEachSelector`, `TestRefusedFirstCommitGivesTheKernelItsOldRulesBack`, `TestLinuxTakeoverWithAChangedFile`, `TestTakeoverBesideARunningEngineInTheKernel` | Done | `internal/component/ike/dataplane/takeover_integration_linux_test.go` | Integration (kernel XFRM), re-run in main thread `Owed commands` |
| `ipsec-hold-remove.ci`, `ipsec-restart-keeps-the-rules.ci`, `vpp-ipsec-restart-keeps-the-rules.ci`, `planned-restart-no-cleartext-leak`, `planned-restart-unmatched-discard-no-cleartext-leak`, `ipsec-plugin-restart`, `ipsec-deleted-under-traffic`, `ipsec-after-planned-restart-systemd` | Done | `test/ipsec/`, `test/vpp/`, `test/interop-ipsec/scenarios/`, `internal/le/test/deployment/`, `internal/le/test/qemu/` | Note: three host/kernel-skipped tests (`TestESPFormTUNSharedSysctlRule`, `TestXfrmTransformsHaveRequiredKernelSymbol`, `TestEd448RefusedWithoutIdentity`) skip solely for missing host/kernel files and carry zero ACs of this spec |

### Files from Plan
| File | Status | Notes |
|------|--------|-------|
| `internal/component/ike/dataplane/policy_index_linux.go`, `kernel_rules_linux.go`, `rules_sign_linux.go`, `leave_rules.go`, `leave_rules_linux.go`, `vpp_leave_rules.go`, `takeover_linux.go` | Done | Implemented and landed |
| `internal/component/ike/engine/engine_end.go`, `apply.go`, `register.go`, `takeover.go`, `doctor_takeover.go` | Done | Implemented and landed |
| `internal/component/ike/cmd/hold_remove.go` | Done | Implemented and landed |
| `internal/le/build/release/scripts/preremove.sh` | Done | Implemented and landed |
| `test/ipsec/ipsec-hold-remove.ci`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` | Done | Implemented and landed |
| `test/interop-ipsec/scenarios/planned-restart-{no-cleartext-leak,unmatched-discard-no-cleartext-leak}/`, `internal/le/interoplab/ipsec/plannedrestart.go`, `internal/le/test/deployment/vppevidence{pluginrestart,ipsecdelete}.go`, `internal/le/test/qemu/vppunitipsec.go` | Done | Implemented and landed |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md`, `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md`, `website/changes/fragments/ipsec-rules-outlive-a-planned-restart.md` | Done | Updated/created in closure Commit A |

### Audit Summary
- **Total items:** 7 task requirements, 10 ACs, 3 assumptions, 3 `.ci` tests, 5 interop/deployment checks, 50+ Go unit/integration test functions, 3 closure documentation edits
- **Done:** All items implemented and verified against source/test files; scoped post-edit Go suite + lint + `rfc check` scheduled in main thread `Owed commands`
- **Partial:** None
- **Skipped:** None (3 unrelated host/kernel-conditional tests in `ike` skip outside matching kernel files and carry zero ACs here)
- **Changed:** Recorded in Deviations (`Spec-work` lineage on earlier commits; addition of standalone Debian 13 systemd guest checks in `vppunitipsec.go`)

## Goal Validation (BLOCKING)

| Goal (from Task) | Evidence Type | Concrete Evidence |
|------------------|---------------|-------------------|
| Planned restart of Ze (`ze request restart`) or `ike` plugin (`ze request plugin restart ike`) drops or carries tunnel traffic with zero cleartext leak on Linux XFRM | Interop WAN packet capture + negative control | `planned-restart-no-cleartext-leak` & `planned-restart-unmatched-discard-no-cleartext-leak` (`internal/le/interoplab/ipsec/plannedrestart.go`), strongSwan WAN capture green on 2027-01-02 (`docs/architecture/testing/interop.md`); negative control kills Ze + runs `ze ipsec hold remove` and counts cleartext packets within 10 s (67 clear packets before phase 2) |
| Planned restart of Ze or `ike` plugin beside VPP keeps SPD bound and leaks nothing | VPP memory deployment lab + Debian 13 systemd QEMU guest + negative control | `ipsec-plugin-restart` (`internal/le/test/deployment/vppevidencepluginrestart.go`) green on real VPP 2027-01-02; `ipsec-after-planned-restart-systemd` (`internal/le/test/qemu/vppunitipsec.go`) green on Debian 13 systemd guest (`7f672747d3`, `rulesGo` negative failed with 5.283 s pause and 1 clear packet at +6.381 s); `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` |
| Announced stop on Linux & deleting `vpn ipsec` on both dataplanes leave zero Ze IPsec rules | Functional test + VPP deployment check + unit suite | `test/ipsec/ipsec-restart-keeps-the-rules.ci` (`ip xfrm policy` empty after `ze request shutdown`); `ipsec-deleted-under-traffic` (`internal/le/test/deployment/vppevidenceipsecdelete.go`) green on real VPP at `b552b7dddb` (`7f672747d3`); `TestHowTheEngineEnds` |
| Killed Ze's leftover kernel rules are reported by `ze doctor` and removed by `sudo ze ipsec hold remove` without touching third-party/OSPFv3 policies | Functional test + integration unit tests + release script test | `test/ipsec/ipsec-hold-remove.ci` (`doctor-ipsec-old-rules-kept` -> `ze ipsec hold remove` exit 1 beside daemon, exit 0 without daemon); `TestHoldRemoveTakesZesOwnAlone`, `TestPackageRemovalTakesTheIPsecRulesOut` |

## Work Not Done

| What was not done | Why | The spec that now owns it |
|-------------------|-----|---------------------------|
| None (in-scope items complete; known out-of-scope follow-ups documented in Known Limitations belong to existing sibling specs) | `systemctl restart ze` announced stop on Linux, route-based/unnamed/VPP bypass holds, boot holds/`ze uninstall`, and multi-plugin refused-commit recovery were intentionally scoped to sibling specs in the split | `plan/release/fixes/spec-ipsec-stop-and-route-based-tunnels.md`, `plan/release/fixes/spec-ipsec-tunnel-traffic-never-in-clear.md`, `plan/release/fixes/spec-ipsec-refused-commits-keep-the-rules.md`, `plan/release/fixes/spec-ipsec-holds-at-a-boot.md` |

## Review Gate

| Field | Value |
|-------|-------|
| Artifact | `tmp/review/ipsec-rules-outlive-a-planned-restart-b6ae2f88-3521-4144-ba44-8d18941aad2f.md` |
| `./le spec review check` | `review_gate: OK (15 code files, clean, hashes match tmp/review/ipsec-rules-outlive-a-planned-restart-b6ae2f88-3521-4144-ba44-8d18941aad2f.md)` |
| Rounds | 1 |
| Reviewer lenses used | Inline `/ze-review` (Go logic, concurrency/applyMu, XFRM/VPP rollback, style/diff) + `/ze-review-spec` (AC-1..AC-10, A-1..A-3, TDD tests, `.ci` wiring, RFC 4301 audits, docs) |

### Findings fixed
| # | Severity | Finding | Location | Fixed by |
|---|----------|---------|----------|----------|
| review-1 | ISSUE | `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` `"SPD dispositions"` omitted the third engine-exit branch (`oldRulesStay` / `LeaveOldRules`) and `leavePolicyInterface` order on VPP | `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md` | Updated `"SPD dispositions"` in closure Commit A with exact symbols and anchors |
| review-2 | ISSUE | `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md` still marked C-1 Open (`ze request restart` with systemd clears VPP IPsec rules) | `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md` | Reconciled all C-1 occurrences in closure Commit A against `plan/records/ruling-ipsec-drops-rather-than-leaks.md` and bare stem `spec-ipsec-rules-outlive-a-planned-restart` |
| review-3 | ISSUE | Prior review round fixes landed (`50223d8e07`, `ced536a974`) and RFC 4301 audits (`RFC4301-5-1`, `RFC4301-5.2-1`, `RFC4301-5.2-9`) were re-judged (`0da6bde815`), leaving final closure news fragment and stale spec status rows | `website/changes/fragments/ipsec-rules-outlive-a-planned-restart.md`, `plan/release/fixes/spec-ipsec-rules-outlive-a-planned-restart.md` | Created news fragment and updated all stale Phase/A-2/A-3/TDD/Functional/Interop rows in Commit A |

## Pre-Commit Verification

### Files Exist (ls)
| File | Exists | Evidence |
|------|--------|----------|
| `internal/component/ike/engine/engine_end.go`, `engine_end_test.go`, `dataplane/{leave_rules.go,leave_rules_linux.go,vpp_leave_rules.go,takeover_linux.go,kernel_rules_linux.go,rules_sign_linux.go,policy_index_linux.go}`, `cmd/hold_remove.go`, `preremove.sh` | Yes | `ls -l` verified present on 2027-01-02 (sizes 2262 to 14533 bytes) |
| `test/ipsec/ipsec-hold-remove.ci`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` | Yes | `ls -l`: 3367, 4654, and 1292 bytes |
| `docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md`, `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md`, `website/changes/fragments/ipsec-rules-outlive-a-planned-restart.md` | Yes | `ls -l`: 368444, 132113, and 3913 bytes |

### AC Verified (grep/test)
| AC ID | Claim | Fresh Evidence |
|-------|-------|----------------|
| AC-1, AC-2, AC-3 | `ze ipsec hold remove`, sign isolation, `preremove.sh`, and `doctor-ipsec-old-rules-kept` | `rg` matches `internal/le/build/release/scripts/preremove.sh` (`"$ZE_BIN" ipsec hold remove || true`), `internal/component/ike/cmd/hold_remove.go`, `hold_remove_test.go` (`VALIDATES: spec-ipsec-rules-outlive-a-planned-restart AC-1, AC-2`), `test/ipsec/ipsec-hold-remove.ci` |
| AC-4, AC-5 | Planned restart / plugin restart drops or carries on without cleartext leak on Linux and VPP | `rg` matches `internal/le/interoplab/ipsec/checkers.go` (`planned-restart-no-cleartext-leak`), `internal/le/test/deployment/vppevidencepluginrestart.go` (`ipsec-plugin-restart`), `internal/le/test/qemu/vppunitipsec.go` (`ipsec-after-planned-restart-systemd`), `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci`, `docs/architecture/testing/interop.md` (`5.283 s pause` and `1 clear packet` on `rulesGo` negative) |
| AC-6, AC-7, AC-8, AC-9, AC-10 | Settlement order, takeover retries, announced stop / `vpn ipsec` deletion, VPP stop retention, and never-in-service rollback | Verified functions `rulesAtEnd`, `leaveRules`, `leaveSPD`, `takeOldRulesOut` (`engine_end.go`), `shutdown`, `leavePolicyInterface`, `releaseSPD` (`apply.go`), `LeaveRules`, `LeaveOldRules`, `StopLeavesRules` (`leave_rules_linux.go`, `vpp_leave_rules.go`), and `ipsec-deleted-under-traffic` (`vppevidenceipsecdelete.go`, `7f672747d3`); Go unit suite + lint + `rfc check` scheduled in main thread `Owed commands` |

### Wiring Verified (end-to-end)
| Entry Point | .ci File | Verified |
|-------------|----------|----------|
| `sudo ze ipsec hold remove` without a daemon + `ze doctor` | `test/ipsec/ipsec-hold-remove.ci` | Verified file asserts `ze ipsec hold remove` exit 1 beside daemon, `sudo ze ipsec hold remove` doctor hint, and exit 0 after daemon stop leaving rules |
| `ze request plugin restart ike` & `ze request restart` + `ze request shutdown` (Linux) | `test/ipsec/ipsec-restart-keeps-the-rules.ci` | Verified file exercises `ze request plugin restart ike`, policies in between, `ze request shutdown`, and `ze ipsec hold remove` exit 0 |
| `ze request plugin restart ike` beside VPP SPD | `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci` | Verified file runs `le test fixture vpp/vpp-ipsec-restart-keeps-the-rules` (`vpp_ipsec_restart_fixture.go`: `request plugin restart ike`, takeover log line, same VPP instance, clean `ze doctor`) |

### Assumptions Resolved
| ID | Final Status | Evidence |
|----|--------------|----------|
| A-1 | confirmed | `TestPolicyIndexSurvivesInTheKernel` passed on Ze's kernel 7.4 (2027-01-02); index range & netlink preservation live in `policy_index_linux.go` |
| A-2 | confirmed | Pre-phase-2 negative runs counted 67 clear packets on Linux and 2 on VPP (`planned-restart-no-cleartext-leak`); post-phase-2 `rulesGo` negative failed with 5.283 s pause and 1 clear packet at +6.381 s (`7f672747d3`) |
| A-3 | confirmed | `TestHowTheEngineEnds`, `TestThePluginHearsHowItEnds`, `test/ipsec/ipsec-restart-keeps-the-rules.ci`, `test/vpp/vpp-ipsec-restart-keeps-the-rules.ci`, `planned-restart-no-cleartext-leak`, and `ipsec-plugin-restart` confirm drain reaches `ike` on daemon restart/stop and plugin restart/kill closes without drain or `bye` |

### Documentation Verified
| Documentation claim or category | Source evidence | Verified |
|---------------------------------|-----------------|----------|
| Architecture: `ipsec-8-ikev2-child-xfrm.md` (`## SPD dispositions`), `ipsec-7-ikev2-engine.md`, `doctor-and-health-checks.md`, `interop.md` | Directly verified `rulesAtEnd`, `leaveRules`, `leaveSPD`, `takeOldRulesOut` (`engine_end.go`), `shutdown`, `releaseSPD`, `leavePolicyInterface` (`apply.go`), `LeaveRules`/`LeaveOldRules` (`leave_rules_linux.go`, `vpp_leave_rules.go`), and `ipsec-deleted-under-traffic`/`ipsec-after-planned-restart-systemd` in `interop.md` | Yes |
| Public user guides (`docs/guide/ipsec.md`, `docs/guide/vpp.md`, `docs/guide/command-reference.md`) & `features/ikev2-engine.md` | `rg` + `git show --stat` confirm `6a3ad575c5` and `52c6aa1bd7` updated all four; `features/ikev2-engine.md` lists `.ci`, interop scenarios, `Docs: docs/guide/ipsec.md`, and 2027-01-02 `Doc review`; news fragment covers prior doc updates | Yes |
| Sibling spec `plan/release/fixes/spec-ipsec-rules-outlive-ze-in-vpp.md` & website exclusions | Updated all 7 C-1 lines in `spec-ipsec-rules-outlive-ze-in-vpp.md` using bare stem `spec-ipsec-rules-outlive-a-planned-restart`; `rg` under `website/` shows 0 links to edited docs | Yes |
