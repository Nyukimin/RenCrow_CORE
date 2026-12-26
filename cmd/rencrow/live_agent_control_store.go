package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
)

const liveAgentStateLimit = 64 << 10

type liveAgentControlStore struct {
	path     string
	previous []byte
}

func privateLiveControlDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("live control directory must be owner-only")
	}
	return nil
}
func readLiveAgentState(path string) ([]byte, error) {
	if err := privateLiveControlDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0) || st.Size() > liveAgentStateLimit {
		return nil, errors.New("invalid private control state file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, errors.New("control state identity changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, liveAgentStateLimit+1))
	if err != nil || len(b) > liveAgentStateLimit {
		return nil, errors.New("control state unreadable")
	}
	return b, nil
}
func newLiveAgentControlStore(workspace string) (*liveAgentControlStore, agentheartbeat.LiveControlState, error) {
	v := agentheartbeat.NewLiveControlState()
	if strings.TrimSpace(workspace) == "" {
		return nil, v, errors.New("live control workspace unavailable")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, v, err
	}
	s := &liveAgentControlStore{path: filepath.Join(abs, "data", "agent_runtime_control", "state.json")}
	b, err := readLiveAgentState(s.path)
	if os.IsNotExist(err) {
		// A never-provisioned workspace has no control directory. Once
		// an owner command has created that dedicated directory, a missing
		// state is an interrupted commit or loss, not a fresh ON default.
		if _, dirErr := os.Lstat(filepath.Dir(s.path)); os.IsNotExist(dirErr) {
			return s, v, nil
		}
		return nil, v, errors.New("initialized owner control state missing")
	}
	if err != nil {
		return nil, v, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF {
		return nil, v, errors.New("invalid owner control state")
	}
	s.previous = append([]byte(nil), b...)
	return s, v, nil
}

// save is called only under the scheduler's admission lock. It reads the
// previous bytes exactly, writes into a private directory, fsyncs the new
// file and directory and does not edit the YAML configuration or any journal.
func (s *liveAgentControlStore) save(v agentheartbeat.LiveControlState) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := privateLiveControlDir(dir); err != nil {
		return err
	}
	cur, err := readLiveAgentState(s.path)
	if (err != nil && !os.IsNotExist(err)) || (!os.IsNotExist(err) && !bytes.Equal(cur, s.previous)) || (os.IsNotExist(err) && s.previous != nil) {
		return errors.New("owner control state changed on disk")
	}
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer df.Close()
	if err = df.Sync(); err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > liveAgentStateLimit {
		return errors.New("invalid control state encoding")
	}
	f, err := os.CreateTemp(dir, ".control-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Refuse modified/removed/replaced destination before commit as well.
	check, err := readLiveAgentState(s.path)
	if (err != nil && !os.IsNotExist(err)) || (!os.IsNotExist(err) && !bytes.Equal(check, s.previous)) || (os.IsNotExist(err) && s.previous != nil) {
		return errors.New("owner control state changed before commit")
	}
	if err = os.Rename(name, s.path); err != nil {
		return err
	}
	if err = df.Sync(); err != nil {
		return agentheartbeat.ErrLiveControlCommitUnknown
	}
	s.previous = append([]byte(nil), raw...)
	return nil
}
func configureLiveAgentControl(cfg *config.Config, s *agentheartbeat.Scheduler) {
	if cfg == nil || s == nil || strings.TrimSpace(cfg.WorkspaceDir) == "" {
		return
	}
	// The existing local agent owner is the only authority; no unauthenticated
	// application can mutate this state. Always recover persisted OFF intent
	// even if that owner API is later deliberately disabled.
	store, v, err := newLiveAgentControlStore(cfg.WorkspaceDir)
	if err == nil {
		err = s.InstallLiveControl(v, store.save)
	}
	if err != nil {
		s.FailClosedLiveControl()
		log.Printf("WARN: owner live agent control state unavailable; new actor work closed")
	}
}
