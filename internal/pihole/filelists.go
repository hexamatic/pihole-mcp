package pihole

import (
	"context"
	"fmt"
	"strings"
)

// FileListsSafeFrom is the first FTL release that restricts which files a
// file:// list may read. Before it, an authenticated caller could add any
// file the Pi-hole could read as a list and read it back through the list's
// errors (GHSA-667h-gpmh-7gxc).
var FileListsSafeFrom = FTLVersion{Major: 6, Minor: 5}

// IsFileList reports whether a list address reads a local file.
func IsFileList(address string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(address)), "file:")
}

// UnsafeFileListError says a Pi-hole's FTL release lets a file:// list read
// any file Pi-hole can read, or is not a release whose fixes can be told.
type UnsafeFileListError struct {
	// Version is the release as FTL reported it, "" when it reported none.
	// It comes from the network.
	Version string
}

func (e *UnsafeFileListError) Error() string {
	version := e.Version
	if version == "" {
		version = "of an unknown version"
	}
	return fmt.Sprintf("this Pi-hole runs FTL %s, which lets a local list read any file Pi-hole can read "+
		"(GHSA-667h-gpmh-7gxc, fixed in FTL %s)", version, FileListsSafeFrom)
}

// CheckFileLists reads c's FTL release and returns nil when it restricts
// what a file:// list may read, an *UnsafeFileListError when it does not or
// cannot be judged (a development build), or the error from reading it.
// pihole_lists_add and a sync both call it before they add a file:// list.
func CheckFileLists(ctx context.Context, c *Client) error {
	var ver VersionInfo
	if err := c.Get(ctx, "/info/version", &ver); err != nil {
		return err
	}
	local := ver.Version.FTL.Local.Version
	if v, ok := ParseFTLVersion(local); ok && !v.Before(FileListsSafeFrom) {
		return nil
	}
	return &UnsafeFileListError{Version: local}
}
