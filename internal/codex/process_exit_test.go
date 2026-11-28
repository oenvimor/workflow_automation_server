package codex

import (
	"os/exec"
	"testing"
	"time"
)

func TestProcessExitClearsActivityAndNotifies(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 7")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{}, 1)
	p := &process{cmd: cmd, done: make(chan struct{}), waiters: map[string]chan response{}, activeTurnID: "turn", callbacks: Callbacks{OnExited: func() { exited <- struct{}{} }}}
	go p.read(out)
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("no exit notification")
	}
	select {
	case <-p.done:
	default:
		t.Fatal("process not marked done before callback")
	}
	if p.currentTurnID() != "" {
		t.Fatal("active turn survived process exit")
	}
}

func TestIntentionalProcessCloseDoesNotNotifyExit(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{}, 1)
	p := &process{cmd: cmd, done: make(chan struct{}), waiters: map[string]chan response{}, closing: true, callbacks: Callbacks{OnExited: func() { exited <- struct{}{} }}}
	p.read(out)
	select {
	case <-exited:
		t.Fatal("intentional close incorrectly reported as exit")
	default:
	}
}
