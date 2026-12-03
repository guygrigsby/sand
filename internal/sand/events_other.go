//go:build !linux

package sand

import (
	"fmt"
	"io"
)

// boxEvents runs only on the box, which is Linux.
func boxEvents(base string, in io.Reader, out io.Writer) error {
	return fmt.Errorf("sand box events runs on the box, which is Linux")
}
