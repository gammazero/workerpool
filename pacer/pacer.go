/*
Package pacer provides a utility to limit the rate at which concurrent
goroutines begin execution. This addresses situations where running the
concurrent goroutines is OK, as long as their execution does not start at the
same time.

The pacer package is independent of the workerpool package. Paced functions can
be submitted to a workerpool or can be run as goroutines, and execution will be
paced in both cases.
*/
package pacer

import "time"

// Pacer is a goroutine rate limiter. When concurrent goroutines call
// Pacer.Next(), the call returns in a single goroutine at a time, at a rate no
// faster than one per delay time.
//
// To use Pacer, create a new Pacer giving the interval that must elapse
// between the start of one task and the start of the next task. Then call
// Pace(), passing your task function. A new paced task function is returned
// that can then be passed to WorkerPool's Do() or DoWait(), or called as a go
// routine. Paced functions, that are run as goroutines, are also paced. For
// example:
//
//	pacer := pacer.NewPacer(time.Second)
//
//	pacedTask := pacer.Pace(func() {
//	    fmt.Println("Hello World")
//	})
//
//	wp := workerpool.New(5)
//	wp.Do(pacedTask)
//
//	go pacedTask()
//
// NOTE: Do not call Pacer.Stop() until all paced tasks have completed, or
// paced tasks will hang waiting for pacer to unblock them.
type Pacer struct {
	delay  time.Duration
	gate   chan struct{}
	pause  chan struct{}
	paused chan struct{}
	turn   chan struct{}
	stop   chan struct{}
	done   chan struct{}
}

// NewPacer creates and runs a new Pacer.
func NewPacer(delay time.Duration) *Pacer {
	p := &Pacer{
		delay:  delay,
		gate:   make(chan struct{}),
		pause:  make(chan struct{}, 1),
		paused: make(chan struct{}, 1),
		turn:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}

	go p.run()
	return p
}

// Pace wraps a function in a paced function. The returned paced function can
// then be submitted to the workerpool, using Do or DoWait, and
// starting the tasks is paced according to the pacer's delay.
func (p *Pacer) Pace(task func()) func() {
	return func() {
		p.Next()
		task()
	}
}

// Next submits a run request to the gate and returns when it is time to run.
func (p *Pacer) Next() {
	// Only one caller at a time competes with Pause for the pause token, so
	// Pause is not queued behind all waiting callers.
	p.turn <- struct{}{}
	// Hold the pause token until the run request is accepted, so that Pause
	// prevents any task from being released.
	p.pause <- struct{}{}
	// Wait for item to be read from gate.
	p.gate <- struct{}{}
	// Release pause before turn so that Pause gets the token before the next
	// caller.
	<-p.pause
	<-p.turn
}

// Stop stops the Pacer and waits for its goroutine to exit. Do not call until
// all paced tasks have completed, or paced tasks will hang waiting for pacer
// to unblock them.
func (p *Pacer) Stop() {
	close(p.gate)
	close(p.stop)
	<-p.done
}

// IsPaused returns true if execution is paused.
func (p *Pacer) IsPaused() bool {
	return len(p.paused) != 0
}

// Pause suspends execution of any tasks by the pacer. Calling Pause when the
// pacer is already paused waits until the pacer is resumed.
func (p *Pacer) Pause() {
	p.pause <- struct{}{}  // block this channel
	p.paused <- struct{}{} // set flag to indicate paused
}

// Resume continues execution after Pause. Calling Resume when the pacer is not
// paused does nothing.
func (p *Pacer) Resume() {
	select {
	case <-p.paused: // clear flag to indicate paused
		<-p.pause // unblock this channel
	default:
	}
}

func (p *Pacer) run() {
	// Read item from gate no faster than one per delay. Reading from the
	// unbuffered channel serves as a "tick" and unblocks the writer.
	defer close(p.done)
	var timer *time.Timer
	for range p.gate {
		if p.delay <= 0 {
			continue
		}
		if timer == nil {
			timer = time.NewTimer(p.delay)
		} else {
			timer.Reset(p.delay)
		}
		select {
		case <-timer.C:
		case <-p.stop:
			timer.Stop()
			return
		}
	}
}
