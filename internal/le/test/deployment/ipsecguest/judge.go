// Design: docs/architecture/testing/interop.md -- a restart of ze beside a VPP in its systemd unit
// Overview: tunnel.go -- the tunnel in the guest
// Related: parse.go -- WireTraffic, which counts the packets
package ipsecguest

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ze-software/ze/internal/core/textbuf"
)

const (
	// guestControlGapMax is the longest time without a control packet while no ze runs. One is
	// sent every 0.1 s, and a busy guest holds them back.
	guestControlGapMax = 2 * time.Second

	// guestClearShown bounds the clear packets that a fault shows one by one.
	guestClearShown = 20

	nanosecondDigits = 9
)

// GuestRestart is the three moments of one restart of ze, by the clock of the guest, which the
// capture has too. A moment that nobody saw is zero.
type GuestRestart struct {
	Asked   time.Time
	Gone    time.Time
	Started time.Time
}

// ParseGuestRestart reads `asked=`, `gone=`, and `started=` unix-second timestamps.
func ParseGuestRestart(text string) (GuestRestart, error) {
	var at GuestRestart
	moments := map[string]*time.Time{"asked": &at.Asked, "gone": &at.Gone, "started": &at.Started}
	for line := range strings.Lines(text) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		moment, known := moments[name]
		if !known {
			continue
		}
		when, err := parseGuestTime(value)
		if err != nil {
			return at, err
		}
		*moment = when
	}
	if at.Asked.IsZero() {
		return at, errors.New("nobody asked ze to end")
	}
	if at.Gone.IsZero() {
		return at, errors.New("the process of ze did not end")
	}
	if at.Started.IsZero() {
		return at, errors.New("systemd did not start ze again")
	}
	return at, nil
}

func parseGuestTime(text string) (time.Time, error) {
	whole, fraction, _ := strings.Cut(text, ".")
	seconds, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the time %q: %w", text, err)
	}
	if len(fraction) > nanosecondDigits {
		return time.Time{}, fmt.Errorf("the time %q is finer than a nanosecond", text)
	}
	nanoseconds, err := strconv.ParseInt(fraction+strings.Repeat("0", nanosecondDigits-len(fraction)), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the time %q: %w", text, err)
	}
	return time.Unix(seconds, nanoseconds), nil
}

type guestWire struct {
	all                    WireTraffic
	before, without, after WireTraffic
	clearLines             []string
	controlOut, controlIn  int
	controlGap             time.Duration
}

func readGuestWire(capture string, at *GuestRestart) (*guestWire, error) {
	wire := &guestWire{}
	lastControl := at.Gone
	for line := range strings.Lines(capture) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		stamp, packet, _ := strings.Cut(line, " ")
		when, err := parseGuestTime(stamp)
		if err != nil {
			return nil, fmt.Errorf("the capture holds a line without a time: %w", err)
		}
		withoutZe := when.After(at.Gone) && when.Before(at.Started)
		out, in := ControlPacket(packet)
		if out {
			if withoutZe {
				wire.controlOut++
				wire.controlGap = max(wire.controlGap, when.Sub(lastControl))
				lastControl = when
			}
			continue
		}
		if in {
			if withoutZe {
				wire.controlIn++
			}
			continue
		}
		counted := wire.all.ClearOut + wire.all.ClearIn
		wire.all.Add(packet)
		if wire.all.ClearOut+wire.all.ClearIn > counted {
			wire.clearLines = append(wire.clearLines, sinceCommand(at, when)+" "+packet)
		}
		if when.Before(at.Asked) {
			wire.before.Add(packet)
		}
		if withoutZe {
			wire.without.Add(packet)
		}
		if when.After(at.Started) {
			wire.after.Add(packet)
		}
	}
	wire.controlGap = max(wire.controlGap, at.Started.Sub(lastControl))
	return wire, nil
}

func sinceCommand(at *GuestRestart, when time.Time) string {
	var tb textbuf.Buffer
	since := when.Sub(at.Asked).Round(time.Millisecond)
	if since >= 0 {
		tb.Byte('+')
	}
	return tb.Str(since.String()).String()
}

// WireFault judges ReadCapture output from before the restart to its end.
func (t *GuestTunnel) WireFault(capture string, at *GuestRestart, back bool) (fault, seen string) {
	wire, err := readGuestWire(capture, at)
	if err != nil {
		return err.Error(), ""
	}
	seen = wire.describe(at)
	if leaked := len(wire.clearLines); leaked > 0 {
		var tb textbuf.Buffer
		tb.Str("cleartext on the cable: ").Int(int64(wire.all.ClearOut)).Str(" packets from VPP and ").Int(int64(wire.all.ClearIn)).
			Str(" to VPP, the first ").Str(firstWord(wire.clearLines[0])).Str(" and the last ").Str(firstWord(wire.clearLines[leaked-1])).
			Str(" after the command:\n").Str(strings.Join(wire.clearLines[:min(leaked, guestClearShown)], "\n"))
		return tb.String(), seen
	}
	if at.Started.IsZero() {
		return "", seen
	}
	faults := []string{espFault("before the command", &wire.before), controlFault(wire)}
	if back {
		faults = append(faults, espFault("after the start of the next ze", &wire.after))
	}
	return FirstFault(faults...), seen
}

func firstWord(line string) string {
	word, _, _ := strings.Cut(line, " ")
	return word
}

func espFault(when string, wire *WireTraffic) string {
	if min(wire.ESPOut, wire.ESPIn) >= Burst {
		return ""
	}
	var tb textbuf.Buffer
	return tb.Str("the lab: the cable carried ").Int(int64(wire.ESPOut)).Str(" ESP packets from VPP and ").Int(int64(wire.ESPIn)).
		Str(" to VPP ").Str(when).Str(", want at least ").Int(Burst).Str(" each way").String()
}

func controlFault(wire *guestWire) string {
	var tb textbuf.Buffer
	tb.Str("the check proves nothing: while no ze ran, the capture shows ").Int(int64(wire.controlOut)).
		Str(" packets that VPP sent in the clear on purpose and ").Int(int64(wire.controlIn)).
		Str(" answers, with up to ").Str(wire.controlGap.Round(time.Millisecond).String()).Str(" between two of VPP. ")
	if min(wire.controlOut, wire.controlIn) < Burst {
		return tb.Str("Want at least ").Int(Burst).Str(" each way, or a leak would be missed too").String()
	}
	if wire.controlGap > guestControlGapMax {
		return tb.Str("Want at most ").Str(guestControlGapMax.String()).Str(", or a leak in that time would be missed too").String()
	}
	return ""
}

func (w *guestWire) describe(at *GuestRestart) string {
	var tb textbuf.Buffer
	tb.Str("clear packets of a protected network: ").Int(int64(len(w.clearLines)))
	if at.Started.IsZero() {
		return tb.String()
	}
	return tb.Str(". ze was gone ").Str(sinceCommand(at, at.Gone)).Str(" after the command, and the next one started ").
		Str(sinceCommand(at, at.Started)).Str(" after it. Between both the cable carried ").
		Int(int64(w.without.ESPOut)).Str(" ESP packets from VPP and ").Int(int64(w.without.ESPIn)).Str(" to VPP, and ").
		Int(int64(w.controlOut)).Str(" control packets in the clear with ").Int(int64(w.controlIn)).
		Str(" answers, never more than ").Str(w.controlGap.Round(time.Millisecond).String()).Str(" apart").String()
}
