//go:build !windows

package main

func keepAwakeNative() func() { return func() {} }
