package automation

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"strconv"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

// maxText keeps typing below the time that proxies wait for an answer, about
// 100 seconds. A keyboard manages 45 to 60 characters per second.
const maxText = 3000

var portRoutes = []route{
	{"GET /key", auth.See, "", showKey},
	{"GET /ports", auth.See, "", listPorts},
	{"GET /ports/{name}", auth.See, "", showPort}, // not {port}, it works while a person has taken over,
	{"GET /ports/{port}/screen", auth.See, "Look at the screen", showScreen},
	{"GET /ports/{port}/screen/wait", auth.See, "Watch the screen", waitForScreen},
	{"POST /ports/{port}/screen/find", auth.See, "Look for a picture on the screen", findPicture},
	{"POST /ports/{port}/mouse", auth.Input, "Use the mouse", useMouse},
	{"POST /ports/{port}/type", auth.Input, "Type a text", typeText},
	{"POST /ports/{port}/keys", auth.Input, "Press keys", pressKeys},
	{"POST /ports/{port}/power", auth.Power, "Press a power button", usePower},
}

func showKey(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]string{"name": rq.Agent.Token.Name, "user": rq.Agent.Owner.Name, "host": rq.server.HostName()})
}

// portInfo is a port as scripts see it.
type portInfo struct {
	operate.Port
	InUseBy  string            `json:"in_use_by,omitempty"`
	PausedBy string            `json:"paused_by,omitempty"`
	May      []auth.Permission `json:"may,omitempty"` // not in events
}

func infoOf(o *operate.Operator, p operate.Port) portInfo {
	s := o.StateOf(p)
	return portInfo{Port: p, InUseBy: s.InUseBy, PausedBy: s.Paused}
}

func (rq *request) port(p operate.Port) portInfo {
	info := infoOf(rq.Operator, p)
	info.May = operate.Allowed(rq.Agent, p.ID)
	return info
}

func (rq *request) allPorts() []portInfo {
	list := []portInfo{}
	for _, p := range rq.Ports() {
		list = append(list, rq.port(p))
	}
	return list
}

func listPorts(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]any{"ports": rq.allPorts()})
}

func showPort(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	p, err := rq.FindPort(rq.r.PathValue("name"))
	if err != nil {
		return err
	}
	return rq.reply(http.StatusOK, rq.port(p))
}

/* ---- Screen ---- */

// part reads the parameters for a part of the screen, empty for all of it.
func (rq *request) part() image.Rectangle {
	given := false
	for _, name := range []string{"x", "y", "width", "height"} {
		given = given || rq.query.Has(name)
	}
	if !given {
		return image.Rectangle{}
	}
	const most = 1 << 16
	x, y, w, h := rq.whole("x", 0), rq.whole("y", 0), rq.whole("width", 0), rq.whole("height", 0)
	if (min(x, y) < 0 || min(w, h) < 1 || max(x, y, w, h) > most) && rq.wrong == nil {
		rq.wrong = bad("a part of the screen needs x, y, width and height")
	}
	return image.Rect(int(x), int(y), int(x+w), int(y+h))
}

func showScreen(rq *request) error {
	part, format := rq.part(), rq.text("format", "jpeg")
	if err := rq.parameters(); err != nil {
		return err
	}
	if format != "jpeg" && format != "png" {
		return bad("format can be jpeg, png")
	}
	screen, err := rq.Screen(rq.ctx)
	if err != nil {
		return err
	}
	raw := screen.JPEG() // as it comes from the capture card, nothing gets lost
	if format == "png" || !part.Empty() {
		img, err := screen.Image()
		if err != nil {
			return err
		}
		if !part.Empty() {
			b := img.Bounds()
			if part = part.Add(b.Min); !part.In(b) {
				return bad("this part is not on the screen, which has %d x %d pixels", b.Dx(), b.Dy())
			}
			img = img.(*image.YCbCr).SubImage(part)
		}
		var file bytes.Buffer
		if format == "png" {
			err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&file, img)
		} else {
			err = jpeg.Encode(&file, img, &jpeg.Options{Quality: 92})
		}
		if err != nil {
			return err
		}
		raw = file.Bytes()
	}
	if part.Empty() {
		rq.Saw(screen)
	}
	rq.w.Header().Set("Content-Type", "image/"+format)
	rq.w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	out := rq.output()
	defer out.close()
	_, _ = out.Write(raw)
	return nil
}

func since(start time.Time) float64 { return float64(time.Since(start).Milliseconds()) / 1000 }

func waitForScreen(rq *request) error {
	until, most, start := rq.text("until", "change"), rq.seconds("seconds", 30), time.Now()
	if err := rq.parameters(); err != nil {
		return err
	}
	var happened bool
	var err error
	switch until {
	case "change":
		_, happened, err = rq.WaitForChange(rq.ctx, most)
	case "still":
		_, happened, err = rq.WaitUntilStill(rq.ctx, operate.StillAfter, most)
	default:
		return bad("until can be change, still")
	}
	if err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]any{until: happened, "seconds": since(start)})
}

func findPicture(rq *request) error {
	search := operate.Search{Part: rq.part(), Match: rq.number("match", operate.DefaultMatch), Gone: rq.flag("gone"), Most: rq.seconds("seconds", 0)}
	if err := rq.parameters(); err != nil {
		return err
	}
	raw, err := rq.small(operate.MaxPicture)
	if err != nil {
		return err
	}
	if search.Picture, err = operate.ReadPicture(raw); err != nil {
		return err
	}
	start := time.Now()
	best, found, err := rq.FindPicture(rq.ctx, search)
	if err != nil {
		return err
	}
	result := struct {
		Found   bool           `json:"found"`
		Seconds float64        `json:"seconds"`
		Place   *operate.Place `json:"place,omitempty"`  // where it is
		Center  *point         `json:"center,omitempty"` // for a click
		Best    *operate.Place `json:"best,omitempty"`   // the most similar place, if it is not good enough
	}{Found: found, Seconds: since(start)}
	if found {
		result.Place, result.Center = best, &point{best.X + best.Width/2, best.Y + best.Height/2}
	} else {
		result.Best = best
	}
	return rq.reply(http.StatusOK, result)
}

type point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

/* ---- Input and power ---- */

func useMouse(rq *request) error {
	var in struct {
		Action    string `json:"action"`
		X         int    `json:"x"`
		Y         int    `json:"y"`
		ToX       *int   `json:"to_x"`
		ToY       *int   `json:"to_y"`
		Button    string `json:"button"`
		Direction string `json:"direction"`
		Amount    int    `json:"amount"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.Mouse(rq.ctx, operate.Mouse{Action: in.Action, X: in.X, Y: in.Y, ToX: in.ToX, ToY: in.ToY,
		Button: in.Button, Direction: in.Direction, Amount: in.Amount}))
}

func typeText(rq *request) error {
	var in struct {
		Text string `json:"text"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.Type(rq.ctx, in.Text, maxText))
}

func pressKeys(rq *request) error {
	var in struct {
		Keys          string  `json:"keys"`
		Times         int     `json:"times"`
		RepeatSeconds float64 `json:"repeat_seconds"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.Press(rq.ctx, in.Keys, in.Times, in.RepeatSeconds))
}

func usePower(rq *request) error {
	var in struct {
		Action string `json:"action"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.Power(rq.ctx, in.Action))
}
