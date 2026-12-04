//go:build !darwin

package main

import (
	"context"
	"errors"
)

func systemJobTimerReleased(context.Context, string) (bool, error) {
	return false, errors.New("launchd system jobs require macOS")
}
