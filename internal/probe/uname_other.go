//go:build !linux

package probe

func unameRelease() string { return "" }
