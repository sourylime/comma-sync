//go:build !darwin

package main

// folderTimes lists the folders in dir with their modification times (UnixNano).
func folderTimes(dir string) (map[string]int64, error) { return folderTimesByStat(dir) }
