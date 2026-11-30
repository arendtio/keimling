package main

import (
	"os"
	"strings"
	"testing"
)

func TestFullscreenCSSDoesNotGroupFirefoxRulesWithWebKitPseudoClass(t *testing.T) {
	css, err := os.ReadFile("webui/assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	text := string(css)
	start := strings.Index(text, "/* Fullscreen is a cinema surface")
	if start < 0 {
		t.Fatal("fullscreen sidebar rules not found")
	}
	end := strings.Index(text[start:], "\n.provider-banner[hidden]")
	if end < 0 {
		t.Fatal("fullscreen sidebar rule block is unterminated")
	}
	if strings.Contains(text[start:start+end], ":-webkit-full-screen") {
		t.Fatal("Firefox drops a rule list containing the unsupported WebKit fullscreen pseudo-class; use the standard pseudo or the JS state class")
	}
}
