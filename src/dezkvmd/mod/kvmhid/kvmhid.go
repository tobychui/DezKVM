package kvmhid

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	tserial "github.com/tarm/serial"
)

func NewHIDController(config *Config) *Controller {
	// Initialize the HID state with default values
	defaultHidState := HIDState{
		Modkey:          0x00,
		KeyboardButtons: [6]uint8{0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		Leds:            0x00,
		MouseButtons:    0x00, // No mouse buttons pressed
		MouseX:          0,
		MouseY:          0,
	}

	return &Controller{
		Config:            config,
		serialRunning:     false,
		hidState:          defaultHidState,
		writeQueue:        make(chan []byte, 32),
		incomingDataQueue: make(chan []byte, 1024),
		closed:            make(chan struct{}),
		lastActivityTime:  time.Now(),
	}
}

const (
	// hidReplyTimeout is how long to wait for the CH9329 to acknowledge a
	// keyboard or mouse report. A report takes ~2ms at 115200 and ~25ms at 9600.
	hidReplyTimeout = 150 * time.Millisecond
	// hidConfigReplyTimeout is used for configuration commands with large replies
	hidConfigReplyTimeout = 1 * time.Second
	// fallbackBaudRate is the factory default baud rate of the CH9329
	fallbackBaudRate = 9600
)

// Connect opens the serial port and starts reading from it
func (c *Controller) Connect() error {
	// Make sure the CH9329 actually answers at the configured baud rate.
	// A newly soldered chip still runs at its factory default of 9600 baud,
	// in which case every command would time out.
	open := SerialPort(c.Config.PortName)
	answers := func(baud int) bool { ok, _ := probe(open, baud); return ok }
	if !answers(c.Config.BaudRate) {
		if c.Config.BaudRate != fallbackBaudRate && answers(fallbackBaudRate) {
			log.Printf("Warning: CH9329 on %s answers at %d baud instead of %d. Using %d baud for now. Set the chip up for %d baud in the developer settings, or with ./configure_chip.sh\n",
				c.Config.PortName, fallbackBaudRate, c.Config.BaudRate, fallbackBaudRate, c.Config.BaudRate)
			c.Config.BaudRate = fallbackBaudRate
		} else {
			log.Printf("Warning: CH9329 on %s did not answer at %d or %d baud, keyboard and mouse will not work until it does (is the remote computer's USB port powered?)\n",
				c.Config.PortName, c.Config.BaudRate, fallbackBaudRate)
		}
	}

	// Open the serial port
	port, err := open(c.Config.BaudRate, readTimeout)
	if err != nil {
		return err
	}
	c.Attach(port)

	// Not all remote machines are on at the time of hid initiation
	// we can safely ignore the error here
	c.ChipSoftReset()

	return nil
}

// Attach uses a serial port that is already open.
func (c *Controller) Attach(port io.ReadWriteCloser) {
	c.serialPort = port
	c.serialRunning = true
	go c.readLoop(port)
	go c.writeLoop(port)
}

const (
	readTimeout = 500 * time.Millisecond
	// A port whose device is gone reports "no data" at once instead of after
	// readTimeout. That many times in a row means the device is lost.
	maxInstantReads = 10
)

// readLoop reads from the serial port until it is closed or the device is lost.
func (c *Controller) readLoop(port io.Reader) {
	buf := make([]byte, 1024)
	instantReads := 0
	for {
		start := time.Now()
		n, err := port.Read(buf)
		if n > 0 {
			instantReads = 0
			// Copy the data, buf is reused by the next read
			data := append([]byte(nil), buf[:n]...)
			select {
			case c.incomingDataQueue <- data:
			case <-c.closed:
				return
			}
			continue
		}
		select {
		case <-c.closed:
			return
		default:
		}
		if err != nil && err != io.EOF {
			c.fail(fmt.Errorf("reading from the keyboard chip: %w", err))
			return
		}
		if time.Since(start) > readTimeout/2 {
			instantReads = 0 // nothing arrived, that is normal
			continue
		}
		if instantReads++; instantReads >= maxInstantReads {
			c.fail(errors.New("the keyboard chip was disconnected"))
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// writeLoop writes the queued packets until the port is closed or the device
// is lost.
func (c *Controller) writeLoop(port io.Writer) {
	for {
		select {
		case <-c.closed:
			return
		case data := <-c.writeQueue:
			if _, err := port.Write(data); err != nil {
				c.fail(fmt.Errorf("writing to the keyboard chip: %w", err))
				return
			}
		}
	}
}

// fail ends the controller. Only the first error counts.
func (c *Controller) fail(err error) {
	c.closeOnce.Do(func() {
		c.err = err
		close(c.closed)
	})
}

// Done is closed when the controller stopped working, either because the
// device was lost (see Err) or because of Close.
func (c *Controller) Done() <-chan struct{} { return c.closed }

// Err tells why the controller stopped. It is nil after Close, and must only
// be called once Done is closed.
func (c *Controller) Err() error { return c.err }

func (c *Controller) Send(data []byte) error {
	if !c.serialRunning {
		return fmt.Errorf("serial port is not running")
	}
	select {
	case <-c.closed:
		return fmt.Errorf("the keyboard chip is disconnected")
	default:
	}
	select {
	case c.writeQueue <- data:
		return nil
	case <-time.After(30 * time.Millisecond):
		return fmt.Errorf("timeout waiting to send data")
	}
}

func (c *Controller) ClearReadQueue() {
	// Clear the incoming data queue
	for len(c.incomingDataQueue) > 0 {
		<-c.incomingDataQueue
	}
}

// transact sends a packet and waits for the reply to cmdByte. Transactions are
// serialized so concurrent senders (websocket handler, mouse jiggler) never
// read each other's replies.
func (c *Controller) transact(packet []byte, cmdByte byte, timeout time.Duration) ([]byte, error) {
	c.txMu.Lock()
	defer c.txMu.Unlock()

	// Drop replies that arrived after an earlier command timed out
	c.ClearReadQueue()
	if err := c.Send(packet); err != nil {
		return nil, err
	}
	return c.waitForReply(cmdByte, timeout)
}

// waitForReply waits for the reply to cmdByte, skipping any reply that
// belongs to an earlier command
func (c *Controller) waitForReply(cmdByte byte, timeout time.Duration) ([]byte, error) {
	succReplyByte := cmdByte | 0x80
	errorReplyByte := cmdByte | 0xC0
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var buf []byte
	for {
		select {
		case data := <-c.incomingDataQueue:
			buf = append(buf, data...)
			var packets [][]byte
			packets, buf = splitPackets(buf)
			for _, pkt := range packets {
				switch pkt[3] {
				case succReplyByte:
					return pkt[5 : len(pkt)-1], nil
				case errorReplyByte:
					code := byte(0)
					if len(pkt) > 6 {
						code = pkt[5]
					}
					return nil, fmt.Errorf("CH9329 returned error 0x%02X for command 0x%02X", code, cmdByte)
				}
				// Reply to an earlier command, ignore it
			}
		case <-c.closed:
			return nil, fmt.Errorf("the keyboard chip is disconnected")
		case <-timer.C:
			return nil, fmt.Errorf("timeout waiting for reply")
		}
	}
}

// splitPackets extracts complete, checksum-valid CH9329 packets
// (0x57 0xAB ADDR CMD LEN DATA SUM) from buf and returns them together with
// the bytes of an incomplete packet at the end. Garbage is skipped.
func splitPackets(buf []byte) ([][]byte, []byte) {
	var packets [][]byte
	header := []byte{0x57, 0xAB}
	for {
		i := bytes.Index(buf, header)
		if i < 0 {
			// Keep a trailing 0x57, it might be the start of the next header
			if len(buf) > 0 && buf[len(buf)-1] == 0x57 {
				return packets, buf[len(buf)-1:]
			}
			return packets, nil
		}
		buf = buf[i:]
		if len(buf) < 5 {
			return packets, buf
		}
		n := 5 + int(buf[4]) + 1
		if len(buf) < n {
			return packets, buf
		}
		if calcChecksum(buf[:n-1]) == buf[n-1] {
			packets = append(packets, buf[:n])
			buf = buf[n:]
		} else {
			// Not a real header, keep scanning after it
			buf = buf[2:]
		}
	}
}

// probeTime is how long a chip has for an answer. At 1200 baud it needs 170 ms.
var probeTime = 300 * time.Millisecond

// probe checks whether a CH9329 answers GET_INFO at this speed. The error is
// about the serial port.
func probe(open Opener, baud int) (bool, error) {
	port, err := open(baud, 100*time.Millisecond)
	if err != nil {
		return false, err
	}
	defer port.Close()
	if serial, ok := port.(*tserial.Port); ok {
		_ = serial.Flush()
	}

	cmd := []byte{0x57, 0xAB, 0x00, 0x01, 0x00, 0x00} // CMD_GET_INFO
	cmd[5] = calcChecksum(cmd[:5])
	tmp := make([]byte, 64)
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := port.Write(cmd); err != nil {
			return false, err
		}
		var buf []byte
		deadline := time.Now().Add(probeTime)
		for time.Now().Before(deadline) {
			n, _ := port.Read(tmp)
			if n == 0 {
				continue
			}
			buf = append(buf, tmp[:n]...)
			var packets [][]byte
			packets, buf = splitPackets(buf)
			for _, pkt := range packets {
				if pkt[3] == 0x81 {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// Close stops the controller and disconnects its websockets, so the pages
// connect again to whatever comes next.
func (c *Controller) Close() {
	c.StopMouseJiggler()
	c.fail(nil)
	c.dropClients()
	if c.serialPort != nil {
		done := make(chan struct{})
		go func() {
			c.serialPort.Close()
			close(done)
		}()
		select {
		case <-done:
			// Closed successfully
		case <-time.After(3 * time.Second):
			log.Println("serial port close timeout")
		}
	}

}
