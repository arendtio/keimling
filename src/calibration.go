package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"time"
)

const calibrationHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Keimling Realtime Calibration</title>
<style>
  html, body { margin: 0; width: 100%; height: 100%; overflow: hidden; background: #0b1020; color: #fff; font-family: sans-serif; }
  #stage { position: fixed; inset: 0; }
  .marker {
    position: absolute; transform: translate(-50%, -50%);
    width: 18vmin; height: 18vmin; min-width: 96px; min-height: 96px;
    display: flex; align-items: center; justify-content: center;
    border-radius: 2.2vmin; border: 0.75vmin solid #fff;
    box-shadow: 0 0 0 0.35vmin rgba(0,0,0,0.9), 0 0 4vmin rgba(0,0,0,0.5);
    font-size: 8.5vmin; font-weight: 900; line-height: 1; color: #fff;
    text-shadow: 0 0.25vmin 0.6vmin rgba(0,0,0,0.8);
    padding: 0; cursor: pointer;
  }
  #readout {
    position: fixed; left: 0; right: 0; top: 3%; text-align: center;
    white-space: pre-line; line-height: 1.15;
    font-size: 4.6vmin; font-weight: 900; letter-spacing: 0.03em;
    color: #ffe66d; text-shadow: 0 0 1.2vmin rgba(0,0,0,0.9); pointer-events: none;
  }
  #clock {
    position: fixed; left: 0; right: 0; bottom: 2.2vmin; text-align: center;
    font-family: ui-monospace, monospace; font-size: 5.2vmin; font-weight: 800;
    color: #7ef9ff; text-shadow: 0 0 1vmin rgba(0,0,0,0.9); pointer-events: none;
  }
  #hint {
    position: fixed; left: 0; right: 0; top: 1.2vmin; text-align: center;
    font-size: 2.3vmin; color: rgba(255,255,255,0.75); pointer-events: none;
  }
</style>
</head>
<body>
<div id="stage">
  <button class="marker" data-label="A" style="left:10%;top:10%;background:#e53935">A</button>
  <button class="marker" data-label="B" style="left:90%;top:10%;background:#1e88e5">B</button>
  <button class="marker" data-label="C" style="left:50%;top:50%;background:#43a047">C</button>
  <button class="marker" data-label="D" style="left:10%;top:90%;background:#fb8c00">D</button>
  <button class="marker" data-label="E" style="left:90%;top:90%;background:#8e24aa">E</button>
</div>
<div id="hint">Keimling realtime calibration — press F11 for fullscreen</div>
<div id="readout">LAST CLICK: —</div>
<div id="clock">FRAME —</div>
<script>
(function () {
  var start = Date.now();
  function pad(n, w) { var s = String(n); while (s.length < w) s = "0" + s; return s; }
  function tick() {
    var d = new Date();
    var sec = ((Date.now() - start) / 1000).toFixed(1);
    document.getElementById("clock").textContent =
      "FRAME " + pad(Math.floor((Date.now() - start) / 250), 6) +
      "  ·  " + pad(d.getHours(), 2) + ":" + pad(d.getMinutes(), 2) + ":" + pad(d.getSeconds(), 2) +
      "." + pad(Math.floor(d.getMilliseconds() / 100), 1) + "  ·  +" + sec + "s";
  }
  tick();
  setInterval(tick, 100);
  var seq = 0;
  var fullW = 0, fullH = 0;
  function refreshState() {
    try {
      fetch("/api/calibration/state", { cache: "no-store" })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (p) {
          if (p && p.screen_w > 0) fullW = Number(p.screen_w);
          if (p && p.screen_h > 0) fullH = Number(p.screen_h);
        }).catch(function () {});
    } catch (e) {}
  }
  refreshState();
  setInterval(refreshState, 1500);
  function postClick(clientX, clientY, label, markerX, markerY, source) {
    var w = window.innerWidth || 1;
    var h = window.innerHeight || 1;
    var xPct = Math.max(0, Math.min(100, clientX / w * 100));
    var yPct = Math.max(0, Math.min(100, clientY / h * 100));
    seq += 1;
    var fullX = null, fullY = null, fullLine = "";
    if (fullW > 0 && fullH > 0) {
      fullX = Math.max(0, Math.min(1, clientX / fullW));
      fullY = Math.max(0, Math.min(1, clientY / fullH));
      fullLine = "\nFULL FRAME x=" + fullX.toFixed(3) + " y=" + fullY.toFixed(3);
    }
    document.getElementById("readout").textContent =
      "LAST CLICK #" + seq + " · PAGE X=" + xPct.toFixed(1) + "% Y=" + yPct.toFixed(1) + "%" +
      fullLine + (label ? " · MARKER " + label : "");
    var payload = {
      x_pct: Number(xPct.toFixed(2)),
      y_pct: Number(yPct.toFixed(2)),
      full_x: fullX == null ? null : Number(fullX.toFixed(4)),
      full_y: fullY == null ? null : Number(fullY.toFixed(4)),
      label: label || "",
      marker_x_pct: markerX == null ? null : Number(markerX.toFixed(2)),
      marker_y_pct: markerY == null ? null : Number(markerY.toFixed(2)),
      viewport_w: w,
      viewport_h: h,
      dpr: window.devicePixelRatio || 1,
      seq: seq,
      ts: Date.now(),
      source: source || "page"
    };
    try {
      fetch("/api/calibration/click", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
        keepalive: true
      });
    } catch (e) {}
  }
  document.addEventListener("click", function (e) {
    var el = e.target && e.target.closest ? e.target.closest(".marker") : null;
    var rect = el ? el.getBoundingClientRect() : null;
    var label = el ? (el.getAttribute("data-label") || "") : "";
    var mx = rect ? (rect.left + rect.width / 2) / (window.innerWidth || 1) * 100 : null;
    var my = rect ? (rect.top + rect.height / 2) / (window.innerHeight || 1) * 100 : null;
    postClick(e.clientX, e.clientY, label, mx, my, "page");
  }, true);
  window.__keimlingCalibrationReady = true;
})();
</script>
</body>
</html>`

func serveCalibrationPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, calibrationHTML)
	}
}

func (s *appServer) handleCalibration(w http.ResponseWriter, r *http.Request) {
	serveCalibrationPage(w, r)
}

func (s *appServer) handleCalibrationClick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		XPct       float64  `json:"x_pct"`
		YPct       float64  `json:"y_pct"`
		FullX      *float64 `json:"full_x"`
		FullY      *float64 `json:"full_y"`
		Label      string   `json:"label"`
		MarkerXPct *float64 `json:"marker_x_pct"`
		MarkerYPct *float64 `json:"marker_y_pct"`
		ViewportW  int      `json:"viewport_w"`
		ViewportH  int      `json:"viewport_h"`
		DPR        float64  `json:"dpr"`
		Seq        int      `json:"seq"`
		TS         float64  `json:"ts"`
		Source     string   `json:"source"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if math.IsNaN(body.XPct) || math.IsNaN(body.YPct) || body.XPct < 0 || body.XPct > 100 || body.YPct < 0 || body.YPct > 100 {
		http.Error(w, "invalid coordinates", http.StatusBadRequest)
		return
	}
	payload := map[string]any{
		"x_pct": body.XPct, "y_pct": body.YPct,
		"full_x": body.FullX, "full_y": body.FullY,
		"label":        body.Label,
		"marker_x_pct": body.MarkerXPct, "marker_y_pct": body.MarkerYPct,
		"viewport_w": body.ViewportW, "viewport_h": body.ViewportH,
		"dpr": body.DPR, "seq": body.Seq, "ts": body.TS, "source": body.Source,
		"server_ts": time.Now().UTC().Format(time.RFC3339Nano),
	}
	s.calibMu.Lock()
	s.calibLast = payload
	s.calibMu.Unlock()
	s.hub.Broadcast("calibration_click", payload)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *appServer) handleCalibrationState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.calibMu.Lock()
	last := s.calibLast
	s.calibMu.Unlock()
	if last == nil {
		last = map[string]any{}
	}
	if w, h := screenFrameSize(); w > 0 && h > 0 {
		last["screen_w"] = w
		last["screen_h"] = h
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(last)
}
