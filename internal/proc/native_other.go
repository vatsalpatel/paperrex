//go:build !darwin

package proc

import "errors"

func native() (Table, error) { return Table{}, errors.ErrUnsupported }

func footprint(int) (int64, bool) { return 0, false }
