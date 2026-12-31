package main

import (
	"context"
	"io"
	"os/exec"
	"runtime"
	"time"
)

// person sits at `moons attach` in a pseudo-terminal. Moons lets only a person
// approve a new script or MCP server, --auto-approve or not, so the check
// presses the keys one would. script(1) gives the terminal without a new
// dependency.
type person struct {
	keys   io.WriteCloser
	cancel context.CancelFunc
	cmd    *exec.Cmd
}

func (e *env) attach() (*person, error) {
	const app = "stty cols 110 rows 34; exec moons attach"
	args := []string{"-qec", app, "/dev/null"}
	if runtime.GOOS == "darwin" {
		args = []string{"-q", "/dev/null", "/bin/sh", "-c", app}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := e.command(ctx, "", "script", args...)
	cmd.Env = append(cmd.Env, "TERM=xterm", "SHELL=/bin/sh")
	cmd.Stdin = nil
	cmd.WaitDelay = 5 * time.Second
	keys, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	return &person{keys: keys, cancel: cancel, cmd: cmd}, nil
}

func (p *person) press(keys string) { _, _ = io.WriteString(p.keys, keys) }

// approve answers yes to each question until ok. With no question on screen,
// the keys only type a y in the message box.
func (p *person) approve(limit time.Duration, ok func() bool) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); {
		p.press("\t")
		time.Sleep(300 * time.Millisecond)
		p.press("y")
		if waitFor(500*time.Millisecond, ok) {
			return true
		}
	}
	return false
}

func (p *person) leave() {
	p.keys.Close()
	p.cancel()
	_ = p.cmd.Wait()
}
