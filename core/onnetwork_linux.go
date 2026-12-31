package main

import "golang.org/x/sys/unix"

// onNetworkAt: whether an existing folder is on a network drive. One that goes through FUSE may be
// either, so it isn't taken for one.
func onNetworkAt(dir string) (network, ok bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return false, false
	}
	switch uint32(st.Type) {
	case 0xFF534D42, 0xFE534D42, 0x517B, 0x6969: // CIFS, SMB 2 and later, the old SMB, NFS
		return true, true
	}
	return false, true
}
