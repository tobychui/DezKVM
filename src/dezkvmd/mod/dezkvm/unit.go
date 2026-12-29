package dezkvm

/*
	unit.go - one port unit and the drivers of its parts
*/

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/frames"
	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

const (
	serialBaudRate = 115200

	auxPollInterval      = time.Second
	auxPollFailures      = 3 // that many in a row mean the chip is gone
	keyboardPollInterval = 5 * time.Second
	signalPollInterval   = 3 * time.Second
	restartTimeout       = 25 * time.Second
	closeTimeout         = 2 * time.Second

	// Units without an AUX chip that answers have no ID of their own
	temporaryPrefix = "usb-"
)

func newUnit(d *DezkVM, id string) *UsbKvmDeviceInstance {
	i := &UsbKvmDeviceInstance{
		uuid:      id,
		parent:    d,
		driveSlot: make(chan struct{}, 1),
		driveWake: make(chan struct{}, 1),
		since:     time.Now(),
	}
	i.desk = control.NewDesk(i.deskChanged)
	i.keyboardPart = newPart(&keyboardDriver{unit: i}, i.changed, d.Rescan)
	i.auxPart = newPart(&auxDriver{unit: i}, i.changed, d.Rescan)
	i.videoPart = newPart(&videoDriver{unit: i}, i.changed, d.Rescan)
	i.loadPreferences()
	i.resolution = i.wanted
	stored, _ := d.option.Settings.Port(id)
	i.notConnected = stored.NotConnected
	return i
}

// run starts the workers of the unit. They end with ctx.
func (i *UsbKvmDeviceInstance) run(ctx context.Context) {
	ctx, i.cancel = context.WithCancel(ctx)
	for _, work := range []func(context.Context){i.keyboardPart.run, i.auxPart.run, i.videoPart.run, i.runDrive} {
		i.done.Add(1)
		go func() {
			defer i.done.Done()
			work(ctx)
		}()
	}
}

// close stops the unit and everything that uses it.
func (i *UsbKvmDeviceInstance) close() {
	i.closeWebRTCSession()
	if i.cancel != nil {
		i.cancel()
	}
	i.done.Wait()
	i.mu.Lock()
	capture := i.usbCaptureDevice
	i.usbCaptureDevice = nil
	i.mu.Unlock()
	if capture != nil {
		capture.Close()
	}
}

func (i *UsbKvmDeviceInstance) UUID() string { return i.uuid }

// temporary units are not stored: they get their real ID as soon as the AUX
// chip answers.
func (i *UsbKvmDeviceInstance) temporary() bool {
	return strings.HasPrefix(i.uuid, temporaryPrefix)
}

func (i *UsbKvmDeviceInstance) name() string {
	if i.temporary() {
		return "Port at USB " + strings.TrimPrefix(i.uuid, temporaryPrefix)
	}
	if p, ok := i.parent.option.Settings.Port(i.uuid); ok {
		return p.Name
	}
	return i.uuid
}

// changed tells the open pages about the new state.
func (i *UsbKvmDeviceInstance) changed() { i.parent.markDirty(i) }

// setDevices takes over what the USB scan found. An empty unit means that it
// is unplugged.
func (i *UsbKvmDeviceInstance) setDevices(u usbtree.Unit) {
	i.mu.Lock()
	same := i.devices == u
	if !same {
		i.devices = u
		i.since = time.Now()
		if u.Hub != "" {
			i.hub = u.Hub
		}
	}
	i.mu.Unlock()
	if same {
		return
	}
	i.rememberPlace()
	i.useDevices()
	i.changed()
}

func (i *UsbKvmDeviceInstance) connected() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.devices != usbtree.Unit{}
}

// rememberPlace stores where the unit is plugged in and whether it has a
// drive.
func (i *UsbKvmDeviceInstance) rememberPlace() {
	i.mu.Lock()
	u := i.devices
	i.mu.Unlock()
	if u.Hub == "" || i.temporary() {
		return
	}
	_, err := i.parent.option.Settings.UpdatePort(i.uuid, func(p *settings.Port) {
		p.LastPath = u.Hub
		p.HasDrive = p.HasDrive || u.Disk.Name != ""
	})
	if err != nil {
		log.Printf("Port %s: saving the USB position failed: %v\n", i.uuid, err)
	}
}

/* ---- Access to the parts ---- */

// errPart says why a part cannot be used right now.
type errPart string

func (e errPart) Error() string { return string(e) }

// IsPartMissing reports whether a part of the port unit is not there or does
// not work.
func IsPartMissing(err error) bool { return errors.As(err, new(errPart)) }

func partError(what string, p *part) error {
	switch state, reason := p.State(); state {
	case PartFailed:
		return errPart(what + " does not work: " + reason)
	case PartStarting:
		return errPart(what + " is starting, try again in a moment")
	default:
		return errPart(what + " is not connected")
	}
}

func (i *UsbKvmDeviceInstance) Keyboard() (*kvmhid.Controller, error) {
	if err := i.needs(settings.Keyboard); err != nil {
		return nil, err
	}
	i.mu.Lock()
	c := i.usbKVMController
	i.mu.Unlock()
	if c == nil {
		return nil, partError("the keyboard chip", i.keyboardPart)
	}
	return c, nil
}

func (i *UsbKvmDeviceInstance) auxController() (*kvmaux.AuxMcu, error) {
	i.mu.Lock()
	c := i.auxMCUController
	i.mu.Unlock()
	if c == nil {
		return nil, partError("the AUX chip", i.auxPart)
	}
	return c, nil
}

// captureDevice returns the capture card. With mustRun it fails unless the
// card delivers pictures right now.
func (i *UsbKvmDeviceInstance) captureDevice(mustRun bool) (*usbcapture.Instance, error) {
	if err := i.needs(settings.Video); mustRun && err != nil {
		return nil, err
	}
	i.mu.Lock()
	c := i.usbCaptureDevice
	i.mu.Unlock()
	if state, _ := i.videoPart.State(); c == nil || mustRun && state != PartReady {
		return nil, partError("the capture card", i.videoPart)
	}
	return c, nil
}

// Pictures shows what the computer has on its screen, while the capture card
// works.
func (i *UsbKvmDeviceInstance) Pictures() (*frames.Board, error) {
	c, err := i.captureDevice(true)
	if err != nil {
		return nil, err
	}
	return c.Pictures(), nil
}

/* ---- Preferences ---- */

func (i *UsbKvmDeviceInstance) loadPreferences() {
	stored, _ := i.parent.option.Settings.Port(i.uuid)
	prefs, chosen, err := readPort(stored)
	if err != nil {
		log.Printf("Port %s: its preferences cannot be read, using the defaults: %v\n", i.uuid, err)
	}
	usual := i.parent.option.Machine.Defaults()
	useVideo(&prefs, chosen, usual)
	i.mu.Lock()
	i.preferences = prefs
	i.wanted = resolutionOf(chosen, usual)
	i.mu.Unlock()
}

// readPreferences takes over what is stored. Everything else has its default,
// and what is not stored of the video settings stays empty.
func readPreferences(raw []byte) (UsbKvmPreferences, error) {
	prefs := *DefaultPreferences()
	if len(raw) == 0 {
		return prefs, nil
	}
	var old struct {
		SwapKeys string `json:"swap_keys"`
		Swap     bool   `json:"swap_ctrl_cmd"` // before there was "auto"
		MagicKey string `json:"magic_key"`
		Stacking bool   `json:"key_stacking_enabled"` // the magic key before it was on by default
		StackKey string `json:"stack_toggle_key"`
	}
	if err := errors.Join(json.Unmarshal(raw, &prefs), json.Unmarshal(raw, &old)); err != nil {
		return *DefaultPreferences(), err
	}
	if old.SwapKeys == "" && old.Swap {
		prefs.SwapKeys = "on"
	}
	if old.MagicKey == "" && old.Stacking && keyPattern.MatchString(old.StackKey) {
		prefs.MagicKey = old.StackKey
	}
	return prefs, nil
}

// Preferences returns the current preferences.
func (i *UsbKvmDeviceInstance) Preferences() UsbKvmPreferences {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.preferences
}

// SetPreferences stores new preferences and applies them.
func (i *UsbKvmDeviceInstance) SetPreferences(prefs UsbKvmPreferences) error {
	if err := checkPreferences(prefs); err != nil {
		return err
	}
	if !i.temporary() {
		if err := i.parent.storePreferences(i.uuid, prefs); err != nil {
			return err
		}
	}
	i.mu.Lock()
	i.preferences = prefs
	c := i.usbKVMController
	i.mu.Unlock()
	if c != nil {
		applyPreferences(c, prefs)
	}
	i.changed() // the pages show some of them
	return nil
}

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,24}$`)
var shortcutPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,24}(\+[A-Za-z0-9]{1,24}){0,5}$`)

func checkPreferences(prefs UsbKvmPreferences) error {
	if !keymap.Known(prefs.KeyboardLayout) {
		return fmt.Errorf("there is no keyboard layout %q", prefs.KeyboardLayout)
	}
	if prefs.Machine != "" && !slices.Contains(Machines, prefs.Machine) {
		return fmt.Errorf("%q is not a kind of computer", prefs.Machine)
	}
	if !slices.Contains([]string{"auto", "on", "off"}, prefs.SwapKeys) {
		return fmt.Errorf("swap_keys has to be auto, on or off, not %q", prefs.SwapKeys)
	}
	if !keyPattern.MatchString(prefs.MagicKey) {
		return fmt.Errorf("magic_key has to be the name of a key or off, not %q", prefs.MagicKey)
	}
	return checkShortcuts(prefs.Shortcuts)
}

func checkShortcuts(shortcuts []string) error {
	if len(shortcuts) > 24 {
		return errors.New("there is only room for 24 shortcuts")
	}
	for _, s := range shortcuts {
		if !shortcutPattern.MatchString(s) {
			return fmt.Errorf("%q is not a shortcut", s)
		}
	}
	return nil
}

func applyPreferences(c *kvmhid.Controller, prefs UsbKvmPreferences) {
	c.Config.ScrollSensitivity = max(prefs.ScrollSensitivity, 1)
	c.Config.InvertScrollDirection = prefs.InvertScrollDirection
	c.SetLayout(keymap.Find(prefs.KeyboardLayout))
	if prefs.EnableMouseJiggler {
		c.StartMouseJiggler()
	} else {
		c.StopMouseJiggler()
	}
}

/* ---- Bad cable warning ---- */

// lost is called with the USB devices that left since the last scan.
func (i *UsbKvmDeviceInstance) lost(paths []string, now time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var mine []string
	for _, path := range paths {
		if usbtree.Under(path, i.hub) {
			mine = append(mine, path)
		}
	}
	i.drops.Lost(mine, i.devices.Disk.Path, now)
}

// trouble is called when the kernel reports a problem with a USB device.
func (i *UsbKvmDeviceInstance) trouble(path string, now time.Time) {
	i.mu.Lock()
	mine := usbtree.Under(path, i.hub) || usbtree.Under(i.hub, path)
	if mine {
		i.drops.Trouble(path, i.devices.Disk.Path, now)
	}
	i.mu.Unlock()
	if mine {
		i.changed()
	}
}

func (i *UsbKvmDeviceInstance) noteCause(c usbtree.Cause) {
	i.mu.Lock()
	i.drops.Note(c, time.Now())
	i.mu.Unlock()
}

// DismissWarning forgets the lost connections so far.
func (i *UsbKvmDeviceInstance) DismissWarning() {
	i.mu.Lock()
	i.drops.Clear()
	i.mu.Unlock()
	i.changed()
}

/* ---- Keyboard chip ---- */

type keyboardDriver struct {
	unit   *UsbKvmDeviceInstance
	c      *kvmhid.Controller
	cancel context.CancelFunc
}

func (k *keyboardDriver) start(ctx context.Context, d devices, _ bool) (<-chan error, error) {
	if at := k.unit.parent.chipInWork.Load(); at != nil && *at == d.main.Path {
		return nil, errChipTaken
	}
	c := kvmhid.NewHIDController(&kvmhid.Config{
		PortName:          d.main.Name,
		BaudRate:          serialBaudRate,
		ScrollSensitivity: 0x01,
	})
	if err := c.Connect(); err != nil {
		return nil, fmt.Errorf("the keyboard chip cannot be opened: %w", err)
	}
	i := k.unit
	i.mu.Lock()
	i.usbKVMController = c
	prefs := i.preferences
	i.mu.Unlock()
	applyPreferences(c, prefs)

	ctx, k.cancel = context.WithCancel(ctx)
	k.c = c
	lost := make(chan error, 1)
	go func() {
		k.poll(ctx, c)
		select {
		case <-c.Done():
			lost <- c.Err()
		default:
		}
	}()
	return lost, nil
}

// poll checks whether a computer uses the keyboard port, until the chip is
// gone or ctx ends.
func (k *keyboardDriver) poll(ctx context.Context, c *kvmhid.Controller) {
	ticker := time.NewTicker(keyboardPollInterval)
	defer ticker.Stop()
	misses := 0
	for {
		host := keyboardHostNo // the computer powers the chip: no answer, no computer
		if info, err := c.GetChipInfo(); err == nil {
			misses = 0
			if info.HostConnected {
				host = keyboardHostYes
			}
		} else {
			misses++
		}
		if misses != 1 { // one missed answer says nothing
			k.setHost(host)
		}
		select {
		case <-ctx.Done():
			return
		case <-c.Done():
			return
		case <-ticker.C:
		}
	}
}

func (k *keyboardDriver) setHost(host keyboardHost) {
	i := k.unit
	i.mu.Lock()
	same := i.keyboard == host
	i.keyboard = host
	i.mu.Unlock()
	if !same {
		i.changed()
	}
}

func (k *keyboardDriver) update(devices) {}

func (k *keyboardDriver) stop() {
	i := k.unit
	i.mu.Lock()
	i.usbKVMController = nil
	i.keyboard = keyboardHostUnknown
	i.mu.Unlock()
	k.cancel()
	k.c.Close()
}

/* ---- AUX chip ---- */

type auxDriver struct {
	unit   *UsbKvmDeviceInstance
	c      *kvmaux.AuxMcu
	cancel context.CancelFunc
}

func (a *auxDriver) start(ctx context.Context, d devices, fresh bool) (<-chan error, error) {
	c, err := kvmaux.NewAuxOutbandController(d.main.Name, serialBaudRate)
	if err != nil {
		return nil, fmt.Errorf("the AUX chip cannot be used: %w", err)
	}
	if a.unit.statusLED.Load() {
		_ = c.SetStatusLED(kvmaux.StatusLEDOn)
	} else {
		_ = c.SetStatusLED(kvmaux.StatusLEDOff)
	}
	status, err := c.GetStatus()
	if err != nil {
		closeInTime("the AUX chip", c.Close)
		return nil, err
	}
	i, firmware := a.unit, c.Firmware()
	if fresh {
		status = i.applyDriveOnStart(c, status)
	}
	i.mu.Lock()
	i.auxMCUController = c
	i.firmware = firmware
	i.auxStatus = status
	i.sideSince = time.Now()
	i.mu.Unlock()
	i.wakeDrive()

	ctx, a.cancel = context.WithCancel(ctx)
	a.c = c
	lost := make(chan error, 1)
	go a.poll(ctx, c, lost)
	return lost, nil
}

// applyDriveOnStart moves the USB drive if the settings of this port say so.
func (i *UsbKvmDeviceInstance) applyDriveOnStart(c *kvmaux.AuxMcu, status kvmaux.Status) kvmaux.Status {
	i.mu.Lock()
	busy := i.driveJob != "" && i.driveJob != jobMount
	i.mu.Unlock()
	if i.isOff(settings.Drive) {
		return status
	}
	if busy || i.receiving.on.Load() {
		return status // only this chip was gone for a moment, the drive is in use
	}
	stored, _ := i.parent.option.Settings.Port(i.uuid)
	var move func() error
	switch {
	case stored.DriveOnStart == settings.DriveKVM && status.USBSide != kvmaux.USB_MASS_STORAGE_KVM:
		move = c.SwitchUSBToKVM
	case stored.DriveOnStart == settings.DriveComputer && status.USBSide != kvmaux.USB_MASS_STORAGE_REMOTE:
		move = c.SwitchUSBToRemote
	default:
		return status
	}
	i.noteCause(usbtree.DriveSwitch)
	if err := move(); err != nil {
		log.Printf("Port %s: moving the USB drive at the start failed: %v\n", i.uuid, err)
		return status
	}
	if now, err := c.GetStatus(); err == nil {
		return now
	}
	return status
}

func (a *auxDriver) poll(ctx context.Context, c *kvmaux.AuxMcu, lost chan<- error) {
	ticker := time.NewTicker(auxPollInterval)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		status, err := c.GetStatus()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if failures++; failures >= auxPollFailures {
				lost <- fmt.Errorf("the AUX chip stopped answering: %w", err)
				return
			}
			continue
		}
		failures = 0
		a.unit.setAuxStatus(status)
	}
}

func (i *UsbKvmDeviceInstance) setAuxStatus(status kvmaux.Status) {
	i.mu.Lock()
	before := i.auxStatus
	i.auxStatus = status
	if before.USBSide != status.USBSide {
		i.sideSince = time.Now()
	}
	i.mu.Unlock()
	if before.USBSide != status.USBSide {
		i.wakeDrive()
		i.changed()
	}
	if before.PowerLEDOn != status.PowerLEDOn || before.HDDLEDOn != status.HDDLEDOn {
		i.publishLights(status)
	}
}

// refreshAux reads the state again after a command.
func (i *UsbKvmDeviceInstance) refreshAux(c *kvmaux.AuxMcu) {
	if status, err := c.GetStatus(); err == nil {
		i.setAuxStatus(status)
	}
}

func (a *auxDriver) update(devices) {}

func (a *auxDriver) stop() {
	i := a.unit
	i.mu.Lock()
	i.auxMCUController = nil
	i.auxStatus = kvmaux.Status{}
	i.mu.Unlock()
	a.cancel()
	i.publishLights(kvmaux.Status{})
	closeInTime("the AUX chip", a.c.Close)
}

// closeInTime does not wait forever: closing a CDC ACM port can hang in the
// kernel.
func closeInTime(what string, close func() error) {
	done := make(chan error, 1)
	go func() { done <- close() }()
	select {
	case <-done:
	case <-time.After(closeTimeout):
		log.Printf("Closing %s takes too long, going on without waiting\n", what)
	}
}

/* ---- Capture card ---- */

type videoDriver struct {
	unit   *UsbKvmDeviceInstance
	cancel context.CancelFunc
}

func (v *videoDriver) start(ctx context.Context, d devices, fresh bool) (<-chan error, error) {
	i := v.unit
	i.mu.Lock()
	c := i.usbCaptureDevice
	res := i.wanted
	i.mu.Unlock()

	if c == nil {
		var err error
		c, err = usbcapture.NewInstance(&usbcapture.Config{
			VideoDeviceName: d.main.Name,
			AudioDeviceName: d.sound.Name,
			AudioConfig:     usbcapture.GetDefaultAudioConfig(),
			VideoConfig:     &usbcapture.VideoConfig{UseH264: true, H264Profile: "1080p"},
		})
		if err != nil {
			return nil, err
		}
	} else {
		c.SetDevices(d.main.Name, d.sound.Name)
		if fresh {
			if err := c.RefreshFormats(); err != nil {
				return nil, err
			}
		}
	}
	if !c.Supports(res) {
		// Another capture card than before, or one without the default rate
		now := c.Closest(res)
		log.Printf("Port %s: the capture card does not offer %v, using %v\n", i.uuid, res, now)
		res = now
	}

	lost := make(chan error, 1)
	c.OnLost(func(err error) {
		if err == nil {
			err = errors.New("the capture card stopped")
		}
		select {
		case lost <- err:
		default:
		}
	})
	i.noteCause(usbtree.VideoStart)
	if err := c.StartVideoCapture(&res); err != nil {
		return nil, err
	}
	i.mu.Lock()
	i.usbCaptureDevice = c
	i.resolution = res
	i.mu.Unlock()

	ctx, v.cancel = context.WithCancel(ctx)
	go v.pollSignal(ctx, c)
	return lost, nil
}

func (v *videoDriver) pollSignal(ctx context.Context, c *usbcapture.Instance) {
	ticker := time.NewTicker(signalPollInterval)
	defer ticker.Stop()
	i := v.unit
	last := usbcapture.SignalUnknown
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := c.Signal()
		settled := now == last // a black moment while the computer switches modes is no news
		last = now
		if now == usbcapture.SignalUnknown || !settled && now == usbcapture.SignalNone {
			continue
		}
		i.mu.Lock()
		same := i.signal == now || ctx.Err() != nil
		if !same {
			i.signal = now
		}
		i.mu.Unlock()
		if !same {
			i.changed()
		}
	}
}

func (v *videoDriver) update(d devices) {
	if c, err := v.unit.captureDevice(false); err == nil {
		c.SetDevices(d.main.Name, d.sound.Name)
	}
}

// stop keeps the capture object, so open streams go on when the card is back.
func (v *videoDriver) stop() {
	i := v.unit
	v.cancel()
	i.mu.Lock()
	c := i.usbCaptureDevice
	i.signal = usbcapture.SignalUnknown
	i.mu.Unlock()
	if err := c.StopVideoCapture(); err != nil {
		log.Printf("Port %s: %v\n", i.uuid, err)
	}
}

// RestartVideo closes the capture card and opens it again.
func (i *UsbKvmDeviceInstance) RestartVideo() error {
	if err := i.needs(settings.Video); err != nil {
		return err
	}
	i.closeWebRTCSession()
	if c, err := i.captureDevice(false); err == nil {
		c.StopAudioStreaming()
	}
	ctx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	defer cancel()
	return i.videoPart.restart(ctx)
}

// Resolution returns the current capture resolution.
func (i *UsbKvmDeviceInstance) Resolution() usbcapture.CaptureResolution {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.resolution
}

// ChangeResolution restarts the capture card with another resolution, and
// goes back to the old one if that fails. The port keeps it.
func (i *UsbKvmDeviceInstance) ChangeResolution(res usbcapture.CaptureResolution) error {
	c, err := i.captureDevice(true)
	if err != nil {
		return err
	}
	if !c.Supports(res) {
		return fmt.Errorf("the capture card does not offer %v", res)
	}
	i.mu.Lock()
	before := i.wanted
	i.wanted = res
	i.mu.Unlock()
	if err := i.RestartVideo(); err != nil {
		i.mu.Lock()
		i.wanted = before
		i.mu.Unlock()
		if again := i.RestartVideo(); again != nil {
			log.Printf("Port %s: going back to the old resolution failed: %v\n", i.uuid, again)
		}
		return err
	}
	i.changed()
	if err := i.storeResolution(res); err != nil {
		log.Printf("Port %s: the resolution is only used until the next start: %v\n", i.uuid, err)
	}
	return nil
}
