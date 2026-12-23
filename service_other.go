//go:build !windows

package main

func isService() bool   { return false }
func runService() error { return nil }
