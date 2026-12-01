package main

import "golang.org/x/sys/windows"

func archiveFreeBytes(dir string) *int64 {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil
	}
	var n uint64
	if windows.GetDiskFreeSpaceEx(path, &n, nil, nil) != nil {
		return nil
	}
	bytes := int64(n)
	return &bytes
}
