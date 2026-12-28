package gpuagent

import "time"

func timeMillis(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }
