package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCalibrationPageAndClick(t *testing.T) {
	s := &appServer{hub: newEventHub()}
	rec := httptest.NewRecorder()
	s.handleCalibration(rec, httptest.NewRequest(http.MethodGet, "/calibration", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Keimling Realtime Calibration") || !strings.Contains(rec.Body.String(), `data-label="E"`) {
		t.Fatalf("page: %d %.200s", rec.Code, rec.Body.String())
	}
	body := `{"x_pct":50,"y_pct":25,"label":"B","viewport_w":800,"viewport_h":600,"seq":1}`
	rec = httptest.NewRecorder()
	s.handleCalibrationClick(rec, httptest.NewRequest(http.MethodPost, "/api/calibration/click", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("click: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleCalibrationState(rec, httptest.NewRequest(http.MethodGet, "/api/calibration/state", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["label"] != "B" || got["x_pct"] != float64(50) {
		t.Fatalf("state: %s %v", rec.Body.String(), err)
	}
}

func TestHostServesCalibrationPage(t *testing.T) {
	h := &Host{secret: "test-secret"}
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/calibration", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Keimling Realtime Calibration") {
		t.Fatalf("host calibration page: %d %.200s", rec.Code, rec.Body.String())
	}
}
