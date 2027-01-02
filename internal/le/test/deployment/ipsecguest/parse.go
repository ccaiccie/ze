// Design: docs/architecture/testing/interop.md -- a restart of ze beside a VPP in its systemd unit
// Related: tunnel.go -- tunnel config and lab topology
// Related: judge.go -- capture fault judgment across ze restarts
package ipsecguest

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/core/textbuf"
)

const (
	WireLogTailLines   = 80
	WireOtherLinesMax  = 20
	WireESPPrefix      = "ESP("
	WireESPInUDPPrefix = "UDP-encap: ESP("
)

// SPDConflictCodes lists the doctor codes reporting that the new ze has no SPD on the WAN port.
var SPDConflictCodes = []string{"doctor-ipsec-spd-interface-conflict", "doctor-ipsec-spd-interface-unresolvable"}

var (
	// WireInnerAddressRe matches plaintext addresses from either protected tunnel subnet (10.151/16, 10.152/16).
	WireInnerAddressRe = regexp.MustCompile(`\b10\.15[12]\.\d{1,3}\.\d{1,3}`)
	WirePacketRe       = regexp.MustCompile(`^IP (\S+) > (\S+): (.*)$`)
	VPPSPDHeadRe       = regexp.MustCompile(`^spd (\d+)\b`)
	VPPSPDBindingRe    = regexp.MustCompile(`^(\d+) -> (\S+)$`)

	vppSALineRe = regexp.MustCompile(`^\s*\[(\d+)\] sa \d+ `)
	pingRecvRe  = regexp.MustCompile(`(\d+)\s+packets transmitted,\s+(\d+)\s+(?:packets\s+)?received`)
)

// ShowSA holds the parsed established peer and Child SA summary from `show vpn ipsec | json`.
type ShowSA struct {
	PeerName      string
	State         string
	InboundSPI    uint32
	OutboundSPI   uint32
	CountersKnown bool
	PacketsIn     uint64
	PacketsOut    uint64
	BytesIn       uint64
	BytesOut      uint64
}

// WireTraffic counts the IPv4 packets on the cable between VPP and its peer.
type WireTraffic struct {
	ESPOut       int
	ESPIn        int
	WireGuardOut int
	WireGuardIn  int
	ClearOut     int
	ClearIn      int
	ESPInUDP     int
	ClearLines   []string
	OtherLines   []string
}

// Evidence formats counts and packet excerpts for diagnostic reporting.
func (w *WireTraffic) Evidence() string {
	var tb textbuf.Buffer
	tb.Str("ESP: ").Int(int64(w.ESPOut)).Str(" from VPP, ").Int(int64(w.ESPIn)).Str(" to VPP, ").
		Int(int64(w.ESPInUDP)).Str(" of them in UDP\nWireGuard: ").Int(int64(w.WireGuardOut)).Str(" from VPP, ").
		Int(int64(w.WireGuardIn)).Str(" to VPP\ncleartext: ").Int(int64(w.ClearOut)).Str(" from VPP, ").
		Int(int64(w.ClearIn)).Str(" to VPP")
	for _, line := range w.OtherLines {
		tb.Str("\nother: ").Str(line)
	}
	for _, line := range w.ClearLines[:min(len(w.ClearLines), WireOtherLinesMax)] {
		tb.Str("\ncleartext: ").Str(line)
	}
	return tb.String()
}

// ParseWireTraffic reads `tcpdump -n -t -r` output into packet counts.
func ParseWireTraffic(output string) WireTraffic {
	var wire WireTraffic
	for line := range strings.Lines(output) {
		wire.Add(strings.TrimSpace(line))
	}
	return wire
}

// Add classifies and counts one tcpdump line without timestamp.
func (w *WireTraffic) Add(line string) {
	packet := WirePacketRe.FindStringSubmatch(line)
	if packet == nil {
		return
	}
	source, rest := packet[1], packet[3]
	if WireInnerAddressRe.MatchString(line) {
		w.addClear(source, line)
		return
	}
	if strings.HasPrefix(rest, WireESPPrefix) {
		countWirePacket(source, &w.ESPOut, &w.ESPIn)
		return
	}
	if strings.HasPrefix(rest, WireESPInUDPPrefix) {
		w.ESPInUDP++
		countWirePacket(source, &w.ESPOut, &w.ESPIn)
		return
	}
	if strings.HasSuffix(source, "."+WGPort) {
		countWirePacket(source, &w.WireGuardOut, &w.WireGuardIn)
		return
	}
	if len(w.OtherLines) < WireOtherLinesMax {
		w.OtherLines = append(w.OtherLines, line)
	}
}

func (w *WireTraffic) addClear(source, line string) {
	if len(w.ClearLines) < WireLogTailLines {
		w.ClearLines = append(w.ClearLines, line)
	}
	for _, behindVPP := range []string{LANHostIP, WGLanHostIP, GWAddr} {
		if wireEndpoint(source, behindVPP) {
			w.ClearOut++
			return
		}
	}
	w.ClearIn++
}

func countWirePacket(source string, out, in *int) {
	if wireEndpoint(source, GWAddr) {
		*out++
	}
	if wireEndpoint(source, PeerAddr) {
		*in++
	}
}

func wireEndpoint(word, address string) bool {
	return word == address || strings.HasPrefix(word, address+".")
}

// WireEncryptedFault checks both tunnels carried at least packets each way and zero cleartext leaked.
func WireEncryptedFault(wire *WireTraffic, packets int) string {
	var tb textbuf.Buffer
	if wire.ClearOut+wire.ClearIn > 0 {
		return tb.Str("cleartext on the cable: ").Int(int64(wire.ClearOut)).Str(" packets from VPP and ").
			Int(int64(wire.ClearIn)).Str(" to VPP").String()
	}
	for _, one := range []struct {
		name  string
		count int
	}{
		{"ESP from VPP", wire.ESPOut},
		{"ESP to VPP", wire.ESPIn},
		{"WireGuard from VPP", wire.WireGuardOut},
		{"WireGuard to VPP", wire.WireGuardIn},
	} {
		if one.count < packets {
			return tb.Str("the cable carried ").Int(int64(one.count)).Str(" packets of ").Str(one.name).
				Str(", want at least ").Int(int64(packets)).String()
		}
	}
	return ""
}

// WireControlFault checks that intentional control packets crossed both ways.
func WireControlFault(wire *WireTraffic) string {
	if wire.ClearOut == 0 {
		return "the capture misses a cleartext packet from VPP that was sent on purpose, so it would miss a leak"
	}
	if wire.ClearIn == 0 {
		return "the capture misses a cleartext packet to VPP that was sent on purpose, so it would miss a leak"
	}
	return ""
}

// ControlPacket reports whether packet belongs to the clear control ping and its direction.
func ControlPacket(packet string) (out, in bool) {
	ends := WirePacketRe.FindStringSubmatch(packet)
	if ends == nil {
		return false, false
	}
	source, destination := ends[1], ends[2]
	out = source == LANHostIP && destination == ControlIP
	in = source == ControlIP && destination == LANHostIP
	return out, in
}

// FirstFault returns the first non-empty fault string.
func FirstFault(faults ...string) string {
	if at := slices.IndexFunc(faults, func(fault string) bool { return fault != "" }); at >= 0 {
		return faults[at]
	}
	return ""
}

// ParseShowJSON decodes `show vpn ipsec | json` for peerName.
func ParseShowJSON(data []byte, peerName string, requireCounters bool, minPackets uint64) (ShowSA, error) {
	type childPayload struct {
		InboundSPI    uint32  `json:"inbound-spi"`
		OutboundSPI   uint32  `json:"outbound-spi"`
		CountersKnown bool    `json:"counters-known"`
		PacketsIn     *uint64 `json:"packets-in"`
		PacketsOut    *uint64 `json:"packets-out"`
		BytesIn       *uint64 `json:"bytes-in"`
		BytesOut      *uint64 `json:"bytes-out"`
	}
	type saPayload struct {
		PeerName string        `json:"peer-name"`
		State    string        `json:"state"`
		ChildSA  *childPayload `json:"child-sa"`
	}
	var rows []saPayload
	if err := json.Unmarshal(data, &rows); err != nil {
		return ShowSA{}, fmt.Errorf("decode show vpn ipsec JSON: %w", err)
	}
	if rows == nil {
		return ShowSA{}, errors.New("show vpn ipsec JSON must be an array, not null")
	}

	var matched *saPayload
	for i := range rows {
		if rows[i].PeerName != peerName {
			continue
		}
		if matched != nil {
			return ShowSA{}, errors.New(joined("show vpn ipsec JSON lists multiple entries for peer ", peerName))
		}
		matched = &rows[i]
	}
	if matched == nil {
		return ShowSA{}, errors.New(joined("show vpn ipsec JSON has no entry for peer ", peerName))
	}
	if matched.State != "established" {
		return ShowSA{}, errors.New(joined("peer ", peerName, " state is ", matched.State, ", want established"))
	}
	if matched.ChildSA == nil {
		return ShowSA{}, errors.New(joined("peer ", peerName, " has no child-sa object"))
	}
	if matched.ChildSA.InboundSPI == 0 {
		return ShowSA{}, errors.New(joined("peer ", peerName, " child-sa has zero inbound-spi"))
	}
	if matched.ChildSA.OutboundSPI == 0 {
		return ShowSA{}, errors.New(joined("peer ", peerName, " child-sa has zero outbound-spi"))
	}

	out := ShowSA{
		PeerName:      matched.PeerName,
		State:         matched.State,
		InboundSPI:    matched.ChildSA.InboundSPI,
		OutboundSPI:   matched.ChildSA.OutboundSPI,
		CountersKnown: matched.ChildSA.CountersKnown,
	}
	if matched.ChildSA.PacketsIn != nil {
		out.PacketsIn = *matched.ChildSA.PacketsIn
	}
	if matched.ChildSA.PacketsOut != nil {
		out.PacketsOut = *matched.ChildSA.PacketsOut
	}
	if matched.ChildSA.BytesIn != nil {
		out.BytesIn = *matched.ChildSA.BytesIn
	}
	if matched.ChildSA.BytesOut != nil {
		out.BytesOut = *matched.ChildSA.BytesOut
	}
	if !requireCounters {
		return out, nil
	}
	if !matched.ChildSA.CountersKnown {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports counters-known=false"))
	}
	if matched.ChildSA.PacketsIn == nil {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports null packets-in"))
	}
	if matched.ChildSA.PacketsOut == nil {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports null packets-out"))
	}
	if matched.ChildSA.BytesIn == nil {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports null bytes-in"))
	}
	if matched.ChildSA.BytesOut == nil {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports null bytes-out"))
	}
	if out.PacketsIn < minPackets {
		var tb textbuf.Buffer
		return ShowSA{}, errors.New(tb.Str("peer ").Str(peerName).
			Str(" packets-in=").Uint(out.PacketsIn).Str(", want >= ").Uint(minPackets).String())
	}
	if out.PacketsOut < minPackets {
		var tb textbuf.Buffer
		return ShowSA{}, errors.New(tb.Str("peer ").Str(peerName).
			Str(" packets-out=").Uint(out.PacketsOut).Str(", want >= ").Uint(minPackets).String())
	}
	if out.BytesIn == 0 {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports zero bytes-in"))
	}
	if out.BytesOut == 0 {
		return ShowSA{}, errors.New(joined("peer ", peerName, " reports zero bytes-out"))
	}
	return out, nil
}

// ParsePingReceivedCount extracts the received echo reply count from Linux ping output.
func ParsePingReceivedCount(output string) (int, error) {
	_, received, err := ParsePingCounts(output)
	return received, err
}

// ParsePingCounts extracts transmitted and received counts from Linux ping output.
func ParsePingCounts(output string) (sent, received int, err error) {
	match := pingRecvRe.FindStringSubmatch(output)
	if match == nil {
		return 0, 0, errors.New("ping output missing packets transmitted/received summary line")
	}
	if sent, err = strconv.Atoi(match[1]); err != nil {
		return 0, 0, fmt.Errorf("parse ping transmitted count %q: %w", match[1], err)
	}
	if received, err = strconv.Atoi(match[2]); err != nil {
		return 0, 0, fmt.Errorf("parse ping received count %q: %w", match[2], err)
	}
	return sent, received, nil
}

// AppendHexUint32Padded appends v as 8-digit lowercase hex matching VPP's format_ipsec_sa.
func AppendHexUint32Padded(tb *textbuf.Buffer, v uint32) {
	const digits = "0123456789abcdef"
	var buf [8]byte
	for i := 7; i >= 0; i-- {
		buf[i] = digits[v&0xf]
		v >>= 4
	}
	for _, b := range buf {
		tb.Byte(b)
	}
}

// VPPLineMatchesSPI reports whether the remainder of a `[N] ...` SA line matches spi.
func VPPLineMatchesSPI(after string, spi uint32) bool {
	var tb textbuf.Buffer
	tb.Str(" spi ").Uint32(spi).Str(" (0x")
	_, rest, ok := strings.Cut(after, tb.String())
	if !ok {
		return false
	}
	hexField, _, hasClose := strings.Cut(rest, ")")
	if !hasClose {
		return false
	}
	if hexField == "" {
		return false
	}
	parsed, err := strconv.ParseUint(hexField, 16, 32)
	if err != nil {
		return false
	}
	return parsed == uint64(spi)
}

// FindVPPSAIndexBySPI locates the VPP runtime SA index for spi in `show ipsec sa` output.
func FindVPPSAIndexBySPI(summary string, spi uint32) (string, error) {
	if spi == 0 {
		return "", errors.New("show ipsec sa lookup requires a non-zero SPI")
	}
	var label textbuf.Buffer
	label.Str("spi ").Uint32(spi).Str(" (0x")
	AppendHexUint32Padded(&label, spi)
	spiLabel := label.Byte(')').String()
	foundIndex := ""
	for line := range strings.SplitSeq(summary, "\n") {
		trimmed := strings.TrimSpace(line)
		rest, hasOpen := strings.CutPrefix(trimmed, "[")
		if !hasOpen {
			continue
		}
		indexField, after, hasClose := strings.Cut(rest, "]")
		if !hasClose {
			continue
		}
		if _, err := strconv.ParseUint(indexField, 10, 32); err != nil {
			continue
		}
		if !VPPLineMatchesSPI(after, spi) {
			continue
		}
		if foundIndex != "" {
			return "", errors.New(joined("show ipsec sa matched multiple SAs for ", spiLabel))
		}
		foundIndex = indexField
	}
	if foundIndex == "" {
		return "", errors.New(joined("show ipsec sa has no SA for ", spiLabel))
	}
	return foundIndex, nil
}

// VPPSAIndexes returns the VPP SA index N from each `[N] sa ...` line.
func VPPSAIndexes(summary string) []string {
	var indexes []string
	for line := range strings.Lines(summary) {
		if match := vppSALineRe.FindStringSubmatch(line); match != nil {
			indexes = append(indexes, match[1])
		}
	}
	return indexes
}

// SPDConflictFault returns a fault when `show doctor` reports an SPD interface conflict.
func SPDConflictFault(doctor string) string {
	for _, code := range SPDConflictCodes {
		if !strings.Contains(doctor, code) {
			continue
		}
		return joined("the IPsec rules of the new ze are not in force. VPP takes one SPD (the list of IPsec rules) for each interface, ",
			"and refuses the one of the new ze while ", WANVPPIf, " holds the SPD of the ze that was killed. ",
			"No IPsec tunnel comes up until VPP restarts. Ze reports ", code, ": ", DoctorMessage(doctor, code))
	}
	return ""
}

// DoctorMessage returns the finding message for code from `show doctor | json` output.
func DoctorMessage(doctor, code string) string {
	var answer any
	if err := json.Unmarshal([]byte(doctor), &answer); err != nil {
		return "(the answer of `show doctor` is no JSON)"
	}
	if message := findDoctorMessage(answer, code); message != "" {
		return message
	}
	return "(no message)"
}

func findDoctorMessage(node any, code string) string {
	switch value := node.(type) {
	case []any:
		for _, one := range value {
			if message := findDoctorMessage(one, code); message != "" {
				return message
			}
		}
	case map[string]any:
		if value["code"] == code {
			message, _ := value["message"].(string)
			return message
		}
		for _, one := range value {
			if message := findDoctorMessage(one, code); message != "" {
				return message
			}
		}
	}
	return ""
}

// NoSPDConflictFault judges that `show doctor` answered valid JSON and reported no conflict.
func NoSPDConflictFault(doctor string) string {
	if fault := SPDConflictFault(doctor); fault != "" {
		return fault
	}
	if !json.Valid([]byte(doctor)) {
		return "`show doctor` gave no JSON, so nobody knows whether ze reports a conflict"
	}
	return ""
}

// TunnelBackFault reads `show vpn ipsec` of a restarted ze and rejects reused SPIs.
func TunnelBackFault(old ShowSA, raw []byte) (ShowSA, string) {
	now, err := ParseShowJSON(raw, GWPeerName, false, 0)
	if err != nil {
		return ShowSA{}, err.Error()
	}
	if now.InboundSPI == old.InboundSPI {
		return ShowSA{}, "the new ze reports the inbound SA of the ze that was killed"
	}
	if now.OutboundSPI == old.OutboundSPI {
		return ShowSA{}, "the new ze reports the outbound SA of the ze that was killed"
	}
	return now, ""
}

// OneSPDFault checks `show ipsec all` holds one SPD bound solely to WANVPPIf.
func OneSPDFault(all string) string {
	var numbers, bindings []string
	bound := ""
	for line := range strings.Lines(all) {
		line = strings.TrimSpace(line)
		if head := VPPSPDHeadRe.FindStringSubmatch(line); head != nil {
			numbers = append(numbers, head[1])
			continue
		}
		if binding := VPPSPDBindingRe.FindStringSubmatch(line); binding != nil {
			bindings = append(bindings, line)
			if binding[2] == WANVPPIf {
				bound = binding[1]
			}
		}
	}
	if len(numbers) != 1 {
		return joined("VPP holds ", intString(len(numbers)), " SPDs (", strings.Join(numbers, ", "), "), want the one of ze")
	}
	if len(bindings) != 1 {
		return joined("VPP binds ", intString(len(bindings)), " interfaces to an SPD (", strings.Join(bindings, ", "), "), want ", WANVPPIf, " alone")
	}
	if bound != numbers[0] {
		return joined("VPP holds the SPD ", numbers[0], " and the binding ", bindings[0], ", want that SPD on ", WANVPPIf)
	}
	return ""
}

// TunnelSAsOnlyFault checks `show ipsec sa` holds the two SAs of tunnel and no other.
func TunnelSAsOnlyFault(summary string, tunnel *ShowSA) string {
	for _, spi := range []uint32{tunnel.OutboundSPI, tunnel.InboundSPI} {
		if _, err := FindVPPSAIndexBySPI(summary, spi); err != nil {
			return err.Error()
		}
	}
	if held := len(VPPSAIndexes(summary)); held != 2 {
		return joined("VPP holds ", intString(held), " SAs, want the two of the new tunnel: an SA of the ze that was killed is still there")
	}
	return ""
}
