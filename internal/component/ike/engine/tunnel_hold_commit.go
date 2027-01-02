// Design: docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md -- The holds: what a commit says
// Related: tunnel_hold.go -- trafficOf and tunnelHolds, the traffic these judgements read
// Related: discard_between_tunnels.go -- discardJudge, and a discard that stands between two tunnels
// Related: spd_order.go -- spdOrderRefusals, which runs deliveredDiscardRefusals at every commit door
// Related: register.go -- OnConfigVerifyWithContext, which answers tunnelWarnings, and the ipsec-tunnel-unnamed check
// RFC: standards/rfc/short/rfc4301.md -- Section 4.4.1, the order of the SPD entries

package engine

import (
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/component/config"
	"github.com/ze-software/ze/internal/component/ike/dataplane"
	"github.com/ze-software/ze/internal/component/ike/ipsec"
	"github.com/ze-software/ze/internal/component/plugin/registry"
	"github.com/ze-software/ze/internal/core/opererr"
	"github.com/ze-software/ze/pkg/plugin/rpc"
)

// The codes of the warnings of an accepted commit. The unnamed tunnel has the code of its
// doctor check (codeDoctorIPsecTunnelUnnamed).
const (
	warnCodeDiscardDelivered = "ipsec-discard-drops-delivered"
	warnCodePeerCoversLocal  = "ipsec-peer-covers-local-network"

	defaultSelectorNumber  = "1"
	defaultLANBypassName   = "lan-stays-here"
	peerSubjectPrefix      = "vpn ipsec site-to-site peer "
	policySetPrefix        = "set vpn ipsec policy "
	placeholderRouterNets  = "<the networks behind this router>"
	placeholderRouterAlone = "<the networks behind this router alone>"
	placeholderYourLAN     = "<your LAN>"
	wildcardIPv4Text       = "0.0.0.0/0"
	wildcardIPv6Text       = "::/0"
)

// namedPeer is one policy-based peer with what the configuration sends through its tunnel.
type namedPeer struct {
	name    string
	peer    ipsec.SiteToSitePeer
	traffic []peerTraffic
	// brought and carried have what the tunnel brings and what goes into it, one of each for
	// each of traffic.
	brought, carried []dataplane.SPParams
}

func (p *namedPeer) rank() int { return int(p.peer.PolicyPriority) }

// unnamed reports whether a selector of the peer does not tell which hosts are behind its
// tunnel.
func (p *namedPeer) unnamed() bool {
	return slices.ContainsFunc(p.traffic, func(t peerTraffic) bool { return !t.named })
}

// policyBasedPeers answers the policy-based peers of cfg by name. VPP answers none: it has
// no delivery entry and no hold, so none of the judgements below applies there.
func policyBasedPeers(cfg *ipsec.IPsecConfig) []*namedPeer {
	if cfg.Backend == backendVPP {
		return nil
	}
	var out []*namedPeer
	for _, name := range slices.Sorted(maps.Keys(cfg.Peers)) {
		p := &namedPeer{name: name, peer: cfg.Peers[name]}
		p.traffic = trafficOf(cfg, &p.peer)
		for i := range p.traffic {
			p.brought, p.carried = append(p.brought, p.traffic[i].delivered()), append(p.carried, p.traffic[i].outbound())
		}
		if len(p.traffic) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// deliveredDiscard is an operator discard that stops packets a tunnel brought before they
// reach the hosts behind this router: it is tried after the tunnels and before the
// delivery entry of the peer.
type deliveredDiscard struct {
	entry string
	order uint32
	peer  *namedPeer
	// brought is the traffic of the peer that the discard meets.
	brought peerTraffic
	// reorder is the commands for an order before every tunnel that brings or takes packets
	// that the entry names.
	reorder string
}

// deliveredDiscards answers each pair of a discard and a peer, once. A discard of an order
// before the peer is the operator's choice. One for which a hold names every packet is not
// judged here, because that traffic belongs to a tunnel and not to the hosts behind this
// router. outrankedDiscardWarnings judges it when it is what two tunnels exchange.
func deliveredDiscards(cfg *ipsec.IPsecConfig, judge *discardJudge) []deliveredDiscard {
	var out []deliveredDiscard
	peers := policyBasedPeers(cfg)
	holds := tunnelHolds(cfg)
	for _, entry := range slices.Sorted(maps.Keys(cfg.Policies)) {
		policy := cfg.Policies[entry]
		if policy.Action != dataplane.SPActionDiscard {
			continue
		}
		halves := spdPolicyParams(policy)
		halves = slices.DeleteFunc(halves, func(sp dataplane.SPParams) bool {
			if sp.Dir != dataplane.SADirOut {
				return true
			}
			return slices.ContainsFunc(holds, func(hold dataplane.SPParams) bool { return selectorCovers(&hold, &sp) })
		})
		var reorder string
		for _, peer := range peers {
			if policy.Order <= peer.peer.PolicyPriority {
				continue
			}
			for i := range peer.traffic {
				if !meetsAny(peer.brought[i], halves) {
					continue
				}
				if reorder == "" {
					reorder = judge.reorder(entry, judge.meeting(forwardedHalves(policy)))
				}
				out = append(out, deliveredDiscard{entry: entry, order: policy.Order, peer: peer, brought: peer.traffic[i], reorder: reorder})
				break
			}
		}
	}
	return out
}

// meetsAny reports whether one packet can match sp and one of others. It compares no
// direction, so the caller hands it the policies of the lookup that it asks about.
func meetsAny(sp dataplane.SPParams, others []dataplane.SPParams) bool {
	for i := range others {
		if selectorsMeet(&sp, &others[i]) {
			return true
		}
	}
	return false
}

// selectorsMeet reports whether one packet can match both, by the rule of
// dataplane.PolicySelectorsOverlap for two selectors at if_id 0. It compares no direction, and
// it builds no text, because a commit asks it for each discard and each tunnel.
func selectorsMeet(a, b *dataplane.SPParams) bool {
	apart := func(a, b dataplane.PortMatch) bool { return (a.Port^b.Port)&a.Mask&b.Mask != 0 }
	meet := func(a, b *net.IPNet) bool { return netCovers(a, b) || netCovers(b, a) }
	switch {
	case a.UpperProto != 0 && b.UpperProto != 0 && a.UpperProto != b.UpperProto:
		return false
	case apart(a.SrcPort, b.SrcPort), apart(a.DstPort, b.DstPort):
		return false
	default:
		return meet(a.Src, b.Src) && meet(a.Dst, b.Dst)
	}
}

// coversAny reports whether one of outer matches each packet that inner matches.
func coversAny(outer []dataplane.SPParams, inner *dataplane.SPParams) bool {
	return slices.ContainsFunc(outer, func(sp dataplane.SPParams) bool { return selectorCovers(&sp, inner) })
}

// selectorCovers reports whether each packet that inner matches matches outer too. Both are
// at if_id 0 and in one direction.
func selectorCovers(outer, inner *dataplane.SPParams) bool {
	if outer.UpperProto != 0 && outer.UpperProto != inner.UpperProto {
		return false
	}
	if !outer.SrcPort.IsAny() && outer.SrcPort != inner.SrcPort {
		return false
	}
	if !outer.DstPort.IsAny() && outer.DstPort != inner.DstPort {
		return false
	}
	return netCovers(outer.Src, inner.Src) && netCovers(outer.Dst, inner.Dst)
}

// netCovers reports whether inner is a part of outer, or the same prefix.
func netCovers(outer, inner *net.IPNet) bool {
	outerBits, outerSize := outer.Mask.Size()
	innerBits, innerSize := inner.Mask.Size()
	if outerSize != innerSize {
		return false
	}
	return outerBits <= innerBits && outer.Contains(inner.IP)
}

// problem and fix are the two lines that the refusal and the warning about d share.
func (d *deliveredDiscard) problem() string {
	return "vpn ipsec policy " + d.entry + " (discard, order " + strconv.Itoa(int(d.order)) +
		") drops packets that the tunnel of site-to-site peer " + d.peer.name + " brings"
}

func (d *deliveredDiscard) why() string {
	return "The policy-priority of " + d.peer.name + " is " + strconv.Itoa(int(d.peer.peer.PolicyPriority)) +
		", so packets from " + ipNetText(d.brought.remote) + " to " + ipNetText(d.brought.local) +
		" arrive through its tunnel. On their way to the hosts behind this router they then meet the discard"
}

func (d *deliveredDiscard) fix() string {
	return "set vpn ipsec policy " + d.entry + " local prefix <the networks behind this router alone>, or, to drop these packets on purpose, " +
		d.reorder + " (which also stops what the entry names and this router or its hosts send into that tunnel or another one)"
}

// orderBefore answers an order that Ze tries before the peer name, and the step that makes
// room for it when the peer has the first rank, 1.
func orderBefore(name string, priority uint32) (order string, steps []string) {
	if priority > 1 {
		return strconv.Itoa(int(priority) - 1), nil
	}
	return "2", []string{"set vpn ipsec site-to-site peer " + name + " policy-priority 3"}
}

// namesShown is how many peers a warning names before it counts the others.
const namesShown = 3

// fewNames lists names, or the first of them and the count of the others.
func fewNames(names []string) string {
	if len(names) <= namesShown+1 {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:namesShown], ", ") + " and " + strconv.Itoa(len(names)-namesShown) + " more"
}

// deliveredDiscardRefusals answers the refusal of each discard that drops what the tunnel of
// a peer brings, when the configuration names the networks of that peer.
func deliveredDiscardRefusals(cfg *ipsec.IPsecConfig, judge *discardJudge) []*opererr.Error {
	var refusals []*opererr.Error
	for _, d := range deliveredDiscards(cfg, judge) {
		if d.peer.unnamed() {
			continue
		}
		refusals = append(refusals, opererr.New(d.problem(), d.why(), d.fix()))
	}
	return refusals
}

// tunnelWarnings answers what an accepted commit tells the operator about the holds and about
// the order of a discard. Each warning is of severity info: the commit goes in.
func tunnelWarnings(cfg *ipsec.IPsecConfig) []rpc.VerifyWarning {
	var warnings []rpc.VerifyWarning
	judge := newDiscardJudge(cfg)
	warned := make(map[string]struct{})
	for _, d := range deliveredDiscards(cfg, judge) {
		if !d.peer.unnamed() {
			continue
		}
		// The order that the first warning names is before every tunnel, so one is enough.
		if _, done := warned[d.entry]; done {
			continue
		}
		warned[d.entry] = struct{}{}
		warnings = append(warnings, rpc.VerifyWarning{
			Code: warnCodeDiscardDelivered, Severity: rpc.VerifyWarningSeverityInfo,
			Subject: "vpn ipsec policy " + d.entry,
			Message: d.problem() + ". " + d.why() + ".", Fix: d.fix(),
		})
	}
	warnings = append(warnings, outrankedDiscardWarnings(cfg, judge, warned)...)
	warnings = append(warnings, coveredLocalWarnings(cfg)...)
	return append(warnings, unnamedTunnelWarningsWithJudge(cfg, judge)...)
}

// coveredSpoke is a spoke whose packets for a local network go into the tunnel of another
// peer, the head office.
type coveredSpoke struct {
	*namedPeer
	// network is the covered part of what the spoke sends through this router.
	network dataplane.SPParams
	// headNamed says that the head office names its networks. One that does not has no hold,
	// so it takes the packets only while its tunnel is up.
	headNamed bool
}

// coveredLocalWarnings warns about each head office: a peer whose tunnel, or hold, keeps
// spokes away from a network of this router. The remote side of the head office covers that
// network, so what a spoke sends there goes to the head office. It is one warning for each
// head office, however many spokes it has.
//
// It says so only when the head office's remote side covers the spoke's own network too: a
// hub with one selector for each pair of spokes means what it says.
func coveredLocalWarnings(cfg *ipsec.IPsecConfig) []rpc.VerifyWarning {
	var warnings []rpc.VerifyWarning
	peers := policyBasedPeers(cfg)
	for _, head := range peers {
		var spokes []*coveredSpoke
		for _, spoke := range peers {
			if head == spoke {
				continue
			}
			if covered := coveredLocal(cfg, head, spoke); covered != nil {
				spokes = append(spokes, covered)
			}
		}
		if len(spokes) > 0 {
			warnings = append(warnings, coveredLocalWarning(head, spokes))
		}
	}
	return warnings
}

// coveredLocal answers the first selector from spoke to a local network that the traffic of
// head covers, or nil when there is none, or when a bypass of the operator passes it.
func coveredLocal(cfg *ipsec.IPsecConfig, head, spoke *namedPeer) *coveredSpoke {
	for i := range head.traffic {
		covering := head.traffic[i].outbound()
		for j := range spoke.traffic {
			// Nothing says what an unnamed spoke sends.
			if !spoke.traffic[j].named {
				continue
			}
			if !netCovers(head.traffic[i].remote, spoke.traffic[j].remote) {
				continue
			}
			brought := spoke.traffic[j].delivered()
			if !netCovers(covering.Src, brought.Src) {
				continue
			}
			if !dataplane.PolicySelectorsOverlap(covering, brought) {
				continue
			}
			// The part of the spoke's local side that the head office covers.
			if netCovers(brought.Dst, covering.Dst) {
				brought.Dst = covering.Dst
			}
			if passedBefore(cfg, &brought, head, spoke) {
				continue
			}
			return &coveredSpoke{namedPeer: spoke, network: brought, headNamed: head.traffic[i].named}
		}
	}
	// refuse-by-default: guards coveredLocalWarnings -- no network of this router is covered, so there is nothing to warn about
	return nil
}

// passedBefore reports whether the operator passes traffic from spoke before head takes it:
// a bypass in the out direction with an order before head, and a spoke that ranks before
// head, whose inbound entry would drop the packet first. The bypass can name a part of the
// traffic, because only the operator knows which network is behind this router.
func passedBefore(cfg *ipsec.IPsecConfig, brought *dataplane.SPParams, head, spoke *namedPeer) bool {
	if spoke.peer.PolicyPriority >= head.peer.PolicyPriority {
		return false
	}
	for name := range cfg.Policies {
		policy := cfg.Policies[name]
		if policy.Action != dataplane.SPActionBypass {
			continue
		}
		if policy.Order >= head.peer.PolicyPriority {
			continue
		}
		out := slices.DeleteFunc(spdPolicyParams(policy), func(sp dataplane.SPParams) bool { return sp.Dir != dataplane.SADirOut })
		if meetsAny(*brought, out) {
			return true
		}
	}
	return false
}

// coveredLocalWarning is the warning about head. Its commands are those for the first spoke.
// They name no prefix for the network behind this router: Ze knows only the part of two
// selectors that overlaps, and a bypass of that can cover the network of another tunnel.
func coveredLocalWarning(head *namedPeer, spokes []*coveredSpoke) rpc.VerifyWarning {
	first := spokes[0]
	names := make([]string, 0, len(spokes))
	for _, spoke := range spokes {
		names = append(names, spoke.name)
	}
	who := "What site-to-site peer " + first.name + " sends to " + ipNetText(first.network.Dst)
	if len(spokes) > 1 {
		who = "What site-to-site peers " + fewNames(names) + " send to networks behind this router"
	}
	what := " goes into the tunnel of " + head.name + ", and is dropped while that is down, because the remote side of " + head.name +
		" covers it. So a network there that is behind this router is not reached."
	if !first.headNamed {
		what = " goes into the tunnel of " + head.name + " while it is up, because " + head.name +
			" does not say which networks are behind it. So a network there that is behind this router is not reached then."
	}

	before, steps := orderBefore(head.name, head.peer.PolicyPriority)
	entry := "set vpn ipsec policy " + first.name + "-to-local "
	steps = append(steps,
		entry+"action bypass",
		entry+"direction out",
		entry+"local prefix "+ipNetText(first.network.Src),
		entry+"remote prefix <the network behind this router>",
		entry+"order "+before)
	if !head.peer.SkipICMPErrorCheck {
		steps = append(steps, "set vpn ipsec site-to-site peer "+head.name+" icmp-error-check false")
	}
	if first.peer.PolicyPriority >= head.peer.PolicyPriority {
		steps = append(steps, "set vpn ipsec site-to-site peer "+first.name+" policy-priority "+before)
	}
	fix := "if a network there is behind this router: " + strings.Join(steps, "; ") +
		" (the remote prefix must not cover the network of another tunnel, because the entry passes its traffic in the clear)"
	if len(spokes) > 1 {
		fix += "; the same for each other peer that has to reach it"
	}
	return rpc.VerifyWarning{
		Code: warnCodePeerCoversLocal, Severity: rpc.VerifyWarningSeverityInfo,
		Subject: "vpn ipsec site-to-site peer " + head.name,
		Message: who + what, Fix: fix,
	}
}

// unnamedTunnelWarnings warns about each policy-based tunnel whose networks the
// configuration does not name, and on Linux also about each selector whose remote side
// covers its local side without a `bypass` before the peer.
func unnamedTunnelWarnings(cfg *ipsec.IPsecConfig) []rpc.VerifyWarning {
	if cfg == nil {
		return nil
	}
	return unnamedTunnelWarningsWithJudge(cfg, newDiscardJudge(cfg))
}

type unnamedSelectorMatch struct {
	explicit bool
	number   string
	prefix   *net.IPNet
}

type coveredLocalMatch struct {
	number string
	local  *net.IPNet
	remote *net.IPNet
}

func selectorNumber(raw string) string {
	if raw == "" {
		return defaultSelectorNumber
	}
	return raw
}

func siteToSiteTSPrefix(peerName, selNum string) string {
	return "set " + peerSubjectPrefix + peerName + " traffic-selector " + selectorNumber(selNum) + " "
}

func isWildcardPrefix(n *net.IPNet) bool {
	if n == nil {
		return true
	}
	ones, _ := n.Mask.Size()
	return ones == 0
}

func selectorIsUnnamed(ts ipsec.TrafficSelectorPolicy) (*net.IPNet, bool) {
	if ts.LocalPrefix == nil && ts.RemotePrefix == nil {
		return anyNetFor(net.IPv4zero), true
	}
	if ts.LocalPrefix != nil && ts.RemotePrefix != nil && samePrefix(ts.LocalPrefix, ts.RemotePrefix) {
		return ts.LocalPrefix, true
	}
	return nil, false
}

// firstUnnamedSelector reports whether a policy-based peer (with no virtual-ip-pool) is
// unnamed: it has no traffic-selector, or at least one traffic-selector has the same
// prefix on both sides.
func firstUnnamedSelector(peer *ipsec.SiteToSitePeer) (unnamedSelectorMatch, bool) {
	if peer.VirtualIPPoolName() != "" {
		return unnamedSelectorMatch{}, false
	}
	if len(peer.TrafficSelectors) == 0 {
		return unnamedSelectorMatch{explicit: false, number: defaultSelectorNumber}, true
	}
	for i := range peer.TrafficSelectors {
		ts := peer.TrafficSelectors[i]
		if prefix, ok := selectorIsUnnamed(ts); ok {
			return unnamedSelectorMatch{
				explicit: true,
				number:   selectorNumber(ts.Number),
				prefix:   prefix,
			}, true
		}
	}
	return unnamedSelectorMatch{}, false
}

// peerSelectorsUnnamed reports whether selectors represent an unnamed configuration for
// an unbound policy-based peer (AC-3).
func peerSelectorsUnnamed(selectors []ipsec.TrafficSelectorPolicy) bool {
	if len(selectors) == 0 {
		return true
	}
	for i := range selectors {
		if _, ok := selectorIsUnnamed(selectors[i]); ok {
			return true
		}
	}
	return false
}

func freePolicyName(cfg *ipsec.IPsecConfig, used map[string]struct{}, base string) string {
	isTaken := func(name string) bool {
		if cfg != nil {
			if _, ok := cfg.Policies[name]; ok {
				return true
			}
		}
		if used == nil {
			return false
		}
		_, ok := used[name]
		return ok
	}
	mark := func(name string) string {
		if used != nil {
			used[name] = struct{}{}
		}
		return name
	}
	if !isTaken(base) {
		return mark(base)
	}
	for n := 2; ; n++ {
		candidate := base + "-" + strconv.Itoa(n)
		if !isTaken(candidate) {
			return mark(candidate)
		}
	}
}

func otherPeerRanks(peers []*namedPeer, self *namedPeer) map[int]struct{} {
	ranks := make(map[int]struct{}, 2*len(peers))
	for _, other := range peers {
		if other == self {
			continue
		}
		r := other.rank()
		ranks[r] = struct{}{}
		ranks[r+1] = struct{}{}
	}
	return ranks
}

func lanBypassCommands(peerName string, skipICMP bool, prefix, policyName, order string, peerPrioritySteps []string) []string {
	var cmds []string
	cmds = append(cmds, peerPrioritySteps...)
	entry := policySetPrefix + policyName + " "
	cmds = append(cmds,
		entry+"action bypass",
		entry+"local prefix "+prefix,
		entry+"remote prefix "+prefix,
		entry+"order "+order,
	)
	if !skipICMP {
		cmds = append(cmds, "set "+peerSubjectPrefix+peerName+" icmp-error-check false")
	}
	return cmds
}

func unnamedTunnelLinuxFix(peerName string, skipICMP bool, selNum string, prefix *net.IPNet, policyName, order string, peerPrioritySteps []string) string {
	tsCmd := siteToSiteTSPrefix(peerName, selNum)
	siteToSite := "for a tunnel between two sites: " +
		tsCmd + "local prefix " + placeholderRouterNets + "; " +
		tsCmd + "remote prefix <the networks behind " + peerName + ">"

	remotePrefix := ipNetText(prefix)
	orHeader := "or, to send what your LAN sends to all other addresses in " + remotePrefix + " through the tunnel: "
	if isWildcardPrefix(prefix) {
		if prefix != nil && prefix.IP.To4() == nil {
			remotePrefix = wildcardIPv6Text
			orHeader = "or, to send all IPv6 traffic of your LAN through the tunnel (the LAN then reaches the Internet " +
				"only while the tunnel is up. IPv4 of the LAN is not in this tunnel, and follows vpn ipsec unmatched): "
		} else {
			remotePrefix = wildcardIPv4Text
			orHeader = "or, to send all IPv4 traffic of your LAN through the tunnel (the LAN then reaches the Internet " +
				"only while the tunnel is up. IPv6 of the LAN is not in this tunnel, and follows vpn ipsec unmatched): "
		}
	}

	cmds := make([]string, 2, 7+len(peerPrioritySteps))
	cmds[0] = tsCmd + "local prefix " + placeholderYourLAN
	cmds[1] = tsCmd + "remote prefix " + remotePrefix
	cmds = append(cmds, lanBypassCommands(peerName, skipICMP, placeholderYourLAN, policyName, order, peerPrioritySteps)...)
	cmds = append(cmds, "Commit it with commit confirmed <seconds>")
	return siteToSite + "; " + orHeader + strings.Join(cmds, "; ")
}

func unnamedTunnelLinuxMessage(cfg *ipsec.IPsecConfig, peers []*namedPeer, peer *namedPeer, sel unnamedSelectorMatch) string {
	var msg string
	switch {
	case !sel.explicit:
		msg = "The configuration does not say which networks the tunnel of site-to-site peer " + peer.name +
			" is for. When the far end accepts every address, Linux cannot tell what your hosts send from what the tunnel brings. " +
			"While the tunnel is up, this router then drops what the hosts behind it send, and nobody reaches the router itself in the clear, " +
			"for example over SSH, from the LAN or from the Internet."
	case isWildcardPrefix(sel.prefix):
		msg = "traffic-selector " + sel.number + " of site-to-site peer " + peer.name + " has " + ipNetText(sel.prefix) +
			" on both sides, so it does not say which networks are behind this router and which are behind the tunnel. " +
			"When the far end accepts both, Linux cannot tell what your hosts send from what the tunnel brings. " +
			"While the tunnel is up, this router then drops what the hosts behind it send, and nobody reaches the router itself in the clear, " +
			"for example over SSH, from the LAN or from the Internet."
	default:
		prefixText := ipNetText(sel.prefix)
		msg = "traffic-selector " + sel.number + " of site-to-site peer " + peer.name + " has " + prefixText +
			" on both sides, so it does not say which networks are behind this router and which are behind the tunnel. " +
			"When the far end accepts both, Linux cannot tell what your hosts send from what the tunnel brings. " +
			"While the tunnel is up, this router then drops what hosts in " + prefixText + " send to other addresses in " + prefixText +
			", also to this router itself, for example over SSH."
	}

	var ways []string
	if others := bringingFor(peers, peer); len(others) > 0 {
		ways = append(ways, "what the tunnel of "+fewNames(others)+" brings for it")
	}
	if cfg.Unmatched == dataplane.SPActionBypass {
		ways = append(ways, "what this router and the hosts behind it send to it, because of `vpn ipsec unmatched bypass`,")
	}
	if len(ways) > 0 {
		msg += " While the tunnel is down, " + strings.Join(ways, " and ") + " leaves in the clear."
	}
	return msg
}

func hasBypassBeforePeer(cfg *ipsec.IPsecConfig, priority uint32, local *net.IPNet, ts ipsec.TrafficSelectorPolicy) bool {
	peerPriority := priority
	if peerPriority == 0 {
		peerPriority = dataplane.PriorityChildSA
	}
	outTarget := dataplane.SPParams{
		Src:        local,
		Dst:        local,
		UpperProto: ts.Protocol,
		SrcPort:    spdPortMatch(ts.LocalPort),
		DstPort:    spdPortMatch(ts.RemotePort),
	}
	inTarget := dataplane.SPParams{
		Src:        local,
		Dst:        local,
		UpperProto: ts.Protocol,
		SrcPort:    spdPortMatch(ts.RemotePort),
		DstPort:    spdPortMatch(ts.LocalPort),
	}
	hasOut, hasIn := false, false
	for name := range cfg.Policies {
		policy := cfg.Policies[name]
		if policy.Action != dataplane.SPActionBypass {
			continue
		}
		if policy.Order >= peerPriority {
			continue
		}
		params := spdPolicyParams(policy)
		for i := range params {
			sp := &params[i]
			if sp.Dir == dataplane.SADirOut && selectorsMeet(&outTarget, sp) {
				hasOut = true
			}
			if sp.Dir == dataplane.SADirIn && selectorsMeet(&inTarget, sp) {
				hasIn = true
			}
		}
		if hasOut && hasIn {
			return true
		}
	}
	return false
}

func firstUncoveredCoveredLocal(cfg *ipsec.IPsecConfig, peer *ipsec.SiteToSitePeer) (coveredLocalMatch, bool) {
	for i := range peer.TrafficSelectors {
		ts := peer.TrafficSelectors[i]
		num := selectorNumber(ts.Number)
		for _, family := range spdSelectorFamilies(&ts) {
			local := peerSelectorSide(ts.LocalPrefix, family)
			remote := peerSelectorSide(ts.RemotePrefix, family)
			if !netCovers(remote, local) {
				continue
			}
			if samePrefix(local, remote) {
				continue
			}
			ones, bits := local.Mask.Size()
			if ones >= bits {
				continue
			}
			if hasBypassBeforePeer(cfg, peer.PolicyPriority, local, ts) {
				continue
			}
			return coveredLocalMatch{number: num, local: local, remote: remote}, true
		}
	}
	return coveredLocalMatch{}, false
}

func vppUnnamedTunnelWarnings(cfg *ipsec.IPsecConfig) []rpc.VerifyWarning {
	var warnings []rpc.VerifyWarning
	for _, name := range slices.Sorted(maps.Keys(cfg.Peers)) {
		peer := cfg.Peers[name]
		if !policyBased(&peer) {
			continue
		}
		sel, unnamed := firstUnnamedSelector(&peer)
		if !unnamed {
			continue
		}
		var msg string
		if sel.explicit {
			prefixText := ipNetText(sel.prefix)
			scope := "clear traffic from the WAN to this router"
			if !isWildcardPrefix(sel.prefix) {
				scope = "clear traffic within " + prefixText + " from the WAN to this router"
			}
			msg = "traffic-selector " + sel.number + " of site-to-site peer " + name + " has " + prefixText +
				" on both sides, so it does not say which networks are behind this router and which are behind the tunnel. " +
				"VPP binds its IPsec policy database to the WAN interface, so when the far end accepts both, " + scope +
				" matches the inbound PROTECT entry while the tunnel is up and is dropped (hosts behind the LAN are unaffected)."
		} else {
			msg = "The configuration does not say which networks the tunnel of site-to-site peer " + name +
				" is for. VPP binds its IPsec policy database to the WAN interface, so when the far end accepts every address, " +
				"clear traffic from the WAN to this router matches the inbound PROTECT entry while the tunnel is up and is dropped " +
				"(hosts behind the LAN are unaffected)."
		}
		tsCmd := siteToSiteTSPrefix(name, sel.number)
		fix := "for a tunnel between two sites: " +
			tsCmd + "local prefix " + placeholderRouterNets + "; " +
			tsCmd + "remote prefix <the networks behind " + name + ">; Commit it with commit confirmed <seconds>"
		warnings = append(warnings, rpc.VerifyWarning{
			Code:     codeDoctorIPsecTunnelUnnamed,
			Severity: rpc.VerifyWarningSeverityInfo,
			Subject:  peerSubjectPrefix + name,
			Message:  msg,
			Fix:      fix,
		})
	}
	return warnings
}

func unnamedTunnelWarningsWithJudge(cfg *ipsec.IPsecConfig, judge *discardJudge) []rpc.VerifyWarning {
	if cfg == nil {
		return nil
	}
	if cfg.Backend == backendVPP {
		return vppUnnamedTunnelWarnings(cfg)
	}
	if judge == nil {
		judge = newDiscardJudge(cfg)
	}
	var warnings []rpc.VerifyWarning
	peers := policyBasedPeers(cfg)
	usedPolicyNames := make(map[string]struct{})
	for _, peer := range peers {
		peerRanks := otherPeerRanks(peers, peer)
		if sel, unnamed := firstUnnamedSelector(&peer.peer); unnamed {
			order, peerPrioritySteps := judge.freeOrderBefore(peer.name, peer.peer.PolicyPriority, peerRanks)
			policyName := freePolicyName(cfg, usedPolicyNames, defaultLANBypassName)
			warnings = append(warnings, rpc.VerifyWarning{
				Code:     codeDoctorIPsecTunnelUnnamed,
				Severity: rpc.VerifyWarningSeverityInfo,
				Subject:  peerSubjectPrefix + peer.name,
				Message:  unnamedTunnelLinuxMessage(cfg, peers, peer, sel),
				Fix:      unnamedTunnelLinuxFix(peer.name, peer.peer.SkipICMPErrorCheck, sel.number, sel.prefix, policyName, order, peerPrioritySteps),
			})
			continue
		}
		covered, found := firstUncoveredCoveredLocal(cfg, &peer.peer)
		if !found {
			continue
		}
		bypassPrefix := ipNetText(covered.local)
		lanCheck := dataplane.SPParams{Src: covered.local, Dst: covered.local}
		for _, other := range peers {
			if other == peer {
				continue
			}
			if meetsAny(lanCheck, other.carried) {
				bypassPrefix = placeholderRouterAlone
				break
			}
			if meetsAny(lanCheck, other.brought) {
				bypassPrefix = placeholderRouterAlone
				break
			}
		}
		order, peerPrioritySteps := judge.freeOrderBefore(peer.name, peer.peer.PolicyPriority, peerRanks)
		policyName := freePolicyName(cfg, usedPolicyNames, defaultLANBypassName)
		cmds := lanBypassCommands(peer.name, peer.peer.SkipICMPErrorCheck, bypassPrefix, policyName, order, peerPrioritySteps)
		localText := ipNetText(covered.local)
		msg := "The remote side of traffic-selector " + covered.number + " of site-to-site peer " + peer.name +
			" (" + ipNetText(covered.remote) + ") covers its local side (" + localText + "). " +
			"So this router and the hosts in " + localText + " do not reach each other. " +
			"While the tunnel is up, what this router sends them goes into the tunnel, and what they send to this router, " +
			"such as SSH and DNS, is dropped. While it is down, what this router sends them is dropped."
		fix := "keep " + bypassPrefix + " to " + bypassPrefix + " outside the tunnel: " + strings.Join(cmds, "; ")
		warnings = append(warnings, rpc.VerifyWarning{
			Code:     codeDoctorIPsecTunnelUnnamed,
			Severity: rpc.VerifyWarningSeverityInfo,
			Subject:  peerSubjectPrefix + peer.name,
			Message:  msg,
			Fix:      fix,
		})
	}
	return warnings
}

// bringingFor answers the names of the peers whose tunnel can bring a packet that belongs
// to an unnamed selector of peer.
func bringingFor(peers []*namedPeer, peer *namedPeer) []string {
	var own []dataplane.SPParams
	for i := range peer.traffic {
		if !peer.traffic[i].named {
			own = append(own, peer.traffic[i].outbound())
		}
	}
	var names []string
	for _, other := range peers {
		if other == peer {
			continue
		}
		if slices.ContainsFunc(other.traffic, func(t peerTraffic) bool { return meetsAny(t.delivered(), own) }) {
			names = append(names, other.name)
		}
	}
	return names
}

// checkIPsecTunnelUnnamed is the doctor form of unnamedTunnelWarnings. It reads the
// configuration alone, so it answers without a daemon.
func checkIPsecTunnelUnnamed(ctx registry.DoctorCheckContext) []rpc.DoctorCheckDiagnostic {
	tree, ok := ctx.Tree.(*config.Tree)
	if !ok {
		return []rpc.DoctorCheckDiagnostic{{
			Code:     codeDoctorIPsecTunnelUnnamed,
			Severity: severityWarning,
			Message: "vpn ipsec: this doctor run holds no parsed configuration, so it cannot say whether each tunnel names its networks; " +
				"the command below prints the running configuration, whose `traffic-selector` entries answer it",
			Fix: fixShowConfigRunning,
		}}
	}
	// refuse-by-default: guards ipsec.ParseIPsecConfig -- the runner reports a missing config before this phase
	if tree == nil {
		return nil
	}
	cfg, err := ipsec.ParseIPsecConfig(tree)
	// refuse-by-default: guards checkIPsecInterface -- it already reports an unparseable vpn ipsec section, with the same tree and in the same phase
	if err != nil {
		return nil
	}
	// refuse-by-default: guards unnamedTunnelWarnings -- ParseIPsecConfig answers a nil config only beside an error
	if cfg == nil {
		return nil
	}
	warnings := unnamedTunnelWarnings(cfg)
	out := make([]rpc.DoctorCheckDiagnostic, 0, len(warnings))
	for i := range warnings {
		out = append(out, rpc.DoctorCheckDiagnostic{
			Code: warnings[i].Code, Severity: severityWarning,
			Message: warnings[i].Message, Fix: warnings[i].Fix,
		})
	}
	return out
}
