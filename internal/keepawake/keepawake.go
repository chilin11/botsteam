// Package keepawake stops the computer from idling to sleep while tasks work.
// Loops and Persist run unattended, and a sleeping computer stops them.
package keepawake

import (
	"context"
	"time"
)

// Hold prevents idle sleep until the returned function is called.
type Hold func() (release func(), err error)

// Run holds the computer awake while busy reports work, and lets it sleep again
// at the first check without any. It returns, released, when ctx ends.
func Run(ctx context.Context, interval time.Duration, busy func() bool, hold Hold) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var release func()
	failed := false // report-free: one failed attempt per stretch of work, no retry storm
	defer func() {
		if release != nil {
			release()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		switch working := busy(); {
		case !working:
			if release != nil {
				release()
				release = nil
			}
			failed = false
		case release == nil && !failed:
			var err error
			if release, err = hold(); err != nil {
				release, failed = nil, true
			}
		}
	}
}
