package ui

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Bioluminescent Spore 256-color ANSI palette.
const (
	Reset   = "\033[0m"
	Bold    = "\033[1m"
	Dim     = "\033[2m"
	Mint    = "\033[38;5;48m"
	Emerald = "\033[38;5;42m"
	Glow    = "\033[38;5;51m"
	Lav     = "\033[38;5;141m"
	Cream   = "\033[38;5;230m"
	Amber   = "\033[38;5;221m"
	Coral   = "\033[38;5;203m"
	Muted   = "\033[38;5;245m"
	Border  = "\033[38;5;239m"
)

// SporeFrames are colorful drifting spore particles matching the Spore mascot.
var SporeFrames = []string{
	Lav + "·" + Reset + " " + Glow + "˚" + Reset + " " + Mint + "*" + Reset + "  ",
	" " + Glow + "˚" + Reset + " " + Mint + "*" + Reset + " " + Amber + "·" + Reset + " ",
	"  " + Mint + "*" + Reset + " " + Amber + "·" + Reset + " " + Lav + "˚" + Reset,
	Amber + "˚" + Reset + "  " + Lav + "·" + Reset + " " + Glow + "*" + Reset + " ",
	Glow + "*" + Reset + " " + Lav + "˚" + Reset + "  " + Mint + "·" + Reset + " ",
	" " + Mint + "·" + Reset + " " + Amber + "*" + Reset + " " + Glow + "˚" + Reset + " ",
}

// Frame returns the i-th colorful drifting spore animation frame.
func Frame(i int) string {
	if i < 0 {
		i = -i
	}
	return SporeFrames[i%len(SporeFrames)]
}

// Spinner renders an animated drifting-spores status line on stderr until Stop.
type Spinner struct {
	mu      sync.Mutex
	msg     string
	start   time.Time
	stopCh  chan struct{}
	doneCh  chan struct{}
	stopped bool
}

// StartSpinner starts a non-blocking colorful spore loading indicator on stderr.
func StartSpinner(msg string) *Spinner {
	s := &Spinner{
		msg:    msg,
		start:  time.Now(),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go s.loop()
	return s
}

// Update changes the spinner's status text cleanly while running.
func (s *Spinner) Update(msg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.msg = msg
	s.mu.Unlock()
}

func (s *Spinner) loop() {
	defer close(s.doneCh)
	ticker := time.NewTicker(140 * time.Millisecond)
	defer ticker.Stop()

	tick := 0
	render := func() {
		s.mu.Lock()
		m := s.msg
		s.mu.Unlock()
		elapsed := int(time.Since(s.start).Seconds())
		if elapsed > 0 {
			fmt.Fprintf(os.Stderr, "\r  %s %s%s%s %s(%ds)%s        ", Frame(tick), Cream, m, Reset, Muted, elapsed, Reset)
		} else {
			fmt.Fprintf(os.Stderr, "\r  %s %s%s%s              ", Frame(tick), Cream, m, Reset)
		}
		tick++
	}

	render()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			render()
		}
	}
}

// StopSuccess stops the spinner and prints a crisp emerald completion line.
func (s *Spinner) StopSuccess(doneMsg string) {
	if s == nil {
		return
	}
	s.stop()
	elapsed := int(time.Since(s.start).Seconds())
	if doneMsg == "" {
		fmt.Fprintf(os.Stderr, "\r                                                                              \r")
		return
	}
	if elapsed > 0 {
		fmt.Fprintf(os.Stderr, "\r  %s%s*%s  %s%s%s %s(%ds)%s                        \n",
			Bold, Mint, Reset, Cream, doneMsg, Reset, Muted, elapsed, Reset)
	} else {
		fmt.Fprintf(os.Stderr, "\r  %s%s*%s  %s%s%s                              \n",
			Bold, Mint, Reset, Cream, doneMsg, Reset)
	}
}

// StopFail stops the spinner and clears its line so the caller's error prints cleanly.
func (s *Spinner) StopFail() {
	if s == nil {
		return
	}
	s.stop()
	fmt.Fprintf(os.Stderr, "\r                                                                              \r")
}

func (s *Spinner) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	close(s.stopCh)
	s.mu.Unlock()
	<-s.doneCh
}
