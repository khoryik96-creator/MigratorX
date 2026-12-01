//go:build !linux && !windows

package main

func archiveFreeBytes(string) *int64 { return nil }
