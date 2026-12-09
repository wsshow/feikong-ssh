//go:build !windows

package shell

import "os"

func prepareOutput(_ *os.File) (func(), error) { return func() {}, nil }
