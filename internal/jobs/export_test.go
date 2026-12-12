package jobs

import "time"

// SetStopWatchdog overrides the StopGracefully watchdog grace period (tests).
func SetStopWatchdog(d time.Duration) { stopWatchdog = d }
