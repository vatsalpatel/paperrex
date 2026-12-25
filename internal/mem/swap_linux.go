// Package mem reads how much swap is in use.
package mem

import "golang.org/x/sys/unix"

// SwapUsed returns bytes.
func SwapUsed() (int64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return int64(info.Totalswap-info.Freeswap) * int64(info.Unit), nil
}
