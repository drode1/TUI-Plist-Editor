//go:build !darwin

package launchd

import "errors"

func checkACL(string) error { return errors.ErrUnsupported }
