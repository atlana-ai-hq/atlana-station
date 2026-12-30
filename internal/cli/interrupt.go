package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// errInterrupted ends a command that Ctrl+C stopped before it changed anything (exit 130).
var errInterrupted = i18n.Sentinel("interrupted; nothing was changed")

const exitInterrupted = 130

// phase is how far a command got, which decides what a signal does.
type phase int

const (
	waiting    phase = iota // on a lock or the prompt: nothing to clean up, so it just exits
	working                 // has files to clean up: its context ends and the command returns
	committing              // moving files into place: it finishes first
)

// interrupts handles SIGINT and SIGTERM for one command (ADR 0025). A second
// signal always exits at once; during the commit that leaves the pending file
// for `station repair`. The zero value (nil) handles nothing.
type interrupts struct {
	app    *App
	mu     sync.Mutex
	phase  phase
	ctx    context.Context
	cancel context.CancelFunc
}

// interruptible runs a command that changes a scope with its signals handled.
func (a *App) interruptible(cmd func([]string) error, args []string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := &interrupts{app: a, ctx: ctx, cancel: cancel}
	ch := make(chan os.Signal, 2)
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(s) { // e.g. in a background job
			signal.Notify(ch, s)
		}
	}
	stop := make(chan struct{})
	defer close(stop)
	defer signal.Stop(ch)
	go func() {
		for again := false; ; again = true {
			select {
			case <-ch:
				in.signal(again)
			case <-stop:
				return
			}
		}
	}()
	a.interrupts = in
	defer func() { a.interrupts = nil }()
	return cmd(args)
}

func (in *interrupts) signal(again bool) {
	if again {
		os.Exit(exitInterrupted)
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	switch in.phase {
	case waiting:
		fmt.Fprintln(in.app.Stderr, "\nstation:", errInterrupted)
		os.Exit(exitInterrupted)
	case working:
		in.cancel()
	case committing:
		fmt.Fprintln(in.app.Stderr, "\n"+i18n.T("finishing the current change; press Ctrl+C again to force"))
	}
}

// work runs do, which cleans up after itself when its context ends.
func (in *interrupts) work(do func(context.Context) error) error {
	if in == nil {
		return do(context.Background())
	}
	in.mu.Lock()
	in.phase = working
	in.mu.Unlock()
	err := do(in.ctx)
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.phase == committing {
		return err // it stays so until the command ends
	}
	in.phase = waiting
	if in.ctx.Err() == nil {
		return err
	}
	if err == nil || errors.Is(err, context.Canceled) {
		return errInterrupted
	}
	return fmt.Errorf("%w (%w)", errInterrupted, err)
}

// commit is the point of no return: from here on, the first signal waits.
func (in *interrupts) commit() error {
	if in == nil {
		return nil
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.ctx.Err(); err != nil {
		return err
	}
	in.phase = committing
	return nil
}
