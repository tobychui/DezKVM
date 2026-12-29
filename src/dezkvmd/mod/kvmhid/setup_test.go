package kvmhid

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid/fakechip"
)

func init() {
	chipRestartTime, setupPause, probeTime = 10*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond
}

func TestSetUpANewChip(t *testing.T) {
	t.Parallel()
	chip := fakechip.NewFactory()
	before, after, err := SetUpChip(chip.Open)
	if err != nil {
		t.Fatal(err)
	}
	if before.Baud != 9600 || before.Right || before.Mode != 0 || before.USBID != "1a86:e129" || before.Version != "1.1" || !before.Computer {
		t.Errorf("before: %+v", before)
	}
	if after.Baud != 115200 || !after.Right || after.Manufacturer != "imuslab" || after.Product != "DezKVM" {
		t.Errorf("after: %+v", after)
	}
	// Only the mode and the speed changed
	b, a := strings.Fields(before.Settings), strings.Fields(after.Settings)
	if len(b) != 50 || len(a) != 50 {
		t.Fatalf("%d and %d bytes", len(b), len(a))
	}
	for i := range b {
		if changed := b[i] != a[i]; changed != (i == 0 || i == 4 || i == 5 || i == 6) {
			t.Errorf("byte %d: %s, then %s", i, b[i], a[i])
		}
	}
}

func TestChipAtAnotherSpeed(t *testing.T) {
	t.Parallel()
	chip := fakechip.New()
	chip.SetBaud(19200)
	if s, err := ReadChip(chip.Open); err != nil || s.Baud != 19200 || s.Right {
		t.Fatalf("%+v %v", s, err)
	}
	if log := chip.Log(); len(log) != 0 {
		t.Errorf("reading did %v", log)
	}
	if _, after, err := SetUpChip(chip.Open); err != nil || after.Baud != 115200 || !after.Right {
		t.Errorf("%+v %v", after, err)
	}
}

func TestResetChip(t *testing.T) {
	t.Parallel()
	chip := fakechip.New()
	before, after, err := ResetChip(chip.Open)
	if err != nil || !before.Right || after.Baud != 9600 || after.StoredBaud != 9600 || after.Mode != 0 || after.Right || after.Product != "" {
		t.Errorf("%+v, then %+v, %v", before, after, err)
	}
}

// Some settings are only used after the chip had no power.
func TestChipThatHasToBeUnplugged(t *testing.T) {
	t.Parallel()
	chip := fakechip.NewFactory()
	chip.SetStubborn(true)
	_, after, err := SetUpChip(chip.Open)
	if err != nil || !after.Right || after.Baud != 9600 || after.StoredBaud != 115200 {
		t.Fatalf("%+v %v", after, err)
	}
	chip.Replug()
	if s, err := ReadChip(chip.Open); err != nil || s.Baud != 115200 {
		t.Errorf("%+v %v", s, err)
	}
}

func TestChipWithoutAnswer(t *testing.T) {
	t.Parallel()
	chip := fakechip.New()
	chip.SetDead(true)
	if s, err := ReadChip(chip.Open); err != nil || s != (ChipState{}) {
		t.Errorf("%+v %v", s, err)
	}
	if _, _, err := ResetChip(chip.Open); !errors.Is(err, ErrNoAnswer) {
		t.Error(err)
	}
	if log := chip.Log(); len(log) != 0 {
		t.Errorf("a silent chip got %v", log)
	}
	busy := errors.New("device busy")
	if _, err := ReadChip(func(int, time.Duration) (io.ReadWriteCloser, error) { return nil, busy }); !errors.Is(err, busy) {
		t.Error(err)
	}
}

// A chip whose settings cannot be read can still be reset.
func TestResetWithoutReading(t *testing.T) {
	t.Parallel()
	chip := fakechip.New()
	chip.SetFail(setupTries + 2) // of reading its settings, and both names
	if before, after, err := ResetChip(chip.Open); err != nil || before.Settings != "" || after.Baud != 9600 {
		t.Errorf("%+v, then %+v, %v", before, after, err)
	}
}

// Units set up before March 2026 kept mode 0 and work; with modes 1 and 3 the
// computer lacks the mouse or both.
func TestModes(t *testing.T) {
	t.Parallel()
	for mode, right := range map[byte]bool{0x80: true, 0x00: true, 0x82: true, 0x02: true, 0x81: false, 0x01: false, 0x03: false} {
		chip := fakechip.NewFactory()
		chip.SetBaud(workingBaudRate)
		chip.SetMode(mode)
		if s, err := ReadChip(chip.Open); err != nil || s.Right != right || s.Mode != int(mode&0x7F) {
			t.Errorf("mode %#x: %+v, %v", mode, s, err)
		}
	}
}

// A chip that refuses keeps what it has.
func TestChipThatRefuses(t *testing.T) {
	t.Parallel()
	chip := fakechip.NewFactory()
	c, err := findChip(chip.Open)
	if err != nil {
		t.Fatal(err)
	}
	chip.SetFail(setupTries)
	err = retry(func() error { return c.order(cmdSetDefaults) })
	c.Close()
	if err == nil || !strings.Contains(err.Error(), "0xE6") {
		t.Error(err)
	}
	chip.SetFail(1) // once is not a problem
	if _, after, err := SetUpChip(chip.Open); err != nil || !after.Right {
		t.Errorf("%+v %v", after, err)
	}
}
