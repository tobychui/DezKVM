package videnc

/*
	cedrus.go

	Allwinner H616 / H618 / H3 hardware H.264 encoder (Orange Pi Zero 3,
	Orange Pi Zero and similar) through the cedrus V4L2 driver. The stock driver of these boards
	can only decode, the encoder is added by the driver in
	platforms/allwinner/cedrus-h264-enc.

	The device is driven directly instead of through ffmpeg's h264_v4l2m2m,
	because the hardware has no rate control: it encodes each frame with the
	QP it is told, and ffmpeg can only set one QP for the whole session.
	Doing it here also gives the right crop (1080 lines are coded as 1088),
	level and colour description, and skips ffmpeg's slow pixel conversion.

	    MJPEG -> jpegDecoder (ffmpeg) x3 -> cedrus_convert -> encoder -> H.264
*/

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// cedrusEncoderName is the V4L2 device name of the encoder. The decoder
	// of the same driver is called "cedrus".
	cedrusEncoderName = "cedrus-enc"
	cedrusDriverDir   = "platforms/allwinner/cedrus-h264-enc"
)

// cedrusEncoderDevice returns the device node of the encoder, or "".
func cedrusEncoderDevice() string {
	names, _ := filepath.Glob("/sys/class/video4linux/video*/name")
	for _, file := range names {
		name, err := os.ReadFile(file)
		if err == nil && strings.TrimSpace(string(name)) == cedrusEncoderName {
			return "/dev/" + filepath.Base(filepath.Dir(file))
		}
	}
	return ""
}

// cedrusAvailable encodes one small frame to make sure dev really works.
func cedrusAvailable(dev string) (bool, string) {
	enc, err := openCedrusDevice(dev, 64, 64, 30)
	if err != nil {
		return false, err.Error()
	}
	defer enc.close()
	enc.load(make([]byte, 64*64*2))
	if _, err := enc.encode(30, true); err != nil {
		return false, err.Error()
	}
	return true, "ready (Allwinner cedrus, " + dev + ")"
}

// cedrusHint tells H616 / H618 / H3 users where to find the encoder driver when
// it is not loaded.
func cedrusHint() string {
	compatible, err := os.ReadFile("/proc/device-tree/compatible")
	if err != nil || cedrusEncoderDevice() != "" {
		return ""
	}
	for _, c := range strings.Split(string(compatible), "\x00") {
		switch c {
		case "allwinner,sun50i-h616", "allwinner,sun50i-h618", "allwinner,sun8i-h3", "allwinner,sun8i-h2-plus":
			return "This board has a hardware encoder, but its standard driver can only decode. " +
				"An experimental driver is in " + cedrusDriverDir + ", see the README there, then restart dezkvmd."
		}
	}
	return ""
}

// rawFrameEncoder encodes the frame given to load, as often as asked.
type rawFrameEncoder interface {
	load(yuv422p []byte)
	encode(qp int, key bool) ([]byte, error)
}

// cedrusDecoders is the number of JPEG frames decoded in parallel. One core
// manages 17 to 30 frames per second at 1080p, depending on the picture.
const cedrusDecoders = 3

// cedrusEncoder implements Encoder. Frames are decoded in parallel by
// ffmpeg processes and encoded in the order they were captured.
type cedrusEncoder struct {
	dev string
	cfg Config

	decoders []*jpegDecoder
	free     chan *jpegDecoder // idle decoders
	pending  chan *jpegDecoder // busy or finished ones, in capture order

	pictures chan []byte   // the encoded ones
	over     chan struct{} // closed when no more will come
	err      error         // why, set before over is closed
	started  bool
	quit     chan struct{}
	quitOnce sync.Once

	dropped     int
	lastDropLog time.Time
}

func newCedrusEncoder(dev string, cfg Config) (Encoder, error) {
	if cfg.Width < 16 || cfg.Height < 16 || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width%2 != 0 || cfg.Height%2 != 0 {
		return nil, fmt.Errorf("the Allwinner encoder does not support %dx%d video", cfg.Width, cfg.Height)
	}
	return &cedrusEncoder{dev: dev, cfg: cfg, quit: make(chan struct{})}, nil
}

func (e *cedrusEncoder) Name() string {
	return "Allwinner hardware encoder (cedrus H.264, software JPEG decode)"
}

func (e *cedrusEncoder) Start() error {
	if e.started {
		return errors.New("encoder already started")
	}
	hw, err := openCedrusDevice(e.dev, e.cfg.Width, e.cfg.Height, e.cfg.FPS)
	if err != nil {
		return err
	}
	e.free = make(chan *jpegDecoder, cedrusDecoders)
	e.pending = make(chan *jpegDecoder, cedrusDecoders)
	for i := 0; i < cedrusDecoders; i++ {
		d := newJPEGDecoder(e.cfg.Width, e.cfg.Height)
		e.decoders = append(e.decoders, d)
		if err := d.start(); err != nil {
			hw.close()
			e.Close()
			return err
		}
		e.free <- d
	}
	e.pictures, e.over = make(chan []byte), make(chan struct{})
	e.started = true
	go func() {
		defer hw.close()
		e.err = e.encodeFrames(hw)
		close(e.over)
		e.Close()
	}()
	return nil
}

// WriteFrame hands the frame to an idle decoder. It blocks while all of them
// are busy, the caller then skips frames.
func (e *cedrusEncoder) WriteFrame(frame []byte) error {
	if !e.started {
		return errors.New("encoder not running")
	}
	if err := checkBaselineJPEG(frame); err != nil && !errors.Is(err, errJPEGSampling) {
		e.logDropped(err)
		return nil
	}
	select {
	case <-e.quit:
		return errors.New("encoder not running")
	case d := <-e.free:
		frame = bytes.Clone(frame)
		go func() { d.done <- d.decode(frame) }()
		e.pending <- d
		return nil
	}
}

// encodeFrames runs until the encoder is closed or fails.
func (e *cedrusEncoder) encodeFrames(hw rawFrameEncoder) error {
	stream := newH264Stream(hw, e.cfg)
	failures := 0
	for {
		var d *jpegDecoder
		select {
		case <-e.quit:
			return io.EOF
		case d = <-e.pending:
		}
		err := <-d.done
		if err == nil {
			hw.load(d.raw)
		}
		e.free <- d
		if err != nil {
			// One bad frame is skipped, but ffmpeg may not work at all
			if failures++; failures > 2*cedrusDecoders {
				return fmt.Errorf("cannot decode the captured JPEG frames: %w", err)
			}
			continue
		}
		failures = 0

		out, err := stream.next()
		if err != nil {
			return err
		}
		select {
		case e.pictures <- out:
		case <-e.quit:
			return io.EOF
		}
	}
}

// logDropped reports rejected frames at most every 10 seconds.
func (e *cedrusEncoder) logDropped(reason error) {
	e.dropped++
	if time.Since(e.lastDropLog) < 10*time.Second {
		return
	}
	e.lastDropLog = time.Now()
	log.Printf("Video encoder %s: dropped corrupt capture frame (%v), %d dropped so far\n", e.Name(), reason, e.dropped)
}

// NextPicture implements PictureEncoder.
func (e *cedrusEncoder) NextPicture() ([]byte, error) {
	select {
	case p := <-e.pictures:
		return p, nil
	case <-e.over:
		return nil, e.err
	}
}

func (e *cedrusEncoder) Output() io.Reader { return &pictureReader{next: e.NextPicture} }

// pictureReader makes one stream of the pictures.
type pictureReader struct {
	next func() ([]byte, error)
	rest []byte
}

func (r *pictureReader) Read(p []byte) (n int, err error) {
	if len(r.rest) == 0 {
		if r.rest, err = r.next(); err != nil {
			return 0, err
		}
	}
	n = copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (e *cedrusEncoder) Close() error {
	e.quitOnce.Do(func() {
		close(e.quit)
		for _, d := range e.decoders {
			d.close()
		}
	})
	return nil
}

// h264Stream turns loaded frames into a continuous H.264 stream.
type h264Stream struct {
	hw       rawFrameEncoder
	rc       *rateControl
	gop      int // frames between keyframes
	sinceKey int
}

func newH264Stream(hw rawFrameEncoder, cfg Config) *h264Stream {
	// Start with a keyframe, then send one every second
	return &h264Stream{hw: hw, rc: newRateControl(cfg.BitrateKbps, cfg.FPS), gop: cfg.FPS, sinceKey: cfg.FPS}
}

// next encodes the frame that was loaded last.
func (s *h264Stream) next() ([]byte, error) {
	out, key, err := encodeWithinBudget(s.hw, s.rc, s.sinceKey >= s.gop)
	if err != nil {
		return nil, err
	}
	if key {
		s.sinceKey = 0
		out = addColourDescription(out)
	}
	s.sinceKey++
	return out, nil
}

// encodeWithinBudget encodes the loaded frame. When the picture changes
// completely the result can be many times the usual size, which the viewer
// would see as lag. Such a frame is thrown away and encoded again, coarser
// and as a keyframe, because the encoder can no longer refer to the frames
// before the discarded one.
func encodeWithinBudget(hw rawFrameEncoder, rc *rateControl, key bool) (out []byte, isKey bool, err error) {
	const maxTries = 3
	qp := rc.nextQP(key)
	for try := 1; ; try++ {
		out, err = hw.encode(qp, key)
		switch {
		case errors.Is(err, syscall.EIO) && try < maxTries:
			qp = min(qp+10, rc.maxQP) // did not even fit the output buffer
		case err != nil:
			return nil, false, err
		case float64(len(out)) <= rc.maxFrame || qp >= rc.maxQP || try == maxTries:
			rc.update(len(out), qp, key)
			return out, key, nil
		default:
			qp = max(qp+1, rc.fitQP(len(out), qp, rc.keyBudget))
		}
		key = true
	}
}

/* ------------------------------------------------------ rate control */

// rateControl picks the QP (quantizer, higher is coarser) of each frame to
// hold a target bitrate. It relies on the frame size halving with every 6
// QP steps, which is close enough because every frame corrects the estimate.
type rateControl struct {
	minQP, maxQP int
	frameBudget  float64 // bytes per frame at the target bitrate
	keyBudget    float64 // bytes a keyframe may use
	maxFrame     float64 // a frame above this is encoded again
	window       float64 // frames over which an overshoot is paid back

	keyQP, deltaQP int
	debt           float64 // bytes sent above the target so far
}

func newRateControl(bitrateKbps, fps int) *rateControl {
	bytesPerSecond := float64(bitrateKbps) * 1000 / 8
	return &rateControl{
		// The floor that was tuned for the Rockchip encoder: finer than
		// this costs a lot of data for no visible gain
		minQP:       rkmppMinQP(bitrateKbps),
		maxQP:       51,
		frameBudget: bytesPerSecond / float64(fps),
		keyBudget:   bytesPerSecond * 0.2,
		maxFrame:    bytesPerSecond * 0.3,
		window:      float64(max(fps/2, 1)),
		keyQP:       30,
		deltaQP:     30,
	}
}

// fitQP estimates the QP that turns a frame of size bytes at qp into budget.
func (r *rateControl) fitQP(size, qp int, budget float64) int {
	want := float64(qp) + 6*math.Log2(math.Max(float64(size), 1)/budget)
	return max(r.minQP, min(r.maxQP, int(math.Ceil(want))))
}

func (r *rateControl) nextQP(key bool) int {
	if key {
		return r.keyQP
	}
	return r.deltaQP
}

func (r *rateControl) update(size, qp int, key bool) {
	// Unused bandwidth is not saved up, or a long static period would allow
	// a burst afterwards. The debt is capped to what one second can carry.
	r.debt += float64(size) - r.frameBudget
	r.debt = math.Max(0, math.Min(r.debt, r.keyBudget*5))

	if key {
		r.keyQP = r.fitQP(size, qp, r.keyBudget)
		// Continue at the quality of the keyframe and refine from there
		r.deltaQP = max(r.deltaQP, qp)
		return
	}
	budget := math.Max(r.frameBudget-r.debt/r.window, r.frameBudget/4)
	// Get coarser at once, finer in small steps
	r.deltaQP = max(r.fitQP(size, qp, budget), qp-2, r.minQP)
}

/* ------------------------------------------------- colour description */

// addColourDescription marks the stream as limited range BT.601, which is
// what cedrus_convert produces from the capture card's JPEG frames. The
// driver leaves this out, and players then guess BT.709 for HD video, which
// shifts the colours. Returns b unchanged when its SPS is not understood.
func addColourDescription(b []byte) []byte {
	start := bytes.Index(b, []byte{0, 0, 1, 0x67})
	if start < 0 {
		return b
	}
	start += 3
	end := len(b)
	if n := bytes.Index(b[start:], []byte{0, 0, 1}); n >= 0 {
		end = start + n
		if b[end-1] == 0 {
			end-- // the next start code is 00 00 00 01
		}
	}
	sps, ok := spsWithColour(b[start:end])
	if !ok {
		return b
	}
	out := make([]byte, 0, len(b)+len(sps))
	out = append(out, b[:start]...)
	out = append(out, sps...)
	return append(out, b[end:]...)
}

// spsWithColour inserts video_signal_type into a baseline or main profile
// SPS NAL unit (ITU-T H.264 7.3.2.1.1 and E.1.1).
func spsWithColour(nal []byte) ([]byte, bool) {
	r := &bitReader{data: bytes.ReplaceAll(nal, []byte{0, 0, 3}, []byte{0, 0})}
	r.bits(8) // NAL header
	if profile := r.bits(8); profile != 66 && profile != 77 {
		return nil, false
	}
	r.bits(16) // constraint flags, level_idc
	r.ue()     // seq_parameter_set_id
	r.ue()     // log2_max_frame_num_minus4
	if r.ue() != 0 {
		return nil, false // pic_order_cnt_type
	}
	r.ue()    // log2_max_pic_order_cnt_lsb_minus4
	r.ue()    // max_num_ref_frames
	r.bits(1) // gaps_in_frame_num_value_allowed_flag
	r.ue()    // pic_width_in_mbs_minus1
	r.ue()    // pic_height_in_map_units_minus1
	if r.bits(1) == 0 {
		r.bits(1) // mb_adaptive_frame_field_flag
	}
	r.bits(1) // direct_8x8_inference_flag
	if r.bits(1) == 1 {
		for i := 0; i < 4; i++ {
			r.ue() // frame_crop_*_offset
		}
	}
	if r.bits(1) == 0 {
		return nil, false // vui_parameters_present_flag
	}
	if r.bits(1) == 1 && r.bits(8) == 255 {
		r.bits(32) // sar_width, sar_height
	}
	if r.bits(1) == 1 {
		r.bits(1) // overscan_appropriate_flag
	}
	insert := r.pos
	if r.bits(1) == 1 || r.pos > len(r.data)*8 {
		return nil, false // already has a video_signal_type, or cut short
	}

	w := &bitWriter{}
	head := &bitReader{data: r.data}
	for head.pos < insert {
		w.put(head.bits(1), 1)
	}
	w.put(1, 1) // video_signal_type_present_flag
	w.put(5, 3) // video_format: unspecified
	w.put(0, 1) // video_full_range_flag
	w.put(1, 1) // colour_description_present_flag
	w.put(1, 8) // colour_primaries: BT.709 / sRGB, what a PC sends
	w.put(1, 8) // transfer_characteristics: BT.709
	w.put(5, 8) // matrix_coefficients: BT.601, used by JPEG
	// Copy up to and including the stop bit, then pad to a full byte
	last := len(r.data)*8 - 1
	for last > r.pos && r.data[last/8]>>(7-last%8)&1 == 0 {
		last--
	}
	for r.pos <= last {
		w.put(r.bits(1), 1)
	}

	// Escape 00 00 0x sequences again
	out := make([]byte, 0, len(w.data)+4)
	zeros := 0
	for _, c := range w.data {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out, true
}

// bitReader reads big endian bit fields. Past the end it returns zeros.
type bitReader struct {
	data []byte
	pos  int // in bits
}

func (r *bitReader) bits(n int) uint32 {
	var v uint32
	for ; n > 0; n-- {
		v <<= 1
		if r.pos < len(r.data)*8 {
			v |= uint32(r.data[r.pos/8]>>(7-r.pos%8)) & 1
		}
		r.pos++
	}
	return v
}

// ue reads an unsigned Exp-Golomb code.
func (r *bitReader) ue() uint32 {
	zeros := 0
	for r.bits(1) == 0 {
		if zeros++; zeros > 31 {
			return 0
		}
	}
	return 1<<zeros - 1 + r.bits(zeros)
}

type bitWriter struct {
	data []byte
	used int // bits
}

func (w *bitWriter) put(v uint32, n int) {
	for n--; n >= 0; n-- {
		if w.used%8 == 0 {
			w.data = append(w.data, 0)
		}
		w.data[w.used/8] |= byte(v>>n&1) << (7 - w.used%8)
		w.used++
	}
}
