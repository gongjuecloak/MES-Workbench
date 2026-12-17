package platform

import "sync/atomic"

// Background jobs can outlive the HTTP requests that started them.
var ActiveJobs atomic.Int64
