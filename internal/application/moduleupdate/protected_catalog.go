//go:build unix

package moduleupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const ProtectedCatalogSchema = "rencrow.module-deployment-catalog/v1"
const maxProtectedCatalogBytes = 2 << 20

// All policy fields originate in an independently owner-approved root-owned
// policy file. No external management request includes these fields.
type ProtectedFileSpec struct {
	Directory              string
	Name                   string
	OwnerUID, GID          int
	PathOwnerUID           *int           `json:",omitempty"`
	GroupWritableAncestors map[string]int `json:",omitempty"`
}
type ProtectedRelease struct {
	Candidate ProtectedFileSpec
	Adopted   ArtifactRecord
}
type ProtectedServicePolicy struct {
	Binding                     LaunchBinding
	Installed                   ProtectedFileSpec
	RunUID                      int
	PlistOwnerUID               *int           `json:",omitempty"`
	PlistGroupWritableAncestors map[string]int `json:",omitempty"`
	Allowed                     map[string]Identity
	ObservedBuilds              map[string]ArtifactRecord
	Updates                     map[string]ProtectedRelease
	BackupDirectory             string
}
type ProtectedCatalogPolicy struct {
	Schema, ManifestSHA256 string
	Services               map[string]ProtectedServicePolicy
}
type ObservedArtifact struct {
	File                   *os.File
	Path                   string
	OwnerUID, GID, RunUID  int
	ChangeTime, ModifyTime time.Time
	Allowed                map[string]Identity
	Adopted                map[string]ArtifactRecord
	Revalidate             func(context.Context) error
	Release                func()
}
type ProtectedCatalog struct {
	policy       ProtectedCatalogPolicy
	manifest     Manifest
	owner        int
	policyDigest string
	// anchor is only package-private for nonroot fixtures. Production begins
	// at "/" and walks every ancestor without symlinks or ACL.
	anchor     *os.File
	anchorPath string
}

var _ DeploymentCatalog = (*ProtectedCatalog)(nil)

// OpenProtectedCatalog must be invoked by the privileged broker using its
// fixed protected policy path, never a caller-supplied path. It performs no
// write or lifecycle action.
func OpenProtectedCatalog(policyPath string, m Manifest) (*ProtectedCatalog, error) {
	if os.Geteuid() != 0 {
		return nil, ErrDenied
	}
	return loadProtectedCatalog(policyPath, m, 0, nil, "")
}
func loadProtectedCatalog(policyPath string, m Manifest, owner int, anchor *os.File, anchorPath string) (*ProtectedCatalog, error) {
	if m.validate() != nil || !canonicalAbsolute(policyPath) {
		return nil, ErrDenied
	}
	c := &ProtectedCatalog{owner: owner, anchor: anchor, anchorPath: anchorPath}
	d, err := c.openDir(filepath.Dir(policyPath), false)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	fd, err := unix.Openat(int(d.Fd()), filepath.Base(policyPath), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "protected-catalog")
	defer f.Close()
	st := unix.Stat_t{}
	if err = unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || int(st.Uid) != owner || st.Mode&0o7022 != 0 || st.Size <= 0 || st.Size > maxProtectedCatalogBytes {
		return nil, ErrDenied
	}
	if err = rejectACL(fd, false); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxProtectedCatalogBytes+1))
	if err != nil || len(raw) > maxProtectedCatalogBytes || !uniqueJSONKeys(raw) {
		return nil, ErrDenied
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var policy ProtectedCatalogPolicy
	if err = decoder.Decode(&policy); err != nil {
		return nil, ErrDenied
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, ErrDenied
	}
	if err = validateProtectedPolicy(policy, m); err != nil {
		return nil, err
	}
	c.policy = policy
	sum := sha256.Sum256(raw)
	c.policyDigest = hex.EncodeToString(sum[:])
	// Deep-copy the protected manifest shape so external reference mutation
	// cannot change an admitted catalog snapshot.
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &c.manifest); err != nil {
		return nil, err
	}
	// Validate EVERY directory/file binding at load, not only the requested
	// target. This does not read artifact bytes or initiate a mutation.
	installedInodes := map[nodeID]string{}
	candidateInodes := map[nodeID]bool{}
	for _, entry := range c.policy.Services {
		if err = c.validatePlist(entry.Binding); err != nil {
			return nil, err
		}
		image, stamp, err := c.openObservation(entry.Installed, c.readonly(entry.Binding.ServiceID))
		if err != nil {
			return nil, err
		}
		image.Close()
		path := filepath.Join(entry.Installed.Directory, entry.Installed.Name)
		if old, exists := installedInodes[stamp.meta.id]; exists && old != path {
			return nil, ErrDenied
		}
		installedInodes[stamp.meta.id] = path
		if len(entry.Updates) > 0 {
			backup, err := c.openDir(entry.BackupDirectory, true)
			if err != nil {
				return nil, err
			}
			backup.Close()
			for _, release := range entry.Updates {
				if release.Candidate.OwnerUID != owner {
					return nil, ErrDenied
				}
				candidate, stamp, err := c.openObservation(release.Candidate, false)
				if err != nil {
					return nil, err
				}
				candidate.Close()
				candidateInodes[stamp.meta.id] = true
			}
		}
	}
	for id := range candidateInodes {
		if _, exists := installedInodes[id]; exists {
			return nil, ErrDenied
		}
	}
	return c, nil
}

func canonicalAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" && !strings.ContainsRune(path, 0)
}
func validSpec(s ProtectedFileSpec) bool {
	return canonicalAbsolute(s.Directory) && validEntry(s.Name) && s.OwnerUID >= 0 && s.GID >= 0 && (s.PathOwnerUID == nil || *s.PathOwnerUID >= 0)
}
func (c *ProtectedCatalog) openDir(path string, private bool) (*os.File, error) {
	return c.openDirObserved(path, private, c.owner, false, nil)
}
func (c *ProtectedCatalog) openDirObserved(path string, private bool, expectedOwner int, readonly bool, allowedGroups map[string]int) (*os.File, error) {
	if !canonicalAbsolute(path) || !validGroupAncestors(path, readonly, allowedGroups) || private && len(allowedGroups) != 0 {
		return nil, ErrDenied
	}
	var current *os.File
	currentPath := "/"
	seenGroups := map[string]bool{}
	var parts []string
	if c.anchor != nil {
		rel, err := filepath.Rel(c.anchorPath, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, ErrDenied
		}
		fd, err := unix.Dup(int(c.anchor.Fd()))
		if err != nil {
			return nil, err
		}
		unix.CloseOnExec(fd)
		current = os.NewFile(uintptr(fd), "fixture-anchor")
		currentPath = c.anchorPath
		if rel != "." {
			parts = strings.Split(rel, string(filepath.Separator))
		}
	} else {
		fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		current = os.NewFile(uintptr(fd), "root")
		parts = strings.Split(strings.TrimPrefix(path, "/"), "/")
	}
	// Every generation of descriptor is secured before the next openat.
	if err := c.checkObservationDirectory(current, expectedOwner, readonly, currentPath, allowedGroups, seenGroups); err != nil {
		current.Close()
		return nil, err
	}
	if err := rejectObservationACL(int(current.Fd()), true, readonly); err != nil {
		current.Close()
		return nil, err
	}
	for _, part := range parts {
		if !validEntry(part) {
			current.Close()
			return nil, ErrDenied
		}
		fd, err := unix.Openat(int(current.Fd()), part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		current.Close()
		if err != nil {
			return nil, err
		}
		current = os.NewFile(uintptr(fd), part)
		currentPath = filepath.Join(currentPath, part)
		if err = c.checkObservationDirectory(current, expectedOwner, readonly, currentPath, allowedGroups, seenGroups); err != nil {
			current.Close()
			return nil, err
		}
		if err = rejectObservationACL(fd, true, readonly); err != nil {
			current.Close()
			return nil, err
		}
	}
	if len(seenGroups) != len(allowedGroups) {
		current.Close()
		return nil, ErrDenied
	}
	if private {
		if _, err := directoryID(current, c.owner, true); err != nil {
			current.Close()
			return nil, err
		}
	}
	return current, nil
}

// Group writable ancestors are permitted only by an exact, protected
// pathname-to-GID declaration for an observation-only path. Every declaration
// must actually be an ancestor, and the observed GID and group-write bit must
// match. No wildcard, world-write, owner mismatch, or mutation authority.
func validGroupAncestors(path string, readonly bool, groups map[string]int) bool {
	if len(groups) > 0 && !readonly {
		return false
	}
	for ancestor, gid := range groups {
		if gid < 0 || !canonicalAbsolute(ancestor) {
			return false
		}
		rel, err := filepath.Rel(ancestor, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return false
		}
	}
	return true
}
func (c *ProtectedCatalog) checkObservationDirectory(f *os.File, expectedOwner int, readonly bool, path string, groups map[string]int, seen map[string]bool) error {
	if f == nil {
		return ErrDenied
	}
	st := unix.Stat_t{}
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o002 != 0 {
		return ErrDenied
	}
	owner := int(st.Uid)
	if owner != c.owner && (!readonly || owner != expectedOwner) {
		return ErrDenied
	}
	gid, declared := groups[path]
	if declared {
		if !readonly || int(st.Gid) != gid || st.Mode&0o020 == 0 {
			return ErrDenied
		}
		seen[path] = true
	} else if st.Mode&0o020 != 0 {
		return ErrDenied
	}
	return nil
}
func (c *ProtectedCatalog) readonly(id string) bool {
	service, ok := c.manifest.Services[id]
	return ok && c.manifest.Modules[service.ModuleID].ProtectedOnly && len(c.policy.Services[id].Updates) == 0 && c.policy.Services[id].BackupDirectory == ""
}
func (c *ProtectedCatalog) openRef(spec ProtectedFileSpec, private bool) (FileRef, error) {
	if !validSpec(spec) || len(spec.GroupWritableAncestors) != 0 || spec.PathOwnerUID != nil && *spec.PathOwnerUID != c.owner {
		return FileRef{}, ErrDenied
	}
	d, err := c.openDir(spec.Directory, private)
	if err != nil {
		return FileRef{}, err
	}
	ref := FileRef{Dir: d, Name: spec.Name, OwnerUID: spec.OwnerUID, GID: spec.GID}
	f, _, err := openFileRef(ref, c.owner)
	if err != nil {
		d.Close()
		return FileRef{}, err
	}
	err = rejectACL(int(f.Fd()), false)
	f.Close()
	if err != nil {
		d.Close()
		return FileRef{}, err
	}
	return ref, nil
}
func (c *ProtectedCatalog) validatePlist(b LaunchBinding) error {
	if !canonicalAbsolute(b.PlistPath) {
		return ErrDenied
	}
	entry, ok := c.policy.Services[b.ServiceID]
	if !ok {
		return ErrDenied
	}
	readonly := c.readonly(b.ServiceID)
	owner := c.owner
	if readonly {
		if entry.PlistOwnerUID == nil {
			return ErrDenied
		}
		owner = *entry.PlistOwnerUID
	}
	if !readonly && entry.PlistOwnerUID != nil && *entry.PlistOwnerUID != c.owner {
		return ErrDenied
	}
	d, err := c.openDirObserved(filepath.Dir(b.PlistPath), false, owner, readonly, entry.PlistGroupWritableAncestors)
	if err != nil {
		return err
	}
	defer d.Close()
	fd, err := unix.Openat(int(d.Fd()), filepath.Base(b.PlistPath), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	st := unix.Stat_t{}
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || int(st.Uid) != owner || st.Mode&0o7022 != 0 || st.Size <= 0 {
		return ErrDenied
	}
	return rejectObservationACL(fd, false, readonly)
}
func validateProtectedPolicy(p ProtectedCatalogPolicy, m Manifest) error {
	digest, err := manifestSHA(m)
	if err != nil || p.Schema != ProtectedCatalogSchema || p.ManifestSHA256 != digest || len(p.Services) != len(m.Services) {
		return ErrDenied
	}
	locations, launches, plists := map[string]string{}, map[string]bool{}, map[string]bool{}
	for id, s := range m.Services {
		entry, ok := p.Services[id]
		if !ok || !checkBinding(entry.Binding, s) || !canonicalAbsolute(entry.Binding.PlistPath) || !validSpec(entry.Installed) || entry.RunUID < 0 || len(entry.Allowed) == 0 {
			return ErrDenied
		}
		readonly := m.Modules[s.ModuleID].ProtectedOnly
		if !validGroupAncestors(entry.Installed.Directory, readonly, entry.Installed.GroupWritableAncestors) || !validGroupAncestors(filepath.Dir(entry.Binding.PlistPath), readonly, entry.PlistGroupWritableAncestors) {
			return ErrDenied
		}
		if readonly {
			if len(entry.Updates) != 0 || entry.BackupDirectory != "" || entry.PlistOwnerUID == nil || *entry.PlistOwnerUID < 0 {
				return ErrDenied
			}
		}
		location := filepath.Join(entry.Installed.Directory, entry.Installed.Name)
		launch := entry.Binding.Domain + "\x00" + entry.Binding.Label
		if prior, exists := locations[location]; exists {
			old := p.Services[prior]
			oldService := m.Services[prior]
			// Exact shared external readonly image only. An update target
			// may never share its installed pathname with another service.
			if !readonly || !m.Modules[oldService.ModuleID].ProtectedOnly || !reflect.DeepEqual(old.Installed, entry.Installed) || !reflect.DeepEqual(old.Allowed, entry.Allowed) || !reflect.DeepEqual(old.ObservedBuilds, entry.ObservedBuilds) {
				return ErrDenied
			}
		} else {
			locations[location] = id
		}
		if launches[launch] || plists[entry.Binding.PlistPath] {
			return ErrDenied
		}
		launches[launch] = true
		plists[entry.Binding.PlistPath] = true
		for digest, v := range entry.Allowed {
			if !validIdentity(v) || v.Digest != digest {
				return ErrDenied
			}
		}
		for digest, record := range entry.ObservedBuilds {
			identity, ok := entry.Allowed[digest]
			if !ok || !adoptedMatches(record, Plan{Request: Request{ModuleID: s.ModuleID}, Artifacts: map[string]Artifact{id: {ServiceID: id, Identity: identity}}}, id) {
				return ErrDenied
			}
		}
		if len(entry.Updates) == 0 {
			if entry.BackupDirectory != "" {
				return ErrDenied
			}
			continue
		}
		if !canonicalAbsolute(entry.BackupDirectory) {
			return ErrDenied
		}
		for rid, release := range entry.Updates {
			mod := m.Modules[s.ModuleID]
			selection, ok := mod.Releases[rid]
			if !ok || !validSpec(release.Candidate) || len(release.Candidate.GroupWritableAncestors) != 0 || !validEntry(release.Candidate.Name) {
				return ErrDenied
			}
			art, ok := selection.Artifacts[id]
			if !ok {
				return ErrDenied
			}
			plan := Plan{Request: Request{ModuleID: s.ModuleID}, Artifacts: map[string]Artifact{id: art}}
			if !adoptedMatches(release.Adopted, plan, id) || entry.Allowed[art.Identity.Digest] != art.Identity {
				return ErrDenied
			}
			candidate := filepath.Join(release.Candidate.Directory, release.Candidate.Name)
			if candidate == location || release.Candidate.Directory == entry.BackupDirectory || entry.Installed.Directory == entry.BackupDirectory {
				return ErrDenied
			}
		}
	}
	for _, entry := range p.Services {
		for _, release := range entry.Updates {
			candidate := filepath.Join(release.Candidate.Directory, release.Candidate.Name)
			if _, exists := locations[candidate]; exists || plists[candidate] {
				return ErrDenied
			}
		}
		// All mutable deployment images need independent adopted build
		// evidence for every allowed old/new identity. Candidate records
		// themselves provide that evidence for new artifacts.
		if len(entry.Updates) > 0 {
			records := map[string]ArtifactRecord{}
			for k, v := range entry.ObservedBuilds {
				records[k] = v
			}
			for _, rel := range entry.Updates {
				if old, ok := records[rel.Adopted.SHA256]; ok && old != rel.Adopted {
					return ErrDenied
				}
				records[rel.Adopted.SHA256] = rel.Adopted
			}
			for digest := range entry.Allowed {
				if _, ok := records[digest]; !ok {
					return ErrDenied
				}
			}
		}
	}
	// A release is callable only if all its module services have a matching
	// update entry. Observation-only modules may exist in the complete graph.
	for mid, mod := range m.Modules {
		for rid := range mod.Releases {
			count := 0
			for _, id := range mod.Services {
				if _, ok := p.Services[id].Updates[rid]; ok {
					count++
				}
			}
			if count != 0 && count != len(mod.Services) {
				return fmt.Errorf("%w: partial protected release for %s", ErrDenied, mid)
			}
		}
	}
	return nil
}
func (c *ProtectedCatalog) lookup(b LaunchBinding) (ProtectedServicePolicy, error) {
	if c == nil || os.Geteuid() != c.owner {
		return ProtectedServicePolicy{}, ErrDenied
	}
	entry, ok := c.policy.Services[b.ServiceID]
	if !ok || entry.Binding != b {
		return ProtectedServicePolicy{}, ErrDenied
	}
	if err := c.validatePlist(b); err != nil {
		return ProtectedServicePolicy{}, err
	}
	return entry, nil
}

// PolicyDigest returns the exact bytes admitted from the root-protected
// descriptor. The outer owner authorization binds this digest as well as the
// logical manifest; a substituted candidate/path catalog is not equivalent.
func (c *ProtectedCatalog) PolicyDigest() string {
	if c == nil {
		return ""
	}
	return c.policyDigest
}
func (c *ProtectedCatalog) Service(ctx context.Context, s Service) (LaunchBinding, error) {
	if c == nil || ctx.Err() != nil {
		return LaunchBinding{}, ErrDenied
	}
	known, ok := c.manifest.Services[s.ID]
	if !ok || !reflect.DeepEqual(known, s) {
		return LaunchBinding{}, ErrDenied
	}
	entry, ok := c.policy.Services[s.ID]
	if !ok {
		return LaunchBinding{}, ErrDenied
	}
	if _, err := c.lookup(entry.Binding); err != nil {
		return LaunchBinding{}, err
	}
	return entry.Binding, nil
}
func (c *ProtectedCatalog) OpenObserved(ctx context.Context, b LaunchBinding) (ObservedArtifact, error) {
	if ctx.Err() != nil {
		return ObservedArtifact{}, ctx.Err()
	}
	entry, err := c.lookup(b)
	if err != nil {
		return ObservedArtifact{}, err
	}
	readonly := c.readonly(b.ServiceID)
	f, stamp, err := c.openObservation(entry.Installed, readonly)
	if err != nil {
		return ObservedArtifact{}, err
	}
	digest, err := c.verifyObservation(ctx, entry.Installed, readonly, f, stamp, "")
	if err != nil || entry.Allowed[digest].Digest != digest {
		f.Close()
		return ObservedArtifact{}, ErrDeploymentUnproven
	}
	allowed := make(map[string]Identity, len(entry.Allowed))
	for k, v := range entry.Allowed {
		allowed[k] = v
	}
	records := map[string]ArtifactRecord{}
	for k, v := range entry.ObservedBuilds {
		records[k] = v
	}
	for _, rel := range entry.Updates {
		records[rel.Adopted.SHA256] = rel.Adopted
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return ObservedArtifact{}, err
	}
	return ObservedArtifact{File: f, Adopted: records, Path: filepath.Join(entry.Installed.Directory, entry.Installed.Name), OwnerUID: entry.Installed.OwnerUID, ChangeTime: time.Unix(stamp.change[0], stamp.change[1]).UTC(), ModifyTime: time.Unix(stamp.modify[0], stamp.modify[1]).UTC(), GID: entry.Installed.GID, RunUID: entry.RunUID, Allowed: allowed, Revalidate: func(ctx context.Context) error {
		_, err := c.verifyObservation(ctx, entry.Installed, readonly, f, stamp, digest)
		return err
	}, Release: func() { f.Close() }}, nil
}
func (c *ProtectedCatalog) Files(ctx context.Context, p Plan, b LaunchBinding) (DeploymentFiles, error) {
	if c == nil || ctx.Err() != nil || !requestValid(p.Request) || p.ManifestSHA256 != c.policy.ManifestSHA256 {
		return DeploymentFiles{}, ErrDenied
	}
	if err := c.AuthorizeRelease(ctx, p.Request); err != nil {
		return DeploymentFiles{}, err
	}
	entry, err := c.lookup(b)
	if err != nil {
		return DeploymentFiles{}, err
	}
	service := c.manifest.Services[b.ServiceID]
	if service.ModuleID != p.Request.ModuleID {
		return DeploymentFiles{}, ErrDenied
	}
	selection, ok := entry.Updates[p.Request.ReleaseID]
	if !ok || !adoptedMatches(selection.Adopted, p, b.ServiceID) {
		return DeploymentFiles{}, ErrDenied
	}
	expected := c.manifest.Modules[p.Request.ModuleID].Releases[p.Request.ReleaseID].Artifacts[b.ServiceID]
	if p.Artifacts[b.ServiceID] != expected || entry.Allowed[p.Baseline[b.ServiceID].Identity.Digest] != p.Baseline[b.ServiceID].Identity {
		return DeploymentFiles{}, ErrDenied
	}
	installed, err := c.openRef(entry.Installed, false)
	if err != nil {
		return DeploymentFiles{}, err
	}
	candidate, err := c.openRef(selection.Candidate, false)
	if err != nil {
		installed.Dir.Close()
		return DeploymentFiles{}, err
	}
	backupDir, err := c.openDir(entry.BackupDirectory, true)
	if err != nil {
		installed.Dir.Close()
		candidate.Dir.Close()
		return DeploymentFiles{}, err
	}
	// Fixed deterministic entry derived from canonical bounded IDs. No path
	// or caller-controlled basename interpolation.
	sum := sha256.Sum256([]byte(p.Request.OperationID + "\x00" + b.ServiceID))
	backup := FileRef{Dir: backupDir, Name: "backup-" + hex.EncodeToString(sum[:]), OwnerUID: installed.OwnerUID, GID: installed.GID}
	existing, _, backupErr := openFileRef(backup, c.owner)
	if backupErr == nil {
		backupErr = rejectACL(int(existing.Fd()), false)
		existing.Close()
	}
	if backupErr != nil && !errors.Is(backupErr, unix.ENOENT) {
		installed.Dir.Close()
		candidate.Dir.Close()
		backupDir.Close()
		return DeploymentFiles{}, backupErr
	}
	return DeploymentFiles{Installed: installed, Candidate: candidate, Backup: backup, Adopted: selection.Adopted, Release: func() { installed.Dir.Close(); candidate.Dir.Close(); backupDir.Close() }}, nil
}

// AuthorizeRelease allows the owner broker to reject observation-only module
// requests before writing a journal, rather than at the first backup step.
func (c *ProtectedCatalog) AuthorizeRelease(ctx context.Context, r Request) error {
	if c == nil || os.Geteuid() != c.owner || ctx.Err() != nil || !requestValid(r) {
		return ErrDenied
	}
	mod, ok := c.manifest.Modules[r.ModuleID]
	if !ok || mod.ProtectedOnly {
		return ErrDenied
	}
	if _, ok = mod.Releases[r.ReleaseID]; !ok {
		return ErrDenied
	}
	for _, id := range mod.Services {
		if _, ok = c.policy.Services[id].Updates[r.ReleaseID]; !ok {
			return ErrDenied
		}
	}
	return nil
}
func uniqueJSONKeys(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var read func(int) bool
	read = func(depth int) bool {
		if depth > 64 {
			return false
		}
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return true
		}
		if delim == '{' {
			seen := map[string]bool{}
			for decoder.More() {
				key, err := decoder.Token()
				k, ok := key.(string)
				if err != nil || !ok || seen[strings.ToLower(k)] {
					return false
				}
				seen[strings.ToLower(k)] = true
				if !read(depth + 1) {
					return false
				}
			}
			token, err = decoder.Token()
			return err == nil && token == json.Delim('}')
		}
		if delim == '[' {
			for decoder.More() {
				if !read(depth + 1) {
					return false
				}
			}
			token, err = decoder.Token()
			return err == nil && token == json.Delim(']')
		}
		return false
	}
	if !read(0) {
		return false
	}
	_, err := decoder.Token()
	return errors.Is(err, io.EOF)
}

// VerifyFixedDeploymentPaths provides an extra scope guard for a narrowly
// installed acceptance-only broker. It does not grant a caller any path
// selection or file operation; values must be compiled policy constants.
func (c *ProtectedCatalog) VerifyFixedDeploymentPaths(serviceID string, installed ProtectedFileSpec, candidates map[string]ProtectedFileSpec, backup string, runUID int) error {
	if c == nil {
		return ErrDenied
	}
	entry, ok := c.policy.Services[serviceID]
	if !ok || !reflect.DeepEqual(entry.Installed, installed) || entry.BackupDirectory != backup || entry.RunUID != runUID || len(entry.Updates) != len(candidates) {
		return ErrDenied
	}
	for id, spec := range candidates {
		r, ok := entry.Updates[id]
		if !ok || !reflect.DeepEqual(r.Candidate, spec) {
			return ErrDenied
		}
	}
	return nil
}
