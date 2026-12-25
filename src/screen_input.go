package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
)

// screenControl is the keyboard and mouse of the share that is open now.
// Fractions run from 0 at the left or top of the picture to 1 at the opposite edge.
type screenControl struct {
	mu     sync.Mutex
	w, h   int
	click  func(x, y float64, button string) error
	scroll func(x, y float64, dy int) error
	key    func(name string) error
	text   func(s string) error
}

func (c *screenControl) setSize(w, h int) {
	if c == nil || w < 1 || h < 1 {
		return
	}
	c.mu.Lock()
	c.w, c.h = w, h
	c.mu.Unlock()
}

func (c *screenControl) size() (int, int) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.w, c.h
}

var screenDesk struct {
	mu   sync.Mutex
	ctrl *screenControl
}

func attachScreenControl(c *screenControl) {
	screenDesk.mu.Lock()
	screenDesk.ctrl = c
	screenDesk.mu.Unlock()
}

func detachScreenControl(c *screenControl) {
	screenDesk.mu.Lock()
	if screenDesk.ctrl == c {
		screenDesk.ctrl = nil
	}
	screenDesk.mu.Unlock()
}

func currentScreenControl() *screenControl {
	screenDesk.mu.Lock()
	defer screenDesk.mu.Unlock()
	return screenDesk.ctrl
}

func screenInputShared() bool {
	return currentScreenControl() != nil
}

func screenShareCaption() string {
	w, h := screenFrameSize()
	return screenShareCaptionFor(w, h)
}

func screenShareCaptionFor(w, h int) string {
	text := "This is the live screen share. The current picture is included in this message and replaces any earlier frame."
	if w > 0 && h > 0 {
		text += fmt.Sprintf(" The picture is %d x %d pixels; it may be scaled differently from the physical display.", w, h)
	}
	text += " x and y are fractions of the whole picture, using the TOP-LEFT corner as origin: x=0 is the left edge, x=1 the right edge, y=0 is the top edge, y=1 is the bottom edge (y increases downward). Never invert y and never convert them to pixels of another screenshot."
	if screenInputShared() {
		text += " Keyboard and mouse are shared. screen_actions runs a sequence of click, type, key, and scroll steps in one call (for example click a field, type text, then press enter); screen_click, screen_scroll, screen_key, and screen_type also act on this picture; call screen_frame after actions to verify the result. If a screen action fails or has no visible effect, report the problem to the user instead of taking screenshots or injecting input from the shell, xdotool, ydotool, wtype, or D-Bus."
	}
	return text
}

func screenToolDefs() []map[string]any {
	num := func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	frac := "Fraction of the whole shared picture. Coordinate origin is the TOP-LEFT corner: x=0 is the left edge, x=1 the right edge; y=0 is the TOP edge, y=1 the BOTTOM edge (y increases downward). Never invert y. Not a pixel and never relative to another screenshot."
	return []map[string]any{
		toolDef("screen_frame", "Get a fresh frame of the shared screen, optionally cropped. x and y are the crop origin and w and h the crop size as fractions of the picture; set w and h to 0 for the full picture. Small crops are enlarged for readability. The frame is attached as image input to the next request with its pixel size. Call it after a click, scroll, key, or typing to check whether the action had the expected effect. Does not require keyboard and mouse to be shared; without a running screen share it says so.", map[string]any{
			"x": num("Crop origin x as a fraction from 0 to 1; ignored when w and h are 0."),
			"y": num("Crop origin y as a fraction from 0 to 1; ignored when w and h are 0."),
			"w": num("Crop width as a fraction from 0 to 1; 0 means the full picture."),
			"h": num("Crop height as a fraction from 0 to 1; 0 means the full picture."),
		}, "x", "y", "w", "h"),
		toolDef("screen_annotate", "Draw a temporary highlight box with a label on the shared screen preview, or clear all annotations. x, y, w, and h are fractions; w or h of 0 clears annotations. This only affects the preview overlay, not the user's desktop.", map[string]any{
			"x":     num("Box origin x as a fraction from 0 to 1."),
			"y":     num("Box origin y as a fraction from 0 to 1."),
			"w":     num("Box width as a fraction from 0 to 1; 0 clears annotations."),
			"h":     num("Box height as a fraction from 0 to 1; 0 clears annotations."),
			"label": str("Short label for the box, or empty."),
		}, "x", "y", "w", "h", "label"),
		toolDef("screen_click", "Click in the shared picture. Keyboard and mouse must be shared. x and y are fractions of that picture, from 0 to 1.", map[string]any{
			"x":      num(frac),
			"y":      num(frac),
			"button": str("left, right, or middle"),
		}, "x", "y", "button"),
		toolDef("screen_scroll", "Scroll in the shared picture. Positive dy moves the page down. x and y are fractions from 0 to 1.", map[string]any{
			"x":  num(frac),
			"y":  num(frac),
			"dy": map[string]any{"type": "integer", "description": "Wheel steps. Positive moves the page down. Negative moves it up."},
		}, "x", "y", "dy"),
		toolDef("screen_key", "Press one key in the shared picture. Use enter, escape, tab, backspace, delete, left, right, up, down, home, end, pageup, pagedown, or space.", map[string]any{
			"key": str("Key name"),
		}, "key"),
		toolDef("screen_type", "Type text into the shared picture, as if the keys were pressed. Use screen_key for Enter and the arrow keys.", map[string]any{
			"text": str("Characters to type"),
		}, "text"),
		toolDef("screen_actions", "Run several keyboard and mouse actions in order in one call: click, type text, press a key, or scroll. Use this to click a field, type text, and press enter (for example to send a chat message) without a separate model round between each step. Coordinates are fractions of the whole shared picture with the TOP-LEFT corner as origin. Keyboard and mouse must be shared. Call screen_frame afterwards to verify the result.", map[string]any{
			"actions": map[string]any{
				"type":        "array",
				"description": `Ordered actions. Each item sets type ("click", "type", "key", or "scroll") and all fields; strict schemas require every field, so put "" or 0 in fields the action does not use. click uses x, y, and button (left, right, or middle); type uses text; key uses key (enter, escape, tab, backspace, delete, left, right, up, down, home, end, pageup, pagedown, or space); scroll uses x, y, and dy. Example: {"type":"click","x":0.5,"y":0.5,"button":"left","text":"","key":"","dy":0}, {"type":"type","x":0,"y":0,"button":"","text":"hello","key":"","dy":0}, {"type":"key","x":0,"y":0,"button":"","text":"","key":"enter","dy":0}.`,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   map[string]any{"type": "string", "description": "click, type, key, or scroll", "enum": []any{"click", "type", "key", "scroll"}},
						"x":      num("click/scroll: " + frac + " Ignored for type/key (use 0)."),
						"y":      num("click/scroll: " + frac + " Ignored for type/key (use 0)."),
						"button": str("click: left, right, or middle (default left). Ignored for type/key/scroll (use \"\")."),
						"text":   str("type: characters to type. Ignored for click/key/scroll (use \"\")."),
						"key":    str("key: enter, escape, tab, backspace, delete, left, right, up, down, home, end, pageup, pagedown, or space. Ignored for click/type/scroll (use \"\")."),
						"dy":     map[string]any{"type": "integer", "description": "scroll: wheel steps; positive moves the page down. Ignored for click/type/key (use 0)."},
					},
					"required":             []string{"type", "x", "y", "button", "text", "key", "dy"},
					"additionalProperties": false,
				},
			},
		}, "actions"),
	}
}

func screenTool(name string) bool {
	switch name {
	case "screen_frame", "screen_annotate", "screen_click", "screen_scroll", "screen_key", "screen_type", "screen_actions":
		return true
	default:
		return false
	}
}

type screenActionStep struct {
	Type   string  `json:"type"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Button string  `json:"button"`
	Text   string  `json:"text"`
	Key    string  `json:"key"`
	Dy     int     `json:"dy"`
}

const screenVerifyHint = "Call screen_frame to verify the result. If the action had no effect, report the problem to the user instead of taking screenshots or injecting input from the shell, xdotool, ydotool, wtype, or D-Bus."

var screenAct sync.Mutex
var screenOpDone <-chan struct{}
var screenOpPause func() error

func screenAbortErr() error {
	return context.Canceled
}

func screenOpAborted() bool {
	if screenOpDone == nil {
		return false
	}
	select {
	case <-screenOpDone:
		return true
	default:
		return false
	}
}

// screenOpProceed stops on cancellation and waits while the run is paused.
func screenOpProceed() error {
	if screenOpAborted() {
		return context.Canceled
	}
	if screenOpPause != nil {
		return screenOpPause()
	}
	return nil
}

func screenActionTool(name string) bool {
	switch name {
	case "screen_click", "screen_scroll", "screen_key", "screen_type", "screen_actions":
		return true
	default:
		return false
	}
}

func runScreenTool(ctx context.Context, name, args string) string {
	if name == "screen_frame" {
		var a struct {
			X, Y, W, H float64
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		jpeg := latestScreenJPEG()
		if len(jpeg) == 0 {
			return "No live screen frame yet. Ask the user to share a screen in Now, then call screen_frame again."
		}
		w, h := screenFrameSize()
		cropNote := ""
		if a.W > 0 && a.H > 0 {
			cropped, cw, ch, err := cropScreenJPEG(jpeg, a.X, a.Y, a.W, a.H)
			if err != nil {
				return "screen frame: " + err.Error()
			}
			jpeg, w, h = cropped, cw, ch
			cropNote = fmt.Sprintf(", crop x=%.3f y=%.3f w=%.3f h=%.3f", clampFrac(a.X), clampFrac(a.Y), clampFrac(a.W), clampFrac(a.H))
		}
		setPendingScreenFrame(jpeg, w, h)
		if w > 0 && h > 0 {
			return fmt.Sprintf("Fresh screen frame attached (%d x %d pixels%s). Check the result against it before the next action.", w, h, cropNote)
		}
		return "Fresh screen frame attached. Check the result against it before the next action."
	}
	if name == "screen_annotate" {
		var a struct {
			X, Y, W, H float64
			Label      string
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		if len(latestScreenJPEG()) == 0 && !screenInputShared() {
			return "No live screen share to annotate."
		}
		if a.W <= 0 || a.H <= 0 {
			return "Annotations cleared."
		}
		if len([]rune(strings.TrimSpace(a.Label))) > 120 {
			return "label is too long"
		}
		return "Annotated."
	}
	screenAct.Lock()
	defer screenAct.Unlock()
	screenOpDone = nil
	screenOpPause = nil
	if ctx != nil {
		screenOpDone = ctx.Done()
		if ctl := taskControlFromContext(ctx); ctl != nil {
			screenOpPause = func() error { return ctl.waitIfPaused(ctx) }
		}
	}
	defer func() {
		screenOpDone = nil
		screenOpPause = nil
	}()
	if err := screenOpProceed(); err != nil {
		return "Screen action cancelled."
	}
	ctrl := currentScreenControl()
	if ctrl == nil {
		return "Keyboard and mouse are not shared. Turn them on while a screen is shared."
	}
	switch name {
	case "screen_click":
		var a struct {
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
			Button string  `json:"button"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		button := strings.ToLower(strings.TrimSpace(a.Button))
		if button == "" {
			button = "left"
		}
		if button != "left" && button != "right" && button != "middle" {
			return "button must be left, right, or middle"
		}
		if ctrl.click == nil {
			return "Keyboard and mouse are not shared."
		}
		if err := ctrl.click(clampFrac(a.X), clampFrac(a.Y), button); err != nil {
			if errors.Is(err, context.Canceled) || screenOpAborted() {
				return "Screen action cancelled."
			}
			return "screen click: " + err.Error()
		}
		return "Clicked. " + screenVerifyHint
	case "screen_scroll":
		var a struct {
			X  float64 `json:"x"`
			Y  float64 `json:"y"`
			Dy int     `json:"dy"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		if a.Dy > 10 {
			a.Dy = 10
		}
		if a.Dy < -10 {
			a.Dy = -10
		}
		if ctrl.scroll == nil {
			return "Keyboard and mouse are not shared."
		}
		if err := ctrl.scroll(clampFrac(a.X), clampFrac(a.Y), a.Dy); err != nil {
			if errors.Is(err, context.Canceled) || screenOpAborted() {
				return "Screen action cancelled."
			}
			return "screen scroll: " + err.Error()
		}
		return "Scrolled. " + screenVerifyHint
	case "screen_key":
		var a struct {
			Key string `json:"key"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		key := canonicalScreenKey(a.Key)
		if key == "" {
			return "unknown key"
		}
		if ctrl.key == nil {
			return "Keyboard and mouse are not shared."
		}
		if err := ctrl.key(key); err != nil {
			if errors.Is(err, context.Canceled) || screenOpAborted() {
				return "Screen action cancelled."
			}
			return "screen key: " + err.Error()
		}
		return "Pressed " + key + ". " + screenVerifyHint
	case "screen_type":
		var a struct {
			Text string `json:"text"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return err.Error()
		}
		if strings.TrimSpace(a.Text) == "" {
			return "empty text"
		}
		if len([]rune(a.Text)) > 2000 {
			return "text is too long"
		}
		if ctrl.text == nil {
			return "Keyboard and mouse are not shared."
		}
		if err := ctrl.text(a.Text); err != nil {
			if errors.Is(err, context.Canceled) || screenOpAborted() {
				return "Screen action cancelled."
			}
			return "screen type: " + err.Error()
		}
		return "Typed. " + screenVerifyHint
	case "screen_actions":
		return runScreenActions(ctrl, args)
	default:
		return "unknown tool"
	}
}

func runScreenActions(ctrl *screenControl, args string) string {
	var a struct {
		Actions []screenActionStep `json:"actions"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return err.Error()
	}
	if len(a.Actions) == 0 {
		return "actions required"
	}
	if len(a.Actions) > 20 {
		return "too many actions (max 20)"
	}
	normalized := make([]screenActionStep, len(a.Actions))
	labels := make([]string, 0, len(a.Actions))
	totalText := 0
	for i, step := range a.Actions {
		step.Type = strings.ToLower(strings.TrimSpace(step.Type))
		switch step.Type {
		case "click":
			button := strings.ToLower(strings.TrimSpace(step.Button))
			if button == "" {
				button = "left"
			}
			if button != "left" && button != "right" && button != "middle" {
				return fmt.Sprintf("action %d: button must be left, right, or middle", i+1)
			}
			if ctrl.click == nil {
				return "Keyboard and mouse are not shared."
			}
			step.Button = button
		case "scroll":
			if step.Dy > 10 {
				step.Dy = 10
			}
			if step.Dy < -10 {
				step.Dy = -10
			}
			if ctrl.scroll == nil {
				return "Keyboard and mouse are not shared."
			}
		case "key":
			key := canonicalScreenKey(step.Key)
			if key == "" {
				return fmt.Sprintf("action %d: unknown key", i+1)
			}
			if ctrl.key == nil {
				return "Keyboard and mouse are not shared."
			}
			step.Key = key
		case "type":
			if strings.TrimSpace(step.Text) == "" {
				return fmt.Sprintf("action %d: empty text", i+1)
			}
			n := len([]rune(step.Text))
			if n > 2000 {
				return fmt.Sprintf("action %d: text is too long", i+1)
			}
			totalText += n
			if totalText > 4000 {
				return "text is too long"
			}
			if ctrl.text == nil {
				return "Keyboard and mouse are not shared."
			}
		default:
			return fmt.Sprintf("action %d: unknown type %q", i+1, step.Type)
		}
		normalized[i] = step
		labels = append(labels, step.Type)
	}
	for i, step := range normalized {
		if err := screenOpProceed(); err != nil {
			return "Screen action cancelled."
		}
		var err error
		switch step.Type {
		case "click":
			err = ctrl.click(clampFrac(step.X), clampFrac(step.Y), step.Button)
		case "scroll":
			err = ctrl.scroll(clampFrac(step.X), clampFrac(step.Y), step.Dy)
		case "key":
			err = ctrl.key(step.Key)
		case "type":
			err = ctrl.text(step.Text)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || screenOpAborted() {
				return "Screen action cancelled."
			}
			return fmt.Sprintf("screen actions step %d (%s): %v", i+1, step.Type, err)
		}
	}
	return fmt.Sprintf("Ran %d screen actions (%s). %s", len(normalized), strings.Join(labels, ", "), screenVerifyHint)
}

func clampFrac(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func screenPixel(frac float64, size int) int {
	if size <= 1 {
		return 0
	}
	frac = clampFrac(frac)
	return int(math.Round(frac * float64(size-1)))
}

type screenBounds struct {
	X, Y, W, H int
}

func pointInBounds(fx, fy float64, b screenBounds) (int, int) {
	if b.W < 1 {
		b.W = 1
	}
	if b.H < 1 {
		b.H = 1
	}
	return b.X + screenPixel(fx, b.W), b.Y + screenPixel(fy, b.H)
}

// windowsAbsolute maps a point on the virtual desktop into the 0..65535 range SendInput expects.
func windowsAbsolute(x, y, originX, originY, spanW, spanH int) (int32, int32) {
	ax, ay := 0, 0
	if spanW > 1 {
		ax = (x - originX) * 65535 / (spanW - 1)
	}
	if spanH > 1 {
		ay = (y - originY) * 65535 / (spanH - 1)
	}
	if ax < 0 {
		ax = 0
	}
	if ay < 0 {
		ay = 0
	}
	if ax > 65535 {
		ax = 65535
	}
	if ay > 65535 {
		ay = 65535
	}
	return int32(ax), int32(ay)
}

func canonicalScreenKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	switch s {
	case "return", "enter":
		return "enter"
	case "esc", "escape":
		return "escape"
	case "tab":
		return "tab"
	case "backspace", "back":
		return "backspace"
	case "delete", "del":
		return "delete"
	case "left", "arrowleft":
		return "left"
	case "right", "arrowright":
		return "right"
	case "up", "arrowup":
		return "up"
	case "down", "arrowdown":
		return "down"
	case "home":
		return "home"
	case "end":
		return "end"
	case "pageup", "pgup":
		return "pageup"
	case "pagedown", "pgdn":
		return "pagedown"
	case "space":
		return "space"
	default:
		return ""
	}
}

// jpegSize reads the frame size from a JPEG SOF marker.
func jpegSize(b []byte) (int, int, bool) {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 0, 0, false
	}
	i := 2
	for i+8 < len(b) {
		if b[i] != 0xff {
			i++
			continue
		}
		for i < len(b) && b[i] == 0xff {
			i++
		}
		if i >= len(b) {
			break
		}
		marker := b[i]
		i++
		if marker == 0xd8 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
			continue
		}
		if i+1 >= len(b) {
			break
		}
		if marker >= 0xc0 && marker <= 0xc3 && i+6 < len(b) {
			h := int(b[i+3])<<8 | int(b[i+4])
			w := int(b[i+5])<<8 | int(b[i+6])
			if w > 0 && h > 0 {
				return w, h, true
			}
		}
		n := int(b[i])<<8 | int(b[i+1])
		if n < 2 || i+n > len(b) {
			break
		}
		i += n
	}
	return 0, 0, false
}

// keysymForRune maps one typed character to an XKB keysym.
func keysymForRune(r rune) (int32, bool) {
	switch r {
	case '\n', '\r':
		return 0xff0d, true
	case '\t':
		return 0xff09, true
	}
	if r >= 0x20 && r <= 0x7e {
		return int32(r), true
	}
	if r > 0x7e && r <= 0x10ffff {
		return 0x01000000 + int32(r), true
	}
	return 0, false
}

func linuxKeysym(name string) (int32, bool) {
	switch name {
	case "enter":
		return 0xff0d, true
	case "escape":
		return 0xff1b, true
	case "tab":
		return 0xff09, true
	case "backspace":
		return 0xff08, true
	case "delete":
		return 0xffff, true
	case "left":
		return 0xff51, true
	case "up":
		return 0xff52, true
	case "right":
		return 0xff53, true
	case "down":
		return 0xff54, true
	case "home":
		return 0xff50, true
	case "end":
		return 0xff57, true
	case "pageup":
		return 0xff55, true
	case "pagedown":
		return 0xff56, true
	case "space":
		return 0x20, true
	default:
		return 0, false
	}
}

// emitScreenOverlay tells the UI where the agent acted or drew an annotation on
// the shared picture. Only successful screen tools call this.
func (a *Agent) emitScreenOverlay(item Item) {
	if a == nil || a.Emit == nil {
		return
	}
	if item.Name == "screen_actions" {
		var body struct {
			Actions []screenActionStep `json:"actions"`
		}
		if json.Unmarshal([]byte(item.Arguments), &body) == nil {
			for _, step := range body.Actions {
				var payload map[string]any
				switch strings.ToLower(strings.TrimSpace(step.Type)) {
				case "click":
					b := strings.ToLower(strings.TrimSpace(step.Button))
					if b == "" {
						b = "left"
					}
					payload = map[string]any{"kind": "screen_click", "tool": "screen_click", "x": clampFrac(step.X), "y": clampFrac(step.Y), "button": b}
				case "scroll":
					payload = map[string]any{"kind": "screen_scroll", "tool": "screen_scroll", "x": clampFrac(step.X), "y": clampFrac(step.Y), "dy": step.Dy}
				case "key":
					payload = map[string]any{"kind": "screen_key", "tool": "screen_key", "key": step.Key}
				case "type":
					text := step.Text
					if r := []rune(text); len(r) > 80 {
						text = string(r[:80]) + "…"
					}
					payload = map[string]any{"kind": "screen_type", "tool": "screen_type", "text": text}
				}
				if payload != nil {
					a.emitJSON("screen_overlay", payload)
				}
			}
		}
		return
	}
	var args map[string]any
	if json.Unmarshal([]byte(item.Arguments), &args) != nil || args == nil {
		args = map[string]any{}
	}
	payload := map[string]any{"kind": item.Name, "tool": item.Name}
	switch item.Name {
	case "screen_click":
		payload["x"], payload["y"] = clampFrac(argFloat(args["x"])), clampFrac(argFloat(args["y"]))
		b, _ := args["button"].(string)
		if b == "" {
			b = "left"
		}
		payload["button"] = b
	case "screen_scroll":
		payload["x"], payload["y"] = clampFrac(argFloat(args["x"])), clampFrac(argFloat(args["y"]))
		payload["dy"] = int(argFloat(args["dy"]))
	case "screen_key":
		if k, _ := args["key"].(string); k != "" {
			payload["key"] = k
		}
	case "screen_type":
		if t, _ := args["text"].(string); t != "" {
			r := []rune(t)
			if len(r) > 80 {
				t = string(r[:80]) + "…"
			}
			payload["text"] = t
		}
	case "screen_annotate":
		if argFloat(args["w"]) <= 0 || argFloat(args["h"]) <= 0 {
			payload["clear"] = true
		} else {
			payload["x"], payload["y"] = clampFrac(argFloat(args["x"])), clampFrac(argFloat(args["y"]))
			payload["w"], payload["h"] = clampFrac(argFloat(args["w"])), clampFrac(argFloat(args["h"]))
			if l, _ := args["label"].(string); l != "" {
				payload["label"] = l
			}
		}
	default:
		return
	}
	a.emitJSON("screen_overlay", payload)
}

func argFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}
