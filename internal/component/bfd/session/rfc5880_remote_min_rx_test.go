package session

import (
	"testing"
	"time"

	"github.com/ze-software/ze/internal/component/bfd/packet"
)

func TestRemoteMinRxZeroSuppressesPeriodicTxAndResumes(t *testing.T) {
	clk := newFakeClock()
	m, _ := newMachine(t, clk)

	c := recv(packet.StateDown, 0)
	c.RequiredMinRxInterval = 0
	if err := m.Receive(c); err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if got := m.NextTxDeadline(); !got.IsZero() {
		t.Fatalf("NextTxDeadline with RemoteMinRxInterval=0 = %v, want zero", got)
	}

	m.AdvanceTxWithJitter(clk.Now(), 0)
	if got := m.NextTxDeadline(); !got.IsZero() {
		t.Fatalf("NextTxDeadline after AdvanceTxWithJitter with RemoteMinRxInterval=0 = %v, want zero", got)
	}

	c.RequiredMinRxInterval = 100_000
	if err := m.Receive(c); err != nil {
		t.Fatalf("Receive nonzero: %v", err)
	}
	if got := m.NextTxDeadline(); got.IsZero() {
		t.Fatal("NextTxDeadline remained zero after RemoteMinRxInterval became nonzero")
	}
}

func TestDetectionExpiryResetsRemoteMinRxInterval(t *testing.T) {
	t.Run("Up to Down", func(t *testing.T) {
		clk := newFakeClock()
		m, _ := newMachine(t, clk)

		initPkt := recv(packet.StateInit, peerLearnedDiscr)
		initPkt.RequiredMinRxInterval = 2_500_000
		if err := m.Receive(initPkt); err != nil {
			t.Fatalf("Receive Init: %v", err)
		}
		if m.State() != packet.StateUp {
			t.Fatalf("State = %s, want Up", m.State())
		}
		m.AdvanceTxWithJitter(clk.Now(), 0)

		clk.advance(m.DetectionInterval() + time.Millisecond)
		if !m.CheckDetection(clk.Now()) {
			t.Fatal("CheckDetection did not fire after DetectionInterval")
		}
		if got := m.RemoteMinRxInterval(); got != time.Microsecond {
			t.Fatalf("RemoteMinRxInterval after timeout = %v, want 1us", got)
		}
		wantTx := time.Duration(SlowStartIntervalUs) * time.Microsecond
		if got := m.TransmitInterval(); got != wantTx {
			t.Fatalf("TransmitInterval after timeout = %v, want %v", got, wantTx)
		}
	})

	t.Run("Down stays Down with RemoteMinRxInterval=0 before timeout", func(t *testing.T) {
		clk := newFakeClock()
		m, _ := newMachine(t, clk)

		downPkt := recv(packet.StateDown, 0)
		downPkt.State = packet.StateAdminDown
		downPkt.RequiredMinRxInterval = 0
		if err := m.Receive(downPkt); err != nil {
			t.Fatalf("Receive AdminDown: %v", err)
		}
		if m.State() != packet.StateDown {
			t.Fatalf("State = %s, want Down", m.State())
		}
		if !m.NextTxDeadline().IsZero() {
			t.Fatalf("expected suppressed TX while RemoteMinRxInterval=0, got %v", m.NextTxDeadline())
		}

		clk.advance(m.DetectionInterval() + time.Millisecond)
		if m.CheckDetection(clk.Now()) {
			t.Fatal("CheckDetection reported state change from Down")
		}
		if got := m.RemoteMinRxInterval(); got != time.Microsecond {
			t.Fatalf("RemoteMinRxInterval after timeout in Down = %v, want 1us", got)
		}
		if m.NextTxDeadline().IsZero() {
			t.Fatal("NextTxDeadline stayed zero after Detection Time reset RemoteMinRxInterval to 1")
		}
	})
}
