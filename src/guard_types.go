package main

// relayProcess always refers to the originally inspected process.
// Never terminate a process by name or reuse a bare PID after a probe.
type relayProcess interface {
	PID() int
	Alive() (bool, error)
	Kill() error
	Close()
}
