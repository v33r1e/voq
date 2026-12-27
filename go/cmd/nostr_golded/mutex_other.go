//go:build !windows

package main

func registerAppMutex() func() {
	return func() {}
}
