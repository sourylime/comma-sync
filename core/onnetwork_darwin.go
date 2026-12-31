package main

import "golang.org/x/sys/unix"

// onNetworkAt: whether an existing folder is on a network drive.
func onNetworkAt(dir string) (network, ok bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return false, false
	}
	return st.Flags&unix.MNT_LOCAL == 0, true
}
