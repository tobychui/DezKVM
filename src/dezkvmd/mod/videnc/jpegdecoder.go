package videnc

/*
	jpegdecoder.go

	Decodes single JPEG frames to raw video with an ffmpeg process that stays
	open between frames: one JPEG in, one raw frame out. Several of them can
	work on consecutive frames at the same time.

	The frames are sent as multipart MJPEG, which states their length.
	ffmpeg's plain MJPEG reader only knows that a frame is complete when the
	next one starts, which adds a frame of delay. "-fflags nobuffer" must not
	be used here, it makes ffmpeg throw away the first frame.
*/

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

const (
	jpegDecodeTimeout = time.Second
	// The first frame also waits for ffmpeg to start
	jpegFirstDecodeTimeout = 8 * time.Second
)

// jpegDecoder decodes frames to full range planar 4:2:2 of a fixed size.
type jpegDecoder struct {
	raw  []byte     // the last decoded frame
	done chan error // for the owner: result of a decode run in a goroutine

	args   []string
	warm   bool // decoded a frame since the last start
	mu     sync.Mutex
	proc   *decoderProc
	closed bool
}

type decoderProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr stderrTail
	exited chan struct{}
}

func newJPEGDecoder(width, height int) *jpegDecoder {
	return &jpegDecoder{
		raw:  make([]byte, width*height*2),
		done: make(chan error, 1),
		args: compatibleArgs("ffmpeg", []string{
			"-hide_banner",
			"-loglevel", "error",
			"-flags", "low_delay",
			"-probesize", "32",
			"-analyzeduration", "0",
			"-f", "mpjpeg",
			"-i", "pipe:0",
			// Capture cards send 4:2:2, so this normally passes frames
			// through. It keeps the frame size fixed whatever arrives.
			"-vf", fmt.Sprintf("scale=%d:%d,format=yuvj422p", width, height),
			"-fps_mode", "passthrough",
			"-an",
			// ffmpeg 7 writes raw video with several threads, which holds
			// back each frame until the next one
			"-threads", "1",
			"-avioflags", "direct", // write each 4 MB frame in one go
			"-f", "rawvideo",
			"pipe:1",
		}),
	}
}

// start launches ffmpeg.
func (d *jpegDecoder) start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("JPEG decoder closed")
	}
	p := &decoderProc{cmd: exec.Command("ffmpeg", d.args...), exited: make(chan struct{})}
	var err error
	if p.stdin, err = p.cmd.StdinPipe(); err != nil {
		return err
	}
	if p.stdout, err = p.cmd.StdoutPipe(); err != nil {
		return err
	}
	p.cmd.Stderr = &p.stderr
	if err := p.cmd.Start(); err != nil {
		return fmt.Errorf("failed to start ffmpeg: %w", err)
	}
	growPipe(p.stdout)
	go func() {
		_ = p.cmd.Wait()
		close(p.exited)
	}()
	d.proc, d.warm = p, false
	return nil
}

// decode decodes one JPEG into d.raw. When that fails, ffmpeg is replaced
// for the next frame: it may be stuck, or still answer to this one later.
func (d *jpegDecoder) decode(jpeg []byte) error {
	d.mu.Lock()
	p := d.proc
	d.mu.Unlock()
	if p == nil {
		if err := d.start(); err != nil {
			return err
		}
		p = d.proc
	}

	timeout := jpegDecodeTimeout
	if !d.warm {
		timeout = jpegFirstDecodeTimeout
	}
	timer := time.AfterFunc(timeout, func() { _ = p.cmd.Process.Kill() })
	defer timer.Stop()

	_, err := fmt.Fprintf(p.stdin, "\r\n--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpeg))
	if err == nil {
		_, err = p.stdin.Write(jpeg)
	}
	if err == nil {
		_, err = io.ReadFull(p.stdout, d.raw)
	}
	if err == nil {
		d.warm = true
		return nil
	}

	_ = p.cmd.Process.Kill()
	<-p.exited
	d.mu.Lock()
	d.proc = nil
	d.mu.Unlock()
	return fmt.Errorf("ffmpeg JPEG decode: %w %s", err, p.stderr.b)
}

func (d *jpegDecoder) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.proc != nil {
		_ = d.proc.cmd.Process.Kill()
	}
}

// stderrTail keeps the end of what ffmpeg reports.
type stderrTail struct{ b []byte }

func (t *stderrTail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if n := len(t.b) - 400; n > 0 {
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}
