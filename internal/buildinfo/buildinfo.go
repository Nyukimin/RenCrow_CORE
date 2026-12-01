package buildinfo

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"
)

// BuildID and BuiltAt are populated by release and CI builds through ldflags.
// Empty values remain empty for development builds with no supplied stamp.
var (
	BuildID string
	BuiltAt string
)

// Identity is the immutable, process-local build and startup snapshot.
type Identity struct {
	SchemaVersion  int    `json:"schema_version"`
	Module         string `json:"module"`
	MainPackage    string `json:"main_package"`
	SourceRevision string `json:"source_revision"`
	SourceModified *bool  `json:"source_modified"`
	BuildID        string `json:"build_id"`
	BuiltAt        string `json:"built_at"`
	GOOS           string `json:"goos"`
	GOARCH         string `json:"goarch"`
	InstanceID     string `json:"instance_id"`
	StartedAt      string `json:"started_at"`
}

var processIdentity = newIdentity()

// Snapshot returns a copy so callers cannot change the process identity.
func Snapshot() Identity {
	copy := processIdentity
	if processIdentity.SourceModified != nil {
		modified := *processIdentity.SourceModified
		copy.SourceModified = &modified
	}
	return copy
}

// HandleBuildInfoFlag prints the identity and reports whether --build-info was
// the complete command line. It is intended as the first operation in main.
func HandleBuildInfoFlag(args []string, stdout, stderr io.Writer) (bool, int) {
	if len(args) != 1 || args[0] != "--build-info" {
		return false, 0
	}
	if err := json.NewEncoder(stdout).Encode(Snapshot()); err != nil {
		_, _ = fmt.Fprintf(stderr, "build info: %v\n", err)
		return true, 1
	}
	return true, 0
}

func newIdentity() Identity {
	var modulePath, mainPackage, revision string
	var modified *bool
	if info, ok := debug.ReadBuildInfo(); ok {
		modulePath = info.Main.Path
		mainPackage = info.Path
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				if setting.Value == "true" {
					value := true
					modified = &value
				} else if setting.Value == "false" {
					value := false
					modified = &value
				}
			}
		}
	}

	return Identity{
		SchemaVersion:  1,
		Module:         modulePath,
		MainPackage:    mainPackage,
		SourceRevision: revision,
		SourceModified: modified,
		BuildID:        BuildID,
		BuiltAt:        BuiltAt,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		InstanceID:     newInstanceID(),
		StartedAt:      time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func newInstanceID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err == nil {
		return hex.EncodeToString(value[:])
	}
	return fmt.Sprintf("pid-%d-%d", os.Getpid(), time.Now().UTC().UnixNano())
}
