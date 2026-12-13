package ui

import (
	"strings"
	"testing"
)

func TestProgressBarBounds(t *testing.T) {
	b0 := ProgressBar(0, 20)
	if !strings.Contains(b0, "░") || strings.Contains(b0, "█") {
		t.Fatalf("0%% bar should have only empty track: %q", b0)
	}
	b50 := ProgressBar(50, 20)
	if !strings.Contains(b50, "█") || !strings.Contains(b50, "▓") || !strings.Contains(b50, "░") {
		t.Fatalf("50%% bar should have filled, glow tip, and empty track: %q", b50)
	}
	b100 := ProgressBar(100, 20)
	if !strings.Contains(b100, "█") || strings.Contains(b100, "░") {
		t.Fatalf("100%% bar should be completely filled: %q", b100)
	}
}
