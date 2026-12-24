//go:build !linux

package health

func readMachine() *Machine { return nil }
