package jobs

import "github.com/riverqueue/river/rivertype"

// IsFinalAttempt reports whether the current run is the job's last attempt,
// i.e. a failure now will discard the job rather than retry it.
func IsFinalAttempt(job *rivertype.JobRow) bool {
	return job.Attempt >= job.MaxAttempts
}
