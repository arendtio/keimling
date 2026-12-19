package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"path/filepath"
	"strings"
	"testing"
)

func TestScreenToolDoesNothingUntilShared(t *testing.T) {
	detachScreenControl(currentScreenControl())
	got := runScreenTool(context.Background(), "screen_click", `{"x":0.5,"y":0.5,"button":"left"}`)
	if !strings.Contains(got, "not shared") {
		t.Fatalf("click: %s", got)
	}
	if runScreenTool(context.Background(), "screen_type", `{"text":"hi"}`) == "Typed." {
		t.Fatal("typed without a share")
	}
	if got := runScreenTool(context.Background(), "screen_frame", `{}`); !strings.Contains(got, "No live screen frame") {
		t.Fatalf("frame without share: %s", got)
	}
}

func TestScreenClickUsesFractions(t *testing.T) {
	var gotX, gotY float64
	var gotButton string
	ctrl := &screenControl{click: func(x, y float64, button string) error {
		gotX, gotY, gotButton = x, y, button
		return nil
	}}
	attachScreenControl(ctrl)
	defer detachScreenControl(ctrl)
	if got := runScreenTool(context.Background(), "screen_click", `{"x":1.4,"y":-3,"button":"right"}`); !strings.HasPrefix(got, "Clicked.") || !strings.Contains(got, "screen_frame") {
		t.Fatalf("click: %s", got)
	}
	if gotX != 1 || gotY != 0 || gotButton != "right" {
		t.Fatalf("mapped %v %v %s", gotX, gotY, gotButton)
	}
	if got := runScreenTool(context.Background(), "screen_click", `{"x":0.2,"y":0.2,"button":"other"}`); !strings.Contains(got, "button") {
		t.Fatalf("button: %s", got)
	}
}

func TestScreenKeyAndScroll(t *testing.T) {
	var key string
	var dy int
	ctrl := &screenControl{
		key:    func(name string) error { key = name; return nil },
		scroll: func(x, y float64, steps int) error { dy = steps; return nil },
		text:   func(s string) error { key = s; return nil },
	}
	attachScreenControl(ctrl)
	defer detachScreenControl(ctrl)
	if got := runScreenTool(context.Background(), "screen_key", `{"key":"Return"}`); !strings.HasPrefix(got, "Pressed enter.") || key != "enter" {
		t.Fatalf("key %q %s", key, got)
	}
	if got := runScreenTool(context.Background(), "screen_key", `{"key":"nope"}`); got != "unknown key" {
		t.Fatalf("unknown: %s", got)
	}
	if got := runScreenTool(context.Background(), "screen_scroll", `{"x":0,"y":1,"dy":40}`); !strings.HasPrefix(got, "Scrolled.") || dy != 10 {
		t.Fatalf("scroll %d %s", dy, got)
	}
	if got := runScreenTool(context.Background(), "screen_type", `{"text":"hi"}`); !strings.HasPrefix(got, "Typed.") || key != "hi" {
		t.Fatalf("type %q %s", key, got)
	}
}

func TestScreenPixelAndWindowsAbsolute(t *testing.T) {
	if screenPixel(0, 100) != 0 || screenPixel(1, 100) != 99 || screenPixel(0.5, 11) != 5 {
		t.Fatalf("pixels %d %d %d", screenPixel(0, 100), screenPixel(1, 100), screenPixel(0.5, 11))
	}
	x, y := pointInBounds(1, 0, screenBounds{X: 10, Y: 20, W: 100, H: 50})
	if x != 109 || y != 20 {
		t.Fatalf("point %d %d", x, y)
	}
	ax, ay := windowsAbsolute(10, 20, 10, 20, 101, 51)
	if ax != 0 || ay != 0 {
		t.Fatalf("origin %d %d", ax, ay)
	}
	ax, ay = windowsAbsolute(110, 70, 10, 20, 101, 51)
	if ax != 65535 || ay != 65535 {
		t.Fatalf("far %d %d", ax, ay)
	}
}

func TestJPEGSize(t *testing.T) {
	b := []byte{0xff, 0xd8, 0xff, 0xc0, 0x00, 0x11, 0x08, 0x00, 0x02, 0x00, 0x03, 0x00}
	w, h, ok := jpegSize(b)
	if !ok || w != 3 || h != 2 {
		t.Fatalf("size %d %d %v", w, h, ok)
	}
	if _, _, ok := jpegSize([]byte{1, 2, 3}); ok {
		t.Fatal("accepted a non-jpeg")
	}
}

func TestScreenShareCaptionMentionsInputOnlyWhenShared(t *testing.T) {
	detachScreenControl(currentScreenControl())
	if strings.Contains(screenShareCaption(), "Keyboard and mouse") {
		t.Fatal("caption offers input while it is off")
	}
	ctrl := &screenControl{}
	attachScreenControl(ctrl)
	defer detachScreenControl(ctrl)
	if !strings.Contains(screenShareCaption(), "fractions") || !strings.Contains(screenShareCaption(), "TOP-LEFT corner as origin") || !strings.Contains(screenShareCaption(), "Never invert y") {
		t.Fatal(screenShareCaption())
	}
}

func TestRealtimeScreenInstructionsAndSchemaKeepTopLeftOrigin(t *testing.T) {
	if got := (&Agent{}).realtimeInstructions(); !strings.Contains(got, "TOP-LEFT corner as origin") || !strings.Contains(got, "Never use a bottom-left origin") {
		t.Fatalf("realtime instructions: %.500s", got)
	}
	tools := realtimeSafeTools(screenToolDefs())
	found := false
	for _, tool := range tools {
		if tool["name"] != "screen_click" {
			continue
		}
		found = true
		b, _ := json.Marshal(tool)
		if !strings.Contains(string(b), "TOP-LEFT") || !strings.Contains(string(b), "Never invert y") {
			t.Fatalf("realtime screen_click schema: %s", b)
		}
	}
	if !found {
		t.Fatal("screen_click missing from realtime tools")
	}
}

func TestScreenFrameToolAttachesVerificationFrame(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prevAuto, prevKeep := screenAutoFrame.Load(), screenKeepFrames.Load()
	defer setScreenFrameOptions(prevAuto, prevKeep)
	setScreenFrameOptions(true, true)
	gen := beginScreenShare()
	defer endScreenShare(gen)
	jpeg := []byte{0xff, 0xd8, 0xff, 0xc0, 0x00, 0x11, 0x08, 0x00, 0x02, 0x00, 0x03, 0x00, 0xff, 0xd9}
	noteScreenShare(gen, jpeg)
	if got := runScreenTool(context.Background(), "screen_frame", `{}`); !strings.Contains(got, "3 x 2") {
		t.Fatalf("frame: %s", got)
	}
	if !strings.Contains(screenShareCaption(), "3 x 2 pixels") {
		t.Fatalf("caption: %s", screenShareCaption())
	}
	a := &Agent{}
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a.Journal = j
	if err := a.addScreenFrameItem(); err != nil {
		t.Fatal(err)
	}
	if len(a.History) != 1 {
		t.Fatalf("history %d", len(a.History))
	}
	if got := sessionMessages(a.History, 10); len(got) != 0 {
		t.Fatalf("frame shown in transcript: %#v", got)
	}
	expanded := expandChatFiles(a.History, true, false, true)
	text := string(expanded[0])
	if !strings.Contains(text, "input_image") || !strings.Contains(text, "3 x 2 pixels") {
		t.Fatalf("model input: %s", text)
	}
	norm, err := normalizeResponseInput(expanded)
	if err != nil || len(norm) != 1 || !strings.Contains(string(norm[0]), `"role":"user"`) || strings.Contains(string(norm[0]), "keimling_frame") {
		t.Fatalf("normalized: %s %v", joinRaw(norm), err)
	}
}

func TestReasoningTextIsNotStoredTwice(t *testing.T) {
	raw := json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[{"type":"summary_text","text":"same thought"}],"content":[{"type":"reasoning_text","text":"same thought"}]}`)
	if !responseHasReasoningText([]json.RawMessage{raw}, "same thought") {
		t.Fatal("matching reasoning text not detected")
	}
	if responseHasReasoningText([]json.RawMessage{raw}, "other thought") {
		t.Fatal("different reasoning text matched")
	}
	if got := readableReasoning(mustMap(raw)); got != "same thought" {
		t.Fatalf("deduped reasoning: %q", got)
	}
	thought := json.RawMessage(`{"type":"keimling_thinking","text":"same thought"}`)
	if msgs := sessionMessages([]json.RawMessage{thought, raw}, 10); len(msgs) != 1 || msgs[0].Role != "thinking" {
		t.Fatalf("duplicate thinking in transcript: %#v", msgs)
	}
	if msgs := sessionMessages([]json.RawMessage{raw}, 10); len(msgs) != 1 || msgs[0].Role != "thinking" || msgs[0].Text != "same thought" {
		t.Fatalf("reasoning-only thinking: %#v", msgs)
	}
}

func mustMap(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	return m
}

func TestGateScreenInputDoesNotAsk(t *testing.T) {
	g := gateToolCall(false, "ask", "screen_click", `{"x":0.1,"y":0.2,"button":"left"}`, false)
	if !g.Allow || g.Ask {
		t.Fatalf("gate %+v", g)
	}
}

func TestKeysymForRune(t *testing.T) {
	if s, ok := keysymForRune('A'); !ok || s != 'A' {
		t.Fatalf("A %d %v", s, ok)
	}
	if s, ok := keysymForRune('\n'); !ok || s != 0xff0d {
		t.Fatalf("enter %x", s)
	}
	if s, ok := keysymForRune('ä'); !ok || s != 0x01000000+int32('ä') {
		t.Fatalf("umlaut %x", s)
	}
}

func TestScreenFrameCropAndAnnotate(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	gen := beginScreenShare()
	defer endScreenShare(gen)
	src := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			src.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 60), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	noteScreenShare(gen, buf.Bytes())
	got := runScreenTool(context.Background(), "screen_frame", `{"x":0.5,"y":0,"w":0.5,"h":1}`)
	if !strings.Contains(got, "16 x 16") || !strings.Contains(got, "crop") {
		t.Fatalf("crop frame: %s", got)
	}
	pending, w, h := takePendingScreenFrame()
	if len(pending) == 0 || w != 16 || h != 16 {
		t.Fatalf("pending crop %d %d %d", len(pending), w, h)
	}
	if got := runScreenTool(context.Background(), "screen_annotate", `{"x":0.1,"y":0.2,"w":0.3,"h":0.4,"label":"here"}`); got != "Annotated." {
		t.Fatalf("annotate: %s", got)
	}
	if got := runScreenTool(context.Background(), "screen_annotate", `{"x":0,"y":0,"w":0,"h":0,"label":""}`); got != "Annotations cleared." {
		t.Fatalf("clear: %s", got)
	}
	if !screenTool("screen_annotate") {
		t.Fatal("screen_annotate missing from screen tools")
	}
}

func TestEmitScreenOverlay(t *testing.T) {
	a := &Agent{}
	var gotKind, gotText string
	a.Emit = func(kind, text string) { gotKind, gotText = kind, text }
	a.emitScreenOverlay(Item{Name: "screen_click", Arguments: `{"x":0.25,"y":0.75,"button":"right"}`})
	if gotKind != "screen_overlay" || !strings.Contains(gotText, `"tool":"screen_click"`) || !strings.Contains(gotText, `"x":0.25`) {
		t.Fatalf("click overlay %s %s", gotKind, gotText)
	}
	a.emitScreenOverlay(Item{Name: "screen_annotate", Arguments: `{"x":0.1,"y":0.2,"w":0.3,"h":0.4,"label":"here"}`})
	if !strings.Contains(gotText, `"label":"here"`) || !strings.Contains(gotText, `"w":0.3`) {
		t.Fatalf("annotate overlay %s", gotText)
	}
	a.emitScreenOverlay(Item{Name: "screen_annotate", Arguments: `{"x":0,"y":0,"w":0,"h":0,"label":""}`})
	if !strings.Contains(gotText, `"clear":true`) {
		t.Fatalf("clear overlay %s", gotText)
	}
	a.emitScreenOverlay(Item{Name: "screen_actions", Arguments: `{"actions":[{"type":"click","x":0.2,"y":0.3},{"type":"type","text":"hello"},{"type":"key","key":"enter"}]}`})
	if !strings.Contains(gotText, `"tool":"screen_key"`) || !strings.Contains(gotText, `"key":"enter"`) {
		t.Fatalf("actions overlay %s", gotText)
	}
}

func TestScreenActionsRunsSequenceInOrder(t *testing.T) {
	detachScreenControl(currentScreenControl())
	var got []string
	ctrl := &screenControl{
		click: func(x, y float64, button string) error {
			got = append(got, fmt.Sprintf("click:%.2f,%.2f,%s", x, y, button))
			return nil
		},
		scroll: func(x, y float64, dy int) error {
			got = append(got, fmt.Sprintf("scroll:%.2f,%.2f,%d", x, y, dy))
			return nil
		},
		key: func(name string) error {
			got = append(got, "key:"+name)
			return nil
		},
		text: func(s string) error {
			got = append(got, "type:"+s)
			return nil
		},
	}
	attachScreenControl(ctrl)
	defer detachScreenControl(ctrl)
	out := runScreenTool(context.Background(), "screen_actions", `{"actions":[{"type":"click","x":0.2,"y":0.3},{"type":"type","text":"hello"},{"type":"key","key":"Return"},{"type":"scroll","x":0.5,"y":0.5,"dy":3}]}`)
	if !strings.HasPrefix(out, "Ran 4 screen actions (click, type, key, scroll).") || !strings.Contains(out, "screen_frame") {
		t.Fatalf("actions result: %s", out)
	}
	want := []string{"click:0.20,0.30,left", "type:hello", "key:enter", "scroll:0.50,0.50,3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order %v want %v", got, want)
	}
	got = nil
	out = runScreenTool(context.Background(), "screen_actions", `{"actions":[{"type":"click","x":0.5,"y":0.5},{"type":"key","key":"nope"}]}`)
	if !strings.Contains(out, "unknown key") || len(got) != 0 {
		t.Fatalf("validation ran steps: %s %v", out, got)
	}
	if !screenTool("screen_actions") || !screenActionTool("screen_actions") {
		t.Fatal("screen_actions missing from screen tools")
	}
	if g := gateToolCall(false, "ask", "screen_actions", `{"actions":[{"type":"key","key":"enter"}]}`, false); !g.Allow || g.Ask {
		t.Fatalf("gate %+v", g)
	}
}
