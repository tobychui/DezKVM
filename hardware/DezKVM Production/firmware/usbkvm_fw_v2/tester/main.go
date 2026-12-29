package main

/*
	usbkvm_fw_v2 tester

	Checks that a DezKVM port unit running usbkvm_fw_v2 follows PROTOCOL.md.

	Usage:
		go run .                      # safe tests only, auto-detects the port
		go run . -port /dev/cu.usbmodemCH55x1
		go run . -atx                 # also press the ATX power/reset buttons
		go run . -usb                 # also switch the USB drive between sides
		go run . -bench 500           # number of PINGs for the latency test

	-atx really presses the buttons on the ATX header: only use it when the
	header is not connected to a computer you care about.
	-usb power-cycles the USB drive on the port unit.
*/

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	frameSync byte = 0xA5
	replyFlag byte = 0x80

	cmdPing           byte = 0x01
	cmdGetUUID        byte = 0x02
	cmdGetStatus      byte = 0x03
	cmdSetUSBSide     byte = 0x10
	cmdPulsePower     byte = 0x20
	cmdPulseReset     byte = 0x21
	cmdReleaseButtons byte = 0x22
	cmdSetLED         byte = 0x30

	statusOK         byte = 0x00
	statusUnknownCmd byte = 0x01
	statusBadArg     byte = 0x02
)

var (
	flagPort  = flag.String("port", "", "serial port of the AUX MCU (auto-detect if empty)")
	flagATX   = flag.Bool("atx", false, "run tests that press the ATX power/reset buttons")
	flagUSB   = flag.Bool("usb", false, "run tests that switch the USB mass storage side")
	flagBench = flag.Int("bench", 200, "number of PINGs in the latency test")
	flagV     = flag.Bool("v", false, "print every frame sent and received")

	uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

/* Protocol helpers */

func crc8(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&0x80 != 0 {
				crc = (crc << 1) ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func encodeFrame(cmd, seq byte, payload []byte) []byte {
	f := []byte{frameSync, byte(2 + len(payload)), cmd, seq}
	f = append(f, payload...)
	return append(f, crc8(f[1:]))
}

type reply struct {
	cmd     byte
	seq     byte
	status  byte
	payload []byte
}

type tester struct {
	p       *port
	seq     byte
	skipped int      // bytes discarded while looking for a frame
	notes   []string // details printed after the test result
}

func (t *tester) notef(format string, args ...interface{}) {
	t.notes = append(t.notes, strings.TrimRight(fmt.Sprintf(format, args...), "\n"))
}

func (t *tester) send(b []byte) error {
	if *flagV {
		fmt.Printf("      -> % X\n", b)
	}
	return t.p.write(b)
}

// readFrame returns the next valid frame, counting any bytes skipped before it
func (t *tester) readFrame(timeout time.Duration) (*reply, error) {
	deadline := time.Now().Add(timeout)
	for {
		b, err := t.p.readByte(deadline)
		if err != nil {
			return nil, err
		}
		if b != frameSync {
			t.skipped++
			continue
		}
		length, err := t.p.readByte(deadline)
		if err != nil {
			return nil, err
		}
		if length < 3 || length > 40 {
			t.skipped += 2
			continue
		}
		body := make([]byte, int(length)+1)
		for i := range body {
			if body[i], err = t.p.readByte(deadline); err != nil {
				return nil, fmt.Errorf("frame cut short: %w", err)
			}
		}
		raw := append([]byte{frameSync, length}, body...)
		if *flagV {
			fmt.Printf("      <- % X\n", raw)
		}
		if crc8(raw[1:len(raw)-1]) != body[len(body)-1] {
			return nil, fmt.Errorf("bad CRC in reply % X", raw)
		}
		return &reply{cmd: body[0], seq: body[1], status: body[2], payload: body[3 : len(body)-1]}, nil
	}
}

// request sends a command and returns the matching reply
func (t *tester) request(cmd byte, payload []byte, timeout time.Duration) (*reply, time.Duration, error) {
	t.seq++
	seq := t.seq
	start := time.Now()
	if err := t.send(encodeFrame(cmd, seq, payload)); err != nil {
		return nil, 0, err
	}
	r, err := t.readFrame(timeout)
	elapsed := time.Since(start)
	if err != nil {
		return nil, elapsed, err
	}
	if r.cmd != cmd|replyFlag || r.seq != seq {
		return nil, elapsed, fmt.Errorf("reply mismatch: got cmd 0x%02X seq %d, want cmd 0x%02X seq %d", r.cmd, r.seq, cmd|replyFlag, seq)
	}
	return r, elapsed, nil
}

// expectOK sends a command and checks for STATUS_OK
func (t *tester) expectOK(cmd byte, payload []byte) (*reply, error) {
	r, _, err := t.request(cmd, payload, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if r.status != statusOK {
		return nil, fmt.Errorf("cmd 0x%02X returned status 0x%02X", cmd, r.status)
	}
	return r, nil
}

// expectSilence checks that nothing arrives for d
func (t *tester) expectSilence(d time.Duration) error {
	if got := t.p.readAll(d, d+100*time.Millisecond); len(got) > 0 {
		return fmt.Errorf("expected no reply, got % X", got)
	}
	return nil
}

type status struct {
	flags      byte
	ledMode    byte
	resetCause byte
	uptime     uint32
}

func (s status) pwrBtn() bool        { return s.flags&0x08 != 0 }
func (s status) rstBtn() bool        { return s.flags&0x10 != 0 }
func (s status) hostConnected() bool { return s.flags&0x20 != 0 }
func (s status) usbRemote() bool     { return s.flags&0x04 != 0 }

func (s status) String() string {
	side := "KVM"
	if s.usbRemote() {
		side = "remote"
	}
	return fmt.Sprintf("pwrLED=%v hddLED=%v usb=%s pwrBtn=%v rstBtn=%v host=%v led=%d reset=%s uptime=%ds",
		s.flags&0x01 != 0, s.flags&0x02 != 0, side, s.pwrBtn(), s.rstBtn(), s.hostConnected(),
		s.ledMode, resetCauseName(s.resetCause), s.uptime)
}

func resetCauseName(c byte) string {
	switch c {
	case 0:
		return "software"
	case 1:
		return "power-on"
	case 2:
		return "watchdog"
	case 3:
		return "reset-pin"
	}
	return fmt.Sprintf("unknown(%d)", c)
}

func (t *tester) getStatus() (status, error) {
	r, err := t.expectOK(cmdGetStatus, nil)
	if err != nil {
		return status{}, err
	}
	if len(r.payload) != 7 {
		return status{}, fmt.Errorf("GET_STATUS payload is %d bytes, want 7", len(r.payload))
	}
	p := r.payload
	return status{
		flags: p[0], ledMode: p[1], resetCause: p[2],
		uptime: uint32(p[3])<<24 | uint32(p[4])<<16 | uint32(p[5])<<8 | uint32(p[6]),
	}, nil
}

func (t *tester) legacyUUID() (string, error) {
	t.p.drain(50 * time.Millisecond)
	if err := t.send([]byte{'u'}); err != nil {
		return "", err
	}
	got := t.p.readAll(150*time.Millisecond, time.Second)
	if len(got) != 38 || got[0] != 0x25 || got[1] != 0x62 {
		return "", fmt.Errorf("legacy reply is % X, want 25 62 + 36 UUID bytes", got)
	}
	return string(got[2:]), nil
}

func (t *tester) reopen(pause time.Duration) error {
	t.p.close()
	time.Sleep(pause)
	p, err := openPort(t.p.name)
	if err != nil {
		return err
	}
	t.p = p
	time.Sleep(50 * time.Millisecond) // let the MCU see DTR again
	return nil
}

/* Test runner */

type badArgCase struct {
	name    string
	cmd     byte
	payload []byte
}

type testCase struct {
	name string
	need *bool // run only when this flag is set
	run  func(t *tester) error
}

var (
	uuidFromLegacy string
	hasATX         bool
	firstStatus    status
)

func tests() []testCase {
	return []testCase{
		{"legacy 'u' discovery reply", nil, func(t *tester) error {
			u, err := t.legacyUUID()
			if err != nil {
				return err
			}
			if !uuidPattern.MatchString(u) {
				return fmt.Errorf("invalid UUID %q", u)
			}
			if u[0] != '1' {
				return fmt.Errorf("UUID %q does not start with category '1' (KVM port)", u)
			}
			uuidFromLegacy = u
			return nil
		}},
		{"PING returns protocol v2", nil, func(t *tester) error {
			r, err := t.expectOK(cmdPing, nil)
			if err != nil {
				return err
			}
			if len(r.payload) != 4 {
				return fmt.Errorf("PING payload is %d bytes, want 4", len(r.payload))
			}
			if r.payload[0] != 0x02 {
				return fmt.Errorf("protocol version %d, want 2", r.payload[0])
			}
			hasATX = r.payload[3]&0x01 != 0
			t.notef("firmware v%d.%d, ATX control: %v\n", r.payload[1], r.payload[2], hasATX)
			return nil
		}},
		{"GET_UUID matches legacy UUID", nil, func(t *tester) error {
			r, err := t.expectOK(cmdGetUUID, nil)
			if err != nil {
				return err
			}
			if string(r.payload) != uuidFromLegacy {
				return fmt.Errorf("GET_UUID %q != legacy %q", r.payload, uuidFromLegacy)
			}
			t.notef("UUID %s\n", r.payload)
			return nil
		}},
		{"GET_STATUS reports host connected", nil, func(t *tester) error {
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			firstStatus = s
			t.notef("%s\n", s)
			if !s.hostConnected() {
				return fmt.Errorf("host-connected flag is not set while the port is open")
			}
			if s.pwrBtn() || s.rstBtn() {
				return fmt.Errorf("an ATX button is pressed at start")
			}
			return nil
		}},
		{"SEQ is echoed for every value", nil, func(t *tester) error {
			for _, seq := range []byte{0x00, 0x01, 0x7F, 0x80, 0xA5, 0xFE, 0xFF} {
				t.seq = seq - 1
				if _, err := t.expectOK(cmdPing, nil); err != nil {
					return fmt.Errorf("seq 0x%02X: %w", seq, err)
				}
			}
			return nil
		}},
		{"unknown command returns UNKNOWN_CMD", nil, func(t *tester) error {
			r, _, err := t.request(0x7E, nil, 500*time.Millisecond)
			if err != nil {
				return err
			}
			if r.status != statusUnknownCmd || len(r.payload) != 0 {
				return fmt.Errorf("got status 0x%02X payload % X", r.status, r.payload)
			}
			return nil
		}},
		{"bad arguments return BAD_ARG", nil, func(t *tester) error {
			cases := []badArgCase{
				{"SET_LED mode 9", cmdSetLED, []byte{9}},
				{"SET_LED no payload", cmdSetLED, nil},
				{"SET_LED 2 bytes", cmdSetLED, []byte{1, 1}},
				{"SET_USB_SIDE 5", cmdSetUSBSide, []byte{5}},
				{"SET_USB_SIDE no payload", cmdSetUSBSide, nil},
			}
			if hasATX {
				cases = append(cases,
					badArgCase{"PULSE_POWER 1 byte", cmdPulsePower, []byte{1}},
					badArgCase{"PULSE_POWER 20000ms", cmdPulsePower, []byte{0x4E, 0x20}},
					badArgCase{"PULSE_RESET 10001ms", cmdPulseReset, []byte{0x27, 0x11}},
				)
			}
			for _, c := range cases {
				r, _, err := t.request(c.cmd, c.payload, 500*time.Millisecond)
				if err != nil {
					return fmt.Errorf("%s: %w", c.name, err)
				}
				if r.status != statusBadArg {
					return fmt.Errorf("%s: status 0x%02X, want BAD_ARG", c.name, r.status)
				}
			}
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			if s.pwrBtn() || s.rstBtn() {
				return fmt.Errorf("a rejected PULSE still pressed a button")
			}
			return nil
		}},
		{"bad CRC is dropped silently", nil, func(t *tester) error {
			f := encodeFrame(cmdPing, 0x42, nil)
			f[len(f)-1] ^= 0xFF
			if err := t.send(f); err != nil {
				return err
			}
			if err := t.expectSilence(300 * time.Millisecond); err != nil {
				return err
			}
			_, err := t.expectOK(cmdPing, nil)
			return err
		}},
		{"invalid LEN is ignored", nil, func(t *tester) error {
			for _, f := range [][]byte{{frameSync, 0x01}, {frameSync, 41}, {frameSync, 0x00}} {
				if err := t.send(f); err != nil {
					return err
				}
				if err := t.expectSilence(100 * time.Millisecond); err != nil {
					return fmt.Errorf("after % X: %w", f, err)
				}
			}
			_, err := t.expectOK(cmdPing, nil)
			return err
		}},
		{"partial frame is dropped after 50ms", nil, func(t *tester) error {
			if err := t.send([]byte{frameSync, 0x05, cmdPing}); err != nil {
				return err
			}
			time.Sleep(120 * time.Millisecond)
			_, err := t.expectOK(cmdPing, nil)
			return err
		}},
		{"junk before a frame is skipped", nil, func(t *tester) error {
			junk := make([]byte, 200)
			for i := range junk {
				for {
					junk[i] = byte(rand.Intn(256))
					if junk[i] != frameSync && junk[i] != 'u' {
						break
					}
				}
			}
			if err := t.send(junk); err != nil {
				return err
			}
			t.skipped = 0
			if _, err := t.expectOK(cmdPing, nil); err != nil {
				return err
			}
			if t.skipped != 0 {
				return fmt.Errorf("MCU sent %d stray bytes in reply to junk", t.skipped)
			}
			return nil
		}},
		{"pipelined frames get replies in order", nil, func(t *tester) error {
			var batch []byte
			cmds := []byte{cmdPing, cmdGetStatus, cmdGetUUID, cmdPing}
			base := t.seq
			for i, c := range cmds {
				batch = append(batch, encodeFrame(c, base+byte(i)+1, nil)...)
			}
			t.seq = base + byte(len(cmds))
			if err := t.send(batch); err != nil {
				return err
			}
			for i, c := range cmds {
				r, err := t.readFrame(time.Second)
				if err != nil {
					return fmt.Errorf("reply %d: %w", i, err)
				}
				if r.cmd != c|replyFlag || r.seq != base+byte(i)+1 || r.status != statusOK {
					return fmt.Errorf("reply %d: cmd 0x%02X seq %d status 0x%02X", i, r.cmd, r.seq, r.status)
				}
			}
			return nil
		}},
		{"legacy 'u' between frames", nil, func(t *tester) error {
			t.seq++
			s1 := t.seq
			t.seq++
			s2 := t.seq
			batch := encodeFrame(cmdPing, s1, nil)
			batch = append(batch, 'u')
			batch = append(batch, encodeFrame(cmdGetStatus, s2, nil)...)
			if err := t.send(batch); err != nil {
				return err
			}
			got := t.p.readAll(150*time.Millisecond, 2*time.Second)
			// PING reply (10) + legacy UUID (38) + GET_STATUS reply (13)
			want := encodeReplyLen(4) + 38 + encodeReplyLen(7)
			if len(got) != want {
				return fmt.Errorf("got %d bytes, want %d: % X", len(got), want, got)
			}
			legacy := got[encodeReplyLen(4) : encodeReplyLen(4)+38]
			if legacy[0] != 0x25 || legacy[1] != 0x62 || string(legacy[2:]) != uuidFromLegacy {
				return fmt.Errorf("legacy reply in the middle is wrong: % X", legacy)
			}
			return nil
		}},
		{"SET_LED modes are reflected in GET_STATUS", nil, func(t *tester) error {
			for _, mode := range []byte{0, 1, 3, 2} {
				if _, err := t.expectOK(cmdSetLED, []byte{mode}); err != nil {
					return err
				}
				s, err := t.getStatus()
				if err != nil {
					return err
				}
				if s.ledMode != mode {
					return fmt.Errorf("set LED mode %d, status says %d", mode, s.ledMode)
				}
			}
			return nil
		}},
		{"SET_USB_SIDE to the current side is a no-op", nil, func(t *tester) error {
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			side := byte(0)
			if s.usbRemote() {
				side = 1
			}
			r, elapsed, err := t.request(cmdSetUSBSide, []byte{side}, time.Second)
			if err != nil {
				return err
			}
			if r.status != statusOK || len(r.payload) != 1 || r.payload[0] != side {
				return fmt.Errorf("status 0x%02X payload % X", r.status, r.payload)
			}
			if elapsed > 60*time.Millisecond {
				return fmt.Errorf("took %v, a no-op should not power-cycle the drive", elapsed)
			}
			return nil
		}},
		{"closing the port resets LED to slow blink", nil, func(t *tester) error {
			if _, err := t.expectOK(cmdSetLED, []byte{3}); err != nil {
				return err
			}
			if err := t.reopen(300 * time.Millisecond); err != nil {
				return err
			}
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			if s.ledMode != 2 {
				return fmt.Errorf("LED mode is %d after reconnect, want 2 (slow blink)", s.ledMode)
			}
			if !s.hostConnected() {
				return fmt.Errorf("host-connected flag not set after reopen")
			}
			return nil
		}},
		{"closing the port mid-frame does not wedge the MCU", nil, func(t *tester) error {
			// What happens when dezkvmd is killed while sending a command
			if err := t.send([]byte{frameSync, 0x05, cmdPing, 0x01}); err != nil {
				return err
			}
			if err := t.reopen(0); err != nil {
				return err
			}
			_, err := t.expectOK(cmdPing, nil)
			return err
		}},
		{"20 open/close cycles with a request each", nil, func(t *tester) error {
			var slowest time.Duration
			for i := 0; i < 20; i++ {
				start := time.Now()
				if err := t.reopen(20 * time.Millisecond); err != nil {
					return fmt.Errorf("cycle %d: %w", i+1, err)
				}
				if _, err := t.getStatus(); err != nil {
					return fmt.Errorf("cycle %d: %w", i+1, err)
				}
				if d := time.Since(start); d > slowest {
					slowest = d
				}
			}
			t.notef("slowest reopen + GET_STATUS: %v", slowest.Round(time.Millisecond))
			return nil
		}},
		{"PING latency and reliability", nil, func(t *tester) error {
			var lat []time.Duration
			for i := 0; i < *flagBench; i++ {
				r, elapsed, err := t.request(cmdPing, nil, 500*time.Millisecond)
				if err != nil {
					return fmt.Errorf("PING %d/%d: %w", i+1, *flagBench, err)
				}
				if r.status != statusOK {
					return fmt.Errorf("PING %d: status 0x%02X", i+1, r.status)
				}
				lat = append(lat, elapsed)
			}
			sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
			var sum time.Duration
			for _, l := range lat {
				sum += l
			}
			t.notef("%d PINGs: avg %v, p50 %v, p99 %v, max %v\n", len(lat),
				(sum / time.Duration(len(lat))).Round(time.Microsecond),
				lat[len(lat)/2].Round(time.Microsecond),
				lat[len(lat)*99/100].Round(time.Microsecond),
				lat[len(lat)-1].Round(time.Microsecond))
			return nil
		}},

		/* ATX tests, these really press the buttons */
		{"PULSE_POWER presses and self-releases", flagATX, func(t *tester) error {
			return t.pulseTest(cmdPulsePower, func(s status) bool { return s.pwrBtn() })
		}},
		{"PULSE_RESET presses and self-releases", flagATX, func(t *tester) error {
			return t.pulseTest(cmdPulseReset, func(s status) bool { return s.rstBtn() })
		}},
		{"RELEASE_BUTTONS ends a long press", flagATX, func(t *tester) error {
			if _, err := t.expectOK(cmdPulseReset, []byte{0x13, 0x88}); err != nil { // 5000ms
				return err
			}
			if _, err := t.expectOK(cmdReleaseButtons, nil); err != nil {
				return err
			}
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			if s.rstBtn() {
				return fmt.Errorf("reset button still pressed after RELEASE_BUTTONS")
			}
			return nil
		}},
		{"closing the port releases a held button", flagATX, func(t *tester) error {
			if _, err := t.expectOK(cmdPulseReset, []byte{0x13, 0x88}); err != nil { // 5000ms
				return err
			}
			if err := t.reopen(300 * time.Millisecond); err != nil {
				return err
			}
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			if s.rstBtn() {
				return fmt.Errorf("reset button still pressed after the host disconnected")
			}
			return nil
		}},

		/* USB switch test, power-cycles the drive */
		{"SET_USB_SIDE switches and switches back", flagUSB, func(t *tester) error {
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			orig := byte(0)
			if s.usbRemote() {
				orig = 1
			}
			for _, side := range []byte{1 - orig, orig} {
				r, elapsed, err := t.request(cmdSetUSBSide, []byte{side}, 2*time.Second)
				if err != nil {
					return err
				}
				if r.status != statusOK || r.payload[0] != side {
					return fmt.Errorf("switch to %d: status 0x%02X payload % X", side, r.status, r.payload)
				}
				s, err := t.getStatus()
				if err != nil {
					return err
				}
				if s.usbRemote() != (side == 1) {
					return fmt.Errorf("status does not show side %d after switch", side)
				}
				t.notef("switched to side %d in %v\n", side, elapsed.Round(time.Millisecond))
				time.Sleep(time.Second)
			}
			return nil
		}},

		{"MCU did not restart during the tests", nil, func(t *tester) error {
			s, err := t.getStatus()
			if err != nil {
				return err
			}
			t.notef("%s\n", s)
			if s.uptime < firstStatus.uptime {
				return fmt.Errorf("uptime went from %ds to %ds, the MCU restarted (reset cause %s)",
					firstStatus.uptime, s.uptime, resetCauseName(s.resetCause))
			}
			return nil
		}},
	}
}

func encodeReplyLen(payloadLen int) int {
	return 1 + 1 + 3 + payloadLen + 1 // SYNC LEN CMD SEQ STATUS payload CRC
}

// pulseTest presses a button for 300ms and checks it is held then released
func (t *tester) pulseTest(cmd byte, pressed func(status) bool) error {
	if !hasATX {
		return fmt.Errorf("firmware reports no ATX control")
	}
	start := time.Now()
	if _, err := t.expectOK(cmd, []byte{0x01, 0x2C}); err != nil { // 300ms
		return err
	}
	s, err := t.getStatus()
	if err != nil {
		return err
	}
	if !pressed(s) {
		return fmt.Errorf("button not pressed right after PULSE")
	}
	var releasedAt time.Duration
	for time.Since(start) < 2*time.Second {
		s, err = t.getStatus()
		if err != nil {
			return err
		}
		if !pressed(s) {
			releasedAt = time.Since(start)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if releasedAt == 0 {
		return fmt.Errorf("button still pressed 2s after a 300ms PULSE")
	}
	t.notef("released after %v (requested 300ms)\n", releasedAt.Round(time.Millisecond))
	if releasedAt < 280*time.Millisecond || releasedAt > 450*time.Millisecond {
		return fmt.Errorf("release timing off: %v", releasedAt)
	}
	return nil
}

func findPort() (string, error) {
	matches, _ := filepath.Glob(defaultPortGlob())
	for _, m := range matches {
		p, err := openPort(m)
		if err != nil {
			continue
		}
		t := &tester{p: p}
		u, err := t.legacyUUID()
		p.close()
		if err == nil && strings.HasPrefix(u, "1") {
			return m, nil
		}
	}
	return "", fmt.Errorf("no KVM port unit found among %v", matches)
}

func main() {
	flag.Parse()
	name := *flagPort
	if name == "" {
		var err error
		if name, err = findPort(); err != nil {
			fmt.Println(err)
			os.Exit(2)
		}
	}
	p, err := openPort(name)
	if err != nil {
		fmt.Println(err)
		os.Exit(2)
	}
	if n := p.drain(200 * time.Millisecond); n > 0 {
		fmt.Printf("Discarded %d stale bytes on open\n", n)
	}
	t := &tester{p: p}
	fmt.Printf("Testing %s\n\n", name)

	pass, fail, skip := 0, 0, 0
	for _, tc := range tests() {
		if tc.need != nil && !*tc.need {
			fmt.Printf("SKIP  %s\n", tc.name)
			skip++
			continue
		}
		t.p.drain(30 * time.Millisecond)
		t.notes = nil
		start := time.Now()
		err := tc.run(t)
		if err != nil {
			fmt.Printf("FAIL  %s (%v)\n      %v\n", tc.name, time.Since(start).Round(time.Millisecond), err)
			fail++
		} else {
			fmt.Printf("PASS  %s (%v)\n", tc.name, time.Since(start).Round(time.Millisecond))
			pass++
		}
		for _, n := range t.notes {
			fmt.Printf("      %s\n", n)
		}
	}
	t.p.close()

	fmt.Printf("\n%d passed, %d failed, %d skipped\n", pass, fail, skip)
	if fail > 0 {
		os.Exit(1)
	}
}
