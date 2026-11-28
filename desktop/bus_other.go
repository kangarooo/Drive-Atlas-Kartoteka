//go:build !linux

package main

func sessionBusAvailable() bool { return true }
