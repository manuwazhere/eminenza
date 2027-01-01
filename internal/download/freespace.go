package download

import "errors"

// ErrFreeSpaceUnknown is returned by FreeSpace on a system where the free
// space of a disk is not read (neither Linux nor macOS): the page says
// «spazio non disponibile».
var ErrFreeSpaceUnknown = errors.New("free space not read on this system")
