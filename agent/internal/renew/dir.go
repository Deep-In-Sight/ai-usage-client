package renew

import "os"

// mkdir makes the renewer's own folder (private to the user) when it is
// missing. It is the only thing this package creates; it never writes a
// file.
func mkdir(dir string) error { return os.MkdirAll(dir, 0o700) }
