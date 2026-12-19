package runtimeconfig

import "os"

// Windows permissions follow the current user's profile ACLs. The shared
// reader still rejects non-regular files, symlinks and replacement races.
func privateOwner(dir, file os.FileInfo) bool { return dir.IsDir() && file.Mode().IsRegular() }
