package dezkvm

/*
	manager.go - finds the port units and keeps them running

	The USB devices are looked at when the kernel reports a change, when a part
	fails and every 30 seconds. Units come and go while dezkvmd runs. A unit
	that was seen once stays in the list until it is forgotten.
*/

import (
	"context"
	"errors"
	"log"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

const (
	rescanInterval = 30 * time.Second
	// Changes that come together are sent to the pages as one
	publishDelay = 100 * time.Millisecond

	identifyRetry = 5 * time.Second
	identifyTries = 5
	// A unit whose AUX chip does not answer is shown after this time
	unknownUnitDelay = 10 * time.Second
)

var errUnknownPort = errors.New("there is no such port")

// NewKvmHostInstance creates the manager with all port units it knows. They
// start running with Start.
func NewKvmHostInstance(option RuntimeOptions) *DezkVM {
	if option.SysFS == "" {
		option.SysFS = "/sys"
	}
	d := &DezkVM{
		option:  option,
		wake:    make(chan struct{}, 1),
		units:   map[string]*UsbKvmDeviceInstance{},
		dirty:   map[*UsbKvmDeviceInstance]bool{},
		publish: make(chan struct{}, 1),
	}
	for id := range option.Settings.Ports() {
		d.units[id] = newUnit(d, id)
	}
	return d
}

// Start looks for port units and runs them until Close.
func (d *DezkVM) Start() {
	if err := d.option.Root.Forget(""); err != nil {
		log.Printf("Cleaning up old USB drives failed: %v\n", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	for _, i := range d.instances() {
		i.run(ctx)
	}
	troubles := make(chan string, 16)
	d.background(func() { d.supervise(ctx, troubles) })
	d.background(func() { d.publishChanges(ctx) })
	d.background(func() {
		if err := usbtree.Watch(ctx, d.Rescan); err != nil {
			log.Printf("The kernel does not report USB changes, they are only noticed every %v: %v\n", rescanInterval, err)
		}
	})
	d.background(func() {
		kernelLog, err := d.option.Root.KernelLog()
		if err != nil {
			log.Printf("The kernel log cannot be read, so the check for bad cables only sees lost connections: %v\n", err)
			return
		}
		defer kernelLog.Close()
		usbtree.WatchKernelLog(ctx, kernelLog, func(path string) {
			select {
			case troubles <- path:
			case <-ctx.Done():
			}
		})
	})
}

func (d *DezkVM) background(work func()) {
	d.done.Add(1)
	go func() {
		defer d.done.Done()
		work()
	}()
}

// Close stops all port units.
func (d *DezkVM) Close() error {
	if d.cancel == nil {
		return nil
	}
	d.cancel()
	d.done.Wait()
	closed := make(chan struct{})
	units := d.instances()
	for _, i := range units {
		go func() {
			i.close()
			closed <- struct{}{}
		}()
	}
	for range units {
		<-closed
	}
	return nil
}

// Rescan looks at the USB devices soon. It does not wait.
func (d *DezkVM) Rescan() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *DezkVM) instances() []*UsbKvmDeviceInstance {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]*UsbKvmDeviceInstance, 0, len(d.units))
	for _, i := range d.units {
		out = append(out, i)
	}
	return out
}

func (d *DezkVM) isSettled() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.settled
}

// GetInstanceByUUID returns a port unit, also if it is unplugged.
func (d *DezkVM) GetInstanceByUUID(uuid string) (*UsbKvmDeviceInstance, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if i, ok := d.units[uuid]; ok {
		return i, nil
	}
	return nil, errUnknownPort
}

// Forget removes an unplugged port unit and its settings.
func (d *DezkVM) Forget(uuid string) error {
	i, err := d.GetInstanceByUUID(uuid)
	if err != nil {
		return err
	}
	if i.connected() {
		return errors.New("this port unit is connected, unplug it first")
	}
	if err := d.option.Settings.ForgetPort(uuid); err != nil {
		return err
	}
	d.remove(i)
	return nil
}

func (d *DezkVM) remove(i *UsbKvmDeviceInstance) {
	d.mu.Lock()
	delete(d.units, i.uuid)
	d.mu.Unlock()
	i.publish("port_removed", nil)
	go i.close()
}

// SettingsRestored takes over the stored settings after a backup was
// restored.
func (d *DezkVM) SettingsRestored() {
	for _, i := range d.instances() {
		if _, known := d.option.Settings.Port(i.uuid); !known && !i.temporary() {
			if !i.connected() {
				d.remove(i)
				continue
			}
			i.rememberPlace()
		}
		i.loadPreferences()
		i.loadConnections()
		go i.useWantedResolution()
		i.mu.Lock()
		c, prefs := i.usbKVMController, i.preferences
		i.mu.Unlock()
		if c != nil {
			applyPreferences(c, prefs)
		}
		i.changed()
	}
	d.Rescan() // adds the units that only the backup knows
}

/* ---- Finding the units ---- */

// auxIdentity is what an ACM device answered.
type auxIdentity struct {
	asking bool
	tries  int
	next   time.Time // when to ask again
	uuid   string    // set if it is the AUX chip of a port unit
	other  bool      // something else, e.g. a display
	unit   string    // ID of the unit it was given to
}

func (a *auxIdentity) known() bool { return a.uuid != "" || a.other }

type auxAnswer struct {
	gen  string
	uuid string
	err  error
}

// finder is the state of the search. Only supervise uses it.
type finder struct {
	d       *DezkVM
	last    usbtree.Snapshot
	aux     map[string]*auxIdentity // by Gen
	unknown map[string]time.Time    // hubs without an AUX chip that answers, since when
	answers chan auxAnswer
	ask     func(name string) (uuid string, err error)
}

func newFinder(d *DezkVM) *finder {
	return &finder{d: d, aux: map[string]*auxIdentity{}, unknown: map[string]time.Time{},
		answers: make(chan auxAnswer), ask: askForUUID}
}

// askForUUID returns the ID of the port unit an ACM device belongs to, "" if
// it is another device.
func askForUUID(name string) (string, error) {
	category, _, uuid, err := sniffDeviceType(name)
	if err != nil || category != DeviceCatergoryKVMPort {
		return "", err
	}
	return uuid, nil
}

func (d *DezkVM) supervise(ctx context.Context, troubles <-chan string) {
	f := newFinder(d)
	regular := time.NewTicker(rescanInterval)
	defer regular.Stop()
	for {
		again := f.scan(ctx, usbtree.Scan(d.option.SysFS), time.Now())
		var retry <-chan time.Time
		if again > 0 {
			retry = time.After(again)
		}
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-retry:
		case a := <-f.answers:
			f.answered(a, time.Now())
		case path := <-troubles:
			for _, i := range d.instances() {
				i.trouble(path, time.Now())
			}
		case <-regular.C:
			for _, i := range d.instances() {
				i.changed() // some states depend on the time
			}
		}
	}
}

func (f *finder) answered(a auxAnswer, now time.Time) {
	id := f.aux[a.gen]
	if id == nil {
		return // unplugged meanwhile
	}
	id.asking = false
	id.tries++
	switch {
	case a.err != nil:
		id.next = now.Add(identifyRetry)
		log.Printf("%v (attempt %d of %d)\n", a.err, id.tries, identifyTries)
	case a.uuid == "":
		id.other = true
	default:
		id.uuid = a.uuid
	}
}

// scan compares the USB devices with the units. It returns when to look again
// at the latest, 0 for no special time.
func (f *finder) scan(ctx context.Context, s usbtree.Snapshot, now time.Time) time.Duration {
	if lost := usbtree.Changes(f.last, s); len(lost) > 0 {
		for _, i := range f.d.instances() {
			i.lost(lost, now)
		}
	}
	f.last = s

	again := time.Duration(0)
	soon := func(at time.Time) {
		if wait := max(at.Sub(now), 10*time.Millisecond); again == 0 || wait < again {
			again = wait
		}
	}

	// Ask every new ACM device what it is
	connected := map[string]bool{}
	var asking []string // USB positions that may still turn out to be an AUX chip
	for _, n := range s.Nodes {
		if n.Kind != usbtree.ACM {
			continue
		}
		connected[n.Gen] = true
		id := f.aux[n.Gen]
		if id == nil {
			id = &auxIdentity{}
			f.aux[n.Gen] = id
		}
		if !id.known() && !id.asking && id.tries < identifyTries {
			if id.next.After(now) {
				soon(id.next)
			} else {
				id.asking = true
				go func() {
					uuid, err := f.ask(n.Name)
					select {
					case f.answers <- auxAnswer{n.Gen, uuid, err}:
					case <-ctx.Done():
					}
				}()
			}
		}
		if !id.known() && id.tries == 0 {
			asking = append(asking, n.Path)
		}
	}
	for gen := range f.aux {
		if !connected[gen] {
			delete(f.aux, gen)
		}
	}

	groups := usbtree.Group(s, func(n usbtree.Node) bool { return f.aux[n.Gen] != nil && f.aux[n.Gen].uuid != "" })
	found := map[string]usbtree.Unit{}
	for _, u := range groups {
		if u.AUX.Name != "" {
			found[f.idOf(u)] = u
		}
	}
	seen := map[string]bool{}
	for _, u := range groups {
		if u.AUX.Name != "" {
			continue
		}
		pending := false
		for _, path := range asking {
			pending = pending || usbtree.Under(path, u.Hub)
		}
		id := f.d.unitAt(u.Hub, found)
		if pending {
			// Only the AUX chip of a running unit may have restarted
			if i, err := f.d.GetInstanceByUUID(id); err == nil && i.connected() {
				found[id] = u
			}
			continue
		}
		if id == "" {
			seen[u.Hub] = true
			if f.unknown[u.Hub].IsZero() {
				f.unknown[u.Hub] = now
			}
			if at := f.unknown[u.Hub].Add(unknownUnitDelay); at.After(now) {
				soon(at)
				continue
			}
			id = temporaryPrefix + u.Hub
		}
		found[id] = u
	}
	for hub := range f.unknown {
		if !seen[hub] {
			delete(f.unknown, hub)
		}
	}
	f.d.setUnits(ctx, found, len(asking) == 0)
	return again
}

// idOf returns the ID of a unit whose AUX chip answered. Two units may have
// the same UUID if it was compiled into their firmware: the second one gets
// its USB position added.
func (f *finder) idOf(u usbtree.Unit) string {
	id := f.aux[u.AUX.Gen]
	if id.unit != "" {
		return id.unit
	}
	taken := false
	for _, other := range f.aux {
		taken = taken || other.unit == id.uuid
	}
	second := id.uuid + "_" + u.Hub
	_, stored := f.d.option.Settings.Port(second)
	id.unit = id.uuid
	if taken || stored {
		id.unit = second
		log.Printf("Two port units have the UUID %s, the one at USB %s is called %s\n", id.uuid, u.Hub, second)
	}
	return id.unit
}

// unitAt returns the unit that was last seen at a USB position and is not
// somewhere else now.
func (d *DezkVM) unitAt(hub string, found map[string]usbtree.Unit) string {
	for id, p := range d.option.Settings.Ports() {
		if _, elsewhere := found[id]; p.LastPath == hub && !elsewhere {
			return id
		}
	}
	return ""
}

// setUnits hands the devices to the units, adding new units.
func (d *DezkVM) setUnits(ctx context.Context, found map[string]usbtree.Unit, complete bool) {
	d.mu.Lock()
	firstScan := complete && !d.settled
	d.settled = d.settled || complete
	stored := d.option.Settings.Ports()
	for id := range found {
		if _, ok := d.units[id]; !ok {
			d.units[id] = newUnit(d, id)
			d.units[id].run(ctx)
		}
	}
	for id := range stored { // from a restored backup
		if _, ok := d.units[id]; !ok {
			d.units[id] = newUnit(d, id)
			d.units[id].run(ctx)
		}
	}
	d.mu.Unlock()

	// Take devices away first: they may move from one unit to another
	units := d.instances()
	for _, i := range units {
		if _, ok := found[i.uuid]; ok {
			continue
		}
		i.setDevices(usbtree.Unit{})
		if i.temporary() {
			d.remove(i)
		}
	}
	for _, i := range units {
		if u, ok := found[i.uuid]; ok {
			i.setDevices(u)
		}
		if firstScan {
			i.changed()
		}
	}
}

/* ---- Telling the pages ---- */

func (d *DezkVM) markDirty(i *UsbKvmDeviceInstance) {
	d.dirtyMu.Lock()
	d.dirty[i] = true
	d.dirtyMu.Unlock()
	select {
	case d.publish <- struct{}{}:
	default:
	}
}

func (d *DezkVM) publishChanges(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.publish:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(publishDelay):
		}
		d.dirtyMu.Lock()
		dirty := d.dirty
		d.dirty = map[*UsbKvmDeviceInstance]bool{}
		d.dirtyMu.Unlock()
		for i := range dirty {
			if known, err := d.GetInstanceByUUID(i.uuid); err == nil && known == i {
				i.publishView()
			}
		}
	}
}

/* ---- For the debug tools ---- */

// FoundUnit is a port unit found by Discover.
type FoundUnit struct {
	UUID string `json:"uuid"`
	usbtree.Unit
}

// Discover looks for port units without using them. A unit that a running
// dezkvmd uses does not answer, so it is listed without its ID.
func Discover() []FoundUnit {
	s := usbtree.Scan("/sys")
	ids := map[string]string{}
	for _, n := range s.Nodes {
		if n.Kind != usbtree.ACM {
			continue
		}
		uuid, err := askForUUID(n.Name)
		if err != nil {
			log.Println(err)
		}
		ids[n.Gen] = uuid
	}
	var out []FoundUnit
	for _, u := range usbtree.Group(s, func(n usbtree.Node) bool { return ids[n.Gen] != "" }) {
		out = append(out, FoundUnit{ids[u.AUX.Gen], u})
	}
	return out
}
