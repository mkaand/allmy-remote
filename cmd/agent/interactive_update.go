package main

// Called on the native UI thread immediately before committing or handing off
// an update. Keep both the request and its draining lifecycle in the busy
// state; cancellation alone does not make a native shell safe to replace.
func interactiveUpdateIdle(exiting, reconnecting, transitioning, desktop, terminal bool) bool {
	return !exiting && !reconnecting && !transitioning && !desktop && !terminal
}
