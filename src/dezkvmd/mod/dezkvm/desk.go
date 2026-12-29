package dezkvm

/*
	desk.go - who watches and controls a port unit

	mod/control has the rules. A page takes part with its keyboard websocket,
	and sends the random ID it was given at the start also with its video and
	sound requests. Everybody who may see the port can watch over MJPEG.
*/

import (
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
)

// clientIDFromRequest returns the ?client= ID of a request.
func clientIDFromRequest(r *http.Request) string {
	return r.URL.Query().Get("client")
}

// Desk decides who has keyboard and mouse.
func (i *UsbKvmDeviceInstance) Desk() *control.Desk { return i.desk }

// deskChanged also switches the status LED of the unit, which is on while
// somebody is there.
func (i *UsbKvmDeviceInstance) deskChanged() {
	v := i.desk.View()
	on := v.Person != "" || v.Agent != ""
	if i.statusLED.Swap(on) != on {
		go i.showStatusLED()
	}
	// Whoever lost the port does not keep its only WebRTC stream
	i.webrtcMu.Lock()
	client, streams := i.webrtcClientID, i.webrtcSession != nil
	i.webrtcMu.Unlock()
	if streams && !i.desk.IsMain(client) {
		go i.closeWebRTCSessionOf(client)
	}
	i.changed()
}

func (i *UsbKvmDeviceInstance) showStatusLED() {
	aux, err := i.auxController()
	if err != nil {
		return // it is set when the AUX chip is back
	}
	i.ledMu.Lock()
	defer i.ledMu.Unlock()
	pattern := kvmaux.StatusLEDOff
	if i.statusLED.Load() {
		pattern = kvmaux.StatusLEDOn
	}
	_ = aux.SetStatusLED(pattern)
}

// HandleHIDEvents is the keyboard and mouse connection of a page. took is
// called after the page took over from somebody. The connection ends with the
// context of the request.
func (d *DezkVM) HandleHIDEvents(w http.ResponseWriter, r *http.Request, instanceUuid string, who control.Person, took func(from string)) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	keyboard, err := targetInstance.Keyboard()
	if err != nil {
		unavailable(w, err)
		return
	}
	id := clientIDFromRequest(r)
	keyboard.ServePage(w, r, func() *control.Page { return targetInstance.desk.Enter(id, who) }, took)
}

// ForgetAgent ends the work of an agent on all ports, after its access token
// was deleted.
func (d *DezkVM) ForgetAgent(tokenID string) {
	for _, i := range d.instances() {
		i.desk.Forget(tokenID)
	}
}
