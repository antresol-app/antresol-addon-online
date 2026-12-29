package lampacconf

import (
	"errors"
	"syscall"
)

// isReadonly: the folder is mounted read-only.
func isReadonly(err error) bool { return errors.Is(err, syscall.EROFS) }
