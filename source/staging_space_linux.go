package main

import "golang.org/x/sys/unix"

func archiveFreeBytes(dir string) *int64 {
	var stat unix.Statfs_t
	if unix.Statfs(dir, &stat) != nil {
		return nil
	}
	n := int64(stat.Bavail) * stat.Bsize
	return &n
}
