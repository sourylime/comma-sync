//go:build !unix && !windows

package main

func oneFastDisk(...string) bool { return false }
