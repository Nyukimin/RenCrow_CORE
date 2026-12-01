package buildinfo

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestSnapshotIsStableAndReturnedByCopy(t *testing.T) {
	first := Snapshot()
	second := Snapshot()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("snapshot changed between calls: first=%+v second=%+v", first, second)
	}
	if first.SchemaVersion != 1 || first.Module == "" || first.MainPackage == "" || first.InstanceID == "" || first.StartedAt == "" {
		t.Fatalf("snapshot is missing process identity fields: %+v", first)
	}
	if first.SourceModified != nil {
		*first.SourceModified = !*first.SourceModified
		if got := Snapshot().SourceModified; got == nil || *got == *first.SourceModified {
			t.Fatalf("caller mutation changed cached source_modified: first=%+v next=%+v", first.SourceModified, got)
		}
	}
}

func TestHandleBuildInfoFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if handled, code := HandleBuildInfoFlag([]string{"--build-info"}, &stdout, &stderr); !handled || code != 0 {
		t.Fatalf("HandleBuildInfoFlag() = (%v, %d), want (true, 0)", handled, code)
	}
	var got Identity
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("build info is not JSON: %v", err)
	}
	if !reflect.DeepEqual(got, Snapshot()) || stderr.Len() != 0 {
		t.Fatalf("build info output mismatch: got=%+v snapshot=%+v stderr=%q", got, Snapshot(), stderr.String())
	}

	stdout.Reset()
	if handled, code := HandleBuildInfoFlag([]string{"version"}, &stdout, &stderr); handled || code != 0 || stdout.Len() != 0 {
		t.Fatalf("non-build-info args were handled: handled=%v code=%d output=%q", handled, code, stdout.String())
	}
}
