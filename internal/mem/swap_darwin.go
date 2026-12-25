// Package mem reads how much swap is in use.
package mem

import (
	"encoding/binary"
	"errors"

	"golang.org/x/sys/unix"
)

// SwapUsed returns bytes.
func SwapUsed() (int64, error) {
	// struct xsw_usage starts with total, available and used, 64 bits each.
	raw, err := unix.SysctlRaw("vm.swapusage")
	if err != nil {
		return 0, err
	}
	if len(raw) < 24 {
		return 0, errors.New("vm.swapusage is shorter than expected")
	}
	return int64(binary.LittleEndian.Uint64(raw[16:])), nil
}
