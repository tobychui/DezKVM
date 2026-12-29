package usbcapture

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vladimirvivien/go4vl/device"
	"github.com/vladimirvivien/go4vl/v4l2"
	"imuslab.com/dezkvm/dezkvmd/mod/frames"
)

/*
	Bandwidth estimation for MJPEG video stream

	1920 x 1080 60fps = 55Mbps //Chrome not support
	1920 x 1080 30fps = 50Mbps
	1920 x 1080 25fps = 40Mbps
	1920 x 1080 20fps = 30Mbps
	1920 x 1080 10fps = 15Mbps

	1360 x 768 60fps = 28Mbps //Chrome not support
	1360 x 768 30fps = 25Mbps
	1360 x 768 25fps = 20Mbps
	1360 x 768 20fps = 18Mbps
	1360 x 768 10fps = 10Mbps
*/

// watcherTime is how long a browser may take to receive one picture or a piece
// of sound. After that it is gone, though nobody closed the connection.
var watcherTime = 15 * time.Second

// Struct to store the size and fps info
type FormatInfo struct {
	Format string
	Sizes  []SizeInfo
}

type SizeInfo struct {
	Width  int
	Height int
	FPS    []int
}

// StartVideoCapture starts the video capture. If the capture card is lost
// later, the handler set with OnLost is called and the capture can be started
// again. Streams that are open at that moment go on with the new pictures.
func (i *Instance) StartVideoCapture(openWithResolution *CaptureResolution) error {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	return i.startVideoCaptureLocked(openWithResolution)
}

// OnLost sets the function that is called when the running capture ends by
// itself, for example because the capture card was unplugged.
func (i *Instance) OnLost(fn func(error)) {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	i.onLost = fn
}

// SetDevices sets the device nodes for the next start, for a capture card that
// came back under other names. audio may be empty.
func (i *Instance) SetDevices(video, audio string) {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	i.Config.VideoDeviceName = video
	i.audioMu.Lock()
	i.Config.AudioDeviceName = audio
	i.audioMu.Unlock()
}

// startVideoCaptureLocked opens the device and starts the capture. The caller must hold capMu.
func (i *Instance) startVideoCaptureLocked(openWithResolution *CaptureResolution) error {
	if i.Capturing {
		return fmt.Errorf("video capture already started")
	}

	if openWithResolution == nil {
		return fmt.Errorf("resolution not provided")
	}
	if openWithResolution.FPS == 0 {
		openWithResolution.FPS = 25 //Default to 25 FPS
	}

	devName := i.Config.VideoDeviceName
	frameRate := openWithResolution.FPS
	buffSize := 4 //No. of frames to buffer, 2 is too few for the capture card to always have a free buffer
	//Default to MJPEG
	//Other formats that are commonly supported are YUYV, H264, MJPEG
	format := "mjpeg"

	//Check if the video device is a capture device
	isCaptureDev, err := CheckVideoCaptureDevice(devName)
	if err != nil {
		return fmt.Errorf("failed to check video device: %w", err)
	}
	if !isCaptureDev {
		return fmt.Errorf("device %s is not a video capture device", devName)
	}

	//Check if the selected FPS is valid in the provided Resolutions
	formats, err := GetV4L2FormatInfo(devName)
	if err != nil {
		return fmt.Errorf("failed to get video device format info: %w", err)
	}
	if !offers(formats, *openWithResolution) {
		return fmt.Errorf("the capture card does not offer %v", *openWithResolution)
	}

	// Retry opening the device up to 5 times with increasing delay
	var camera *device.Device
	maxRetries := 5
	for attempt := 0; attempt < maxRetries; attempt++ {
		//Open the video device
		camera, err = device.Open(devName,
			device.WithIOType(v4l2.IOTypeMMAP),
			device.WithPixFormat(v4l2.PixFormat{
				PixelFormat: getFormatType(format),
				Width:       uint32(openWithResolution.Width),
				Height:      uint32(openWithResolution.Height),
				Field:       v4l2.FieldAny,
			}),
			device.WithFPS(uint32(frameRate)),
			device.WithBufferSize(uint32(buffSize)),
		)
		if err == nil {
			break // Success
		}

		// Check if it's a "device or resource busy" error
		if strings.Contains(err.Error(), "device or resource busy") && attempt < maxRetries-1 {
			log.Printf("Device busy, retrying in %d seconds (attempt %d/%d)", attempt+1, attempt+1, maxRetries)
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		}

		// Other error or last attempt failed
		log.Println("Error opening video device:", err)
		return fmt.Errorf("failed to open video device: %w", err)
	}

	i.camera = camera
	caps := camera.Capability()
	log.Printf("device [%s] opened\n", devName)
	log.Printf("device info: %s", caps.String())
	// Should get something like this:
	//2025/03/16 15:45:25 device info: driver: uvcvideo; card: USB Video: USB Video; bus info: usb-0000:00:14.0-2

	// set device format
	currFmt, err := camera.GetPixFormat()
	if err != nil {
		camera.Close()
		i.camera = nil
		return fmt.Errorf("failed to get current pixel format: %w", err)
	}

	// Should get something like this:
	// 2025/03/16 15:45:25 Current format: Motion-JPEG [1920x1080]; field=any; bytes per line=0; size image=0; colorspace=Default; YCbCr=Default; Quant=Default; XferFunc=Default
	log.Printf("Current format: %s", currFmt)

	// store format info
	i.pixfmt = currFmt.PixelFormat
	i.width = int(currFmt.Width)
	i.height = int(currFmt.Height)
	i.fps = frameRate

	info := fmt.Sprintf("%s - %s [%dx%d] %d fps",
		caps.Card,
		v4l2.PixelFormats[currFmt.PixelFormat],
		currFmt.Width, currFmt.Height, frameRate,
	)
	i.streamInfo.Store(&info)

	// start capture
	ctx, cancel := context.WithCancel(context.TODO())
	if err := camera.Start(ctx); err != nil {
		cancel()
		camera.Close()
		i.camera = nil
		return fmt.Errorf("stream capture: %w", err)
	}
	i.cameraStartContext = cancel

	i.pictures.Show(nil) // it belongs to the previous camera
	go i.pumpFrames(camera, ctx)

	log.Printf("device capture started (buffer size set %d)", camera.BufferCount())
	i.Capturing = true
	return nil
}

// pumpFrames shows the camera's frames until the camera's capture loop ends. If
// that was not requested (the device failed), it closes the camera and reports
// the loss.
func (i *Instance) pumpFrames(camera *device.Device, ctx context.Context) {
	bad := newBadFrameCounter()
	for frame := range camera.GetOutput() {
		if isJPEG(frame) {
			i.pictures.Show(frame)
		} else {
			bad.add() // empty or cut off
		}
	}

	if ctx.Err() != nil {
		return // stopped on purpose
	}
	lost := camera.StreamError()
	log.Printf("video capture device lost: %v", lost)

	i.capMu.Lock()
	if i.camera != camera {
		i.capMu.Unlock() // already stopped or replaced by someone else
		return
	}
	i.stopVideoCaptureLocked()
	report := i.onLost
	i.capMu.Unlock()
	if report != nil {
		report(lost)
	}
}

// Pictures shows the newest picture to everybody who wants it.
func (i *Instance) Pictures() *frames.Board { return &i.pictures }

// ServeVideoStream sends the pictures as MJPEG. Any number of pages can watch.
// client is the ID of the page, for Sent.
func (i *Instance) ServeVideoStream(w http.ResponseWriter, req *http.Request, client string) {
	i.watchers.Add(1)
	defer i.watchers.Add(-1)
	sent := &streamCount{}
	i.sent.Store(client, sent)
	defer i.sent.CompareAndDelete(client, sent)
	if err := i.streamMJPEG(w, req, sent); err != nil {
		log.Printf("video stream error: %v", err)
	}
}

// Sent returns how much the open MJPEG stream of a page has sent so far.
func (i *Instance) Sent(client string) (bytes, frames uint64) {
	if v, ok := i.sent.Load(client); ok {
		sent := v.(*streamCount)
		return sent.bytes.Load(), sent.frames.Load()
	}
	return 0, 0
}

// badFrameCounter counts empty or corrupted frames and logs a summary at
// most every 5 seconds instead of one line per frame
type badFrameCounter struct {
	count   int
	lastLog time.Time
}

func newBadFrameCounter() *badFrameCounter {
	return &badFrameCounter{lastLog: time.Now()}
}

func (b *badFrameCounter) add() {
	b.count++
	if time.Since(b.lastLog) >= 5*time.Second {
		log.Printf("skipped %d empty or corrupted frames in the last %v (the capture card returned incomplete buffers)", b.count, time.Since(b.lastLog).Round(time.Second))
		b.count = 0
		b.lastLog = time.Now()
	}
}

func isJPEG(frame []byte) bool {
	if len(frame) < 4 {
		return false
	}
	// Quick check for SOI/EOI markers
	if bytes.HasPrefix(frame, []byte{0xFF, 0xD8}) && bytes.HasSuffix(frame, []byte{0xFF, 0xD9}) {
		return true
	}
	// Fallback: look for SOI anywhere and EOI after it
	start := bytes.Index(frame, []byte{0xFF, 0xD8})
	end := bytes.LastIndex(frame, []byte{0xFF, 0xD9})
	return start >= 0 && end > start
}

func (i *Instance) streamMJPEG(w http.ResponseWriter, req *http.Request, sent *streamCount) error {
	// Set up the multipart response
	mimeWriter := multipart.NewWriter(w)
	w.Header().Set("Content-Type", fmt.Sprintf("multipart/x-mixed-replace; boundary=%s", mimeWriter.Boundary()))
	partHeader := make(textproto.MIMEHeader)
	partHeader.Add("Content-Type", "image/jpeg")

	connection := http.NewResponseController(w)

	// Chrome cannot decode the first picture of a MS2109, so start with the next
	last := i.pictures.Last()
	for {
		// While the capture card is away, no pictures arrive for a few seconds
		picture, err := i.pictures.Next(req.Context(), last)
		if err != nil {
			return nil // the browser has left
		}
		last = picture
		frame := picture.JPEG

		// Software Frame Compression (experimental)
		if i.Config.VideoConfig.UseJPEGCompression {
			img, err := jpeg.Decode(bytes.NewReader(frame))
			if err != nil {
				log.Printf("failed to decode JPEG frame: %s", err)
				continue
			}

			var buf bytes.Buffer
			// Tested on 1080p 25fps streaming playing youtube
			// Not re-encoded -> 56Mbps
			// Quality: 100 -> 81 Mbps
			// Quality: 75 -> 30Mbps
			// Quality: 50 -> 24Mbps
			// Quality: 30 -> 20Mbps
			// Quality: 10 -> 12Mbps
			err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: i.Config.VideoConfig.JPEGCompressionQuality})
			if err != nil {
				log.Printf("failed to re-encode JPEG frame: %s", err)
				continue
			}
			frame = buf.Bytes()
		}

		_ = connection.SetWriteDeadline(time.Now().Add(watcherTime))
		partWriter, err := mimeWriter.CreatePart(partHeader)
		if err == nil {
			_, err = partWriter.Write(frame)
		}
		if err != nil {
			if req.Context().Err() != nil || errors.Is(err, syscall.EPIPE) || errors.Is(err, http.ErrAbortHandler) || errors.Is(err, os.ErrDeadlineExceeded) {
				return nil // the browser has left
			}
			return err
		}
		sent.bytes.Add(uint64(len(frame)))
		sent.frames.Add(1)

		// Flush the response so the frame is sent immediately to the client
		if err := connection.Flush(); err != nil {
			return nil // the browser has left, or is gone without a word
		}
		_ = connection.SetWriteDeadline(time.Time{}) // the next picture may take long
	}
}

// StopVideoCapture stops the video capture and closes the camera device.
func (i *Instance) StopVideoCapture() error {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	return i.stopVideoCaptureLocked()
}

// stopVideoCaptureLocked always leaves the capture stopped, even if closing
// reports an error, as it does for a capture card that is gone.
func (i *Instance) stopVideoCaptureLocked() error {
	i.Capturing = false
	if i.camera == nil {
		return nil
	}
	i.cameraStartContext()
	err := i.camera.Close()
	i.camera = nil
	if err != nil {
		return fmt.Errorf("closing the capture device: %w", err)
	}
	time.Sleep(300 * time.Millisecond)
	log.Println("video capture stopped")
	return nil
}

// IsCaptureCardVideoInterface checks if the given video device is a capture card with multiple input interfaces
func IsCaptureCardVideoInterface(device string) bool {
	if ok, _ := CheckVideoCaptureDevice(device); !ok {
		return false
	}
	formats, err := GetV4L2FormatInfo(device)
	if err != nil {
		return false
	}
	count := 0
	for _, f := range formats {
		count += len(f.Sizes)
	}
	return count > 1
}

// CheckVideoCaptureDevice checks if the given video device is a video capture device
func CheckVideoCaptureDevice(device string) (bool, error) {
	// Run v4l2-ctl to get device capabilities
	cmd := exec.Command("v4l2-ctl", "--device", device, "--all")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("failed to execute v4l2-ctl: %w", err)
	}

	// Convert output to string and check for the "Video Capture" capability
	outputStr := string(output)
	if strings.Contains(outputStr, "Video Capture") {
		return true, nil
	}
	return false, nil
}

// GetDefaultVideoDevice returns the first available video capture device, e.g., /dev/video0
func GetDefaultVideoDevice() (string, error) {
	// List all /dev/video* devices and return the first one that is a video capture device
	for i := 0; i < 10; i++ {
		device := fmt.Sprintf("/dev/video%d", i)
		isCapture, err := CheckVideoCaptureDevice(device)
		if err != nil {
			continue
		}
		if isCapture {
			return device, nil
		}
	}
	return "", fmt.Errorf("no video capture device found")
}

// PrintV4L2FormatInfo prints the supported formats, resolutions, and frame rates of the given video device
func PrintV4L2FormatInfo(devicePath string) {
	// Check if the device is a video capture device
	isCapture, err := CheckVideoCaptureDevice(devicePath)
	if err != nil {
		fmt.Printf("Error checking device: %v\n", err)
		return
	}
	if !isCapture {
		fmt.Printf("Device %s is not a video capture device\n", devicePath)
		return
	}

	// Get format info
	formats, err := GetV4L2FormatInfo(devicePath)
	if err != nil {
		fmt.Printf("Error getting format info: %v\n", err)
		return
	}

	// Print format info
	for _, format := range formats {
		fmt.Printf("Format: %s\n", format.Format)
		for _, size := range format.Sizes {
			fmt.Printf("  Size: %dx%d\n", size.Width, size.Height)
			fmt.Printf("    FPS: %v\n", size.FPS)
		}
	}
}

// Function to run the v4l2-ctl command and parse the output
func GetV4L2FormatInfo(devicePath string) ([]FormatInfo, error) {
	// Run the v4l2-ctl command to list formats
	cmd := exec.Command("v4l2-ctl", "--list-formats-ext", "-d", devicePath)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		return nil, err
	}

	return parseFormats(&out)
}

// parseFormats reads the output of v4l2-ctl --list-formats-ext.
func parseFormats(out io.Reader) ([]FormatInfo, error) {
	var formats []FormatInfo
	var currentFormat *FormatInfo
	var currentSize *SizeInfo
	scanner := bufio.NewScanner(out)

	formatRegex := regexp.MustCompile(`\[(\d+)\]: '(\S+)'`)
	sizeRegex := regexp.MustCompile(`Size: Discrete (\d+)x(\d+)`)
	intervalRegex := regexp.MustCompile(`Interval: Discrete (\d+\.\d+)s \((\d+\.\d+) fps\)`)

	for scanner.Scan() {
		line := scanner.Text()

		// Match format line
		if matches := formatRegex.FindStringSubmatch(line); matches != nil {
			if currentFormat != nil {
				formats = append(formats, *currentFormat)
			}
			// Start a new format entry
			currentFormat = &FormatInfo{
				Format: matches[2],
			}
			currentSize = nil
			continue
		}

		// Match size line
		if matches := sizeRegex.FindStringSubmatch(line); matches != nil && currentFormat != nil {
			width, _ := strconv.Atoi(matches[1])
			height, _ := strconv.Atoi(matches[2])

			// Add a new size entry to the current format and track it
			currentFormat.Sizes = append(currentFormat.Sizes, SizeInfo{
				Width:  width,
				Height: height,
			})
			currentSize = &currentFormat.Sizes[len(currentFormat.Sizes)-1]
			continue
		}

		// Match FPS interval line for the current size
		if matches := intervalRegex.FindStringSubmatch(line); matches != nil && currentSize != nil {
			fps, _ := strconv.ParseFloat(matches[2], 32)
			currentSize.FPS = append(currentSize.FPS, int(fps))
		}
	}

	// Append the last format if present
	if currentFormat != nil {
		formats = append(formats, *currentFormat)
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return formats, nil
}

func getFormatType(fmtStr string) v4l2.FourCCType {
	switch strings.ToLower(fmtStr) {
	case "jpeg":
		return v4l2.PixelFmtJPEG
	case "mpeg":
		return v4l2.PixelFmtMPEG
	case "mjpeg":
		return v4l2.PixelFmtMJPEG
	case "h264", "h.264":
		return v4l2.PixelFmtH264
	case "yuyv":
		return v4l2.PixelFmtYUYV
	case "rgb":
		return v4l2.PixelFmtRGB24
	}
	return v4l2.PixelFmtMPEG
}

const (
	// maxScreenshotAge is how old the newest picture may be for a screenshot
	maxScreenshotAge = time.Second
	screenshotWait   = 5 * time.Second
)

// CaptureScreenshot returns the current picture as JPEG. The capture has to
// be running, an open stream is not disturbed.
func (i *Instance) CaptureScreenshot() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), screenshotWait)
	defer cancel()
	picture, err := i.pictures.Fresh(ctx, maxScreenshotAge)
	if err != nil {
		return nil, errors.New("the capture card sends no picture")
	}
	return picture.JPEG, nil
}

// ServeScreenshot serves a single JPEG screenshot via HTTP
// This is useful for preview thumbnails in the web UI
func (i *Instance) ServeScreenshot(w http.ResponseWriter, req *http.Request) {
	// Capture screenshot
	screenshot, err := i.CaptureScreenshot()
	if err != nil {
		log.Printf("Failed to capture screenshot: %v", err)

		// Return a placeholder error image
		w.Header().Set("Content-Type", "image/jpeg")
		w.WriteHeader(http.StatusServiceUnavailable)

		// Create a simple error placeholder image
		img := image.NewRGBA(image.Rect(0, 0, 320, 240))
		// Fill with dark gray
		for y := 0; y < 240; y++ {
			for x := 0; x < 320; x++ {
				img.Set(x, y, image.Black)
			}
		}

		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err == nil {
			w.Write(buf.Bytes())
		}
		return
	}

	// Serve the screenshot
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", fmt.Sprint(len(screenshot)))
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	w.Write(screenshot)
}
