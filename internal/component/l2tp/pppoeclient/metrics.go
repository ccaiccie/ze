// Design: docs/architecture/l2tp/cpe-1-pppoe-client.md -- per-client restart and IPv6CP visibility.
// Related: connected_session.go -- countRenegotiation entry; ipv6cp_client.go -- applyIPv6CP.

package pppoeclient

import "github.com/ze-software/ze/internal/component/iface"

// countRenegotiation forwards one network-phase LCP renegotiation to the interface
// component's pppoe-client subject.
func countRenegotiation(name string) {
	iface.CountPPPoERenegotiation(name)
}

// recordIPv6CPOpened forwards the client's IPv6CP state transition to the interface
// component's pppoe-ipv6cp subject.
func recordIPv6CPOpened(name string, opened bool) {
	iface.RecordPPPoEIPv6CPOpened(name, opened)
}
