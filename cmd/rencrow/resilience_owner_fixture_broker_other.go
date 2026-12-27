//go:build !darwin || !cgo

package main

import (
	"fmt"
	"os"
)

func cmdOwnerFixtureBroker() { fmt.Fprintln(os.Stderr, "owner fixture broker unavailable"); os.Exit(1) }
