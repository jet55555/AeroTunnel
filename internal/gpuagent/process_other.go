//go:build !windows

package gpuagent

func killProcessTree(pid int) error { return nil }

func detectExternalProcess(cfg MinerConfig) bool { return false }

func detectProcessStatePID(pid int, exePath string) pidProbeState { return pidProbeGone }
