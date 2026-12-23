package capture

import (
	"golang.org/x/sys/windows"
	"os"
)

// Files.Put has already synced and closed the temporary file in the same
// directory. Request a write-through rename instead of syncing a directory
// handle, which Windows rejects.
func publishArchive(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if err = windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
