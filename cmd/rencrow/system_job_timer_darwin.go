//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
)

// The actor can take ownership only after the native timer was disabled and
// unloaded. A loaded interval job remains a scheduler even between CLI runs.
func systemJobTimerReleased(ctx context.Context, label string) (bool, error) {
	uid := strconv.Itoa(os.Getuid())
	return checkSystemJobTimers(ctx, label, uid, darwinSystemJobsObserver{}, hasSystemJobGUISession)
}

func checkSystemJobTimers(ctx context.Context, label, uid string, observer systemJobsObserver, guiSession func(context.Context, string) (bool, error)) (bool, error) {
	var domains []string
	switch label {
	case systemjobcli.JobComfyUIHousekeeping:
		domains = []string{"system"}
	case systemjobcli.JobLyricsCollector, systemjobcli.JobLogRotateGuard:
		domains = []string{"system", "user/" + uid}
	case systemjobcli.JobFxEmbedDaily:
		domains = []string{"user/" + uid}
	default:
		return false, errors.New("unknown system job")
	}
	for _, domain := range domains {
		states, err := observer.ReadDisabledStates(ctx, domain, []string{label})
		if err != nil || states[label] != "disabled" {
			return false, err
		}
		state, err := observer.Inspect(ctx, domain, label)
		if err != nil || !state.known || state.loaded {
			return false, err
		}
		if domain != "system" {
			state, err = observer.Inspect(ctx, "gui/"+uid, label)
			if err == nil {
				if !state.known || state.loaded {
					return false, nil
				}
			} else {
				// SSH can observe the background user domain even when macOS
				// has no GUI login domain for this account.
				present, probeErr := guiSession(ctx, uid)
				if probeErr != nil || present {
					return false, errors.Join(err, probeErr)
				}
			}
		}
	}
	return true, nil
}

var consoleSessionUID = regexp.MustCompile(`(?m)^\s*kCGSSessionUserIDKey : ([0-9]+)\s*$`)
var consoleSessionEntry = regexp.MustCompile(`(?m)^\s*[0-9]+ : <dictionary> \{\s*$`)

func hasSystemJobGUISession(ctx context.Context, uid string) (bool, error) {
	out, err := runBoundedSystemJobsCommand(ctx, "/usr/sbin/scutil", nil, []byte("show State:/Users/ConsoleUser\n"), systemJobsCommandOutputLimit)
	if err != nil {
		return false, err
	}
	return parseSystemJobSessionUIDs(string(out), uid)
}

func parseSystemJobSessionUIDs(out, uid string) (bool, error) {
	ids := consoleSessionUID.FindAllStringSubmatch(out, -1)
	if !strings.Contains(out, "SessionInfo : <array> {") || len(ids) == 0 || len(ids) != len(consoleSessionEntry.FindAllString(out, -1)) {
		return false, fmt.Errorf("cannot verify GUI sessions for user %s", uid)
	}
	for _, id := range ids {
		if id[1] == uid {
			return true, nil
		}
	}
	return false, nil
}
