---
spec: ipsec-rules-outlive-a-planned-restart
topic: IPsec
feature: ikev2-engine
pages: none: docs/guide/ipsec.md was updated by commits 6a3ad575c5 and 52c6aa1bd7 (with docs/guide/vpp.md and docs/guide/command-reference.md updated by 6a3ad575c5 and 52c6aa1bd7)
compare: none: grep -in ipsec across docs/comparison.md and website/compare/ found no row covering IPsec rule retention across restarts
---

## Before

When Ze shut down during a planned restart (`ze request restart`), a restart of the IKE plugin (`ze request plugin restart ike`), or an unexpected plugin exit, the IPsec engine deleted every Security Policy Database (SPD) entry and Security Association (SA) on the Linux kernel and on a standalone VPP instance running in its own systemd unit. Until the restarted engine finished bringing its policies back up, traffic destined for a configured tunnel left in the clear. After an unclean termination on Linux (`SIGKILL`), leftover XFRM rules stayed behind with no Ze-specific command to identify or clear only Ze's rules and no `ze doctor` check reporting them when no IPsec engine was active.

## After

Planned and unannounced IPsec engine exits now keep traffic for configured tunnels out of the clear on both the Linux kernel and VPP:

- **Planned and plugin restarts keep the rules:** Across `ze request restart`, host reboot, `ze request plugin restart ike`, or a plugin failure, the IPsec rules remain in place until the next engine takes them over. On Linux, Child SAs are deleted so tunnel entries drop traffic rather than letting keys outlive the restart, and the replacement engine adopts pre-existing Ze policies identified by Ze's policy index range, deletes stale rules in safe order before starting peers, and restores an `accept` forwarding default only on an announced stop. On VPP running in its own unit, the bound SPD, entries, and SAs stay in place so VPP continues forwarding or dropping without a gap.
- **Announced stops and deletions still clear:** Deleting `vpn ipsec` clears Ze's IPsec rules and SAs on both dataplanes. An announced stop (`ze request shutdown`, `SIGTERM`, `systemctl stop ze`, `systemctl restart ze`) clears Ze's IPsec rules and SAs on Linux, while on VPP the rules stay because VPP stops with Ze.
- **Failed startup or refused first commit restores prior state:** If the engine ends before coming into service, it removes everything it added when no prior rules were present, or restores the pre-existing rules when prior rules existed.
- **New cleanup command and health checks:** `sudo ze ipsec hold remove` clears Ze's leftover kernel IPsec rules and SAs when no Ze IPsec engine holds the namespace sign (leaving third-party and OSPFv3 entries intact) and runs automatically on package removal. `ze doctor` reports orphaned kernel rules (`doctor-ipsec-old-rules-kept`), active takeover waits (`doctor-ipsec-takeover-waits`), and incomplete rollback (`doctor-ipsec-spd-undo-incomplete`).

## Corrects

Fixed cleartext leakage of configured policy-based IPsec tunnel traffic across `ze request restart` and `ze request plugin restart ike` on Linux XFRM and standalone VPP, and prevented stale kernel rules left by a killed daemon from lingering undetected without a safe Ze-scoped removal command.

## Exposure

Applies whenever IPsec (`vpn ipsec`) is configured with policy-based tunnels and Ze undergoes `ze request restart`, `ze request plugin restart ike`, or an unexpected engine exit on Linux or beside VPP in its own systemd unit. Under `unmatched discard`, tunnel traffic is dropped during the restart window until tunnels re-establish; under `unmatched bypass`, traffic matched by a policy-based tunnel is dropped while unmatched traffic follows the operator's `unmatched` setting. On Linux, `systemctl restart ze` and package upgrades remain announced stops that clear rules until the new engine starts.

## Upstream

none

## Asked by

none
