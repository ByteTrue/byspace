package server

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

const providerCatalogDirectoryTimeout = 250 * time.Millisecond

type providerCatalogDirectoryCheck struct {
	done chan struct{}
	err  error
}

type providerCatalogDirectoryState struct {
	slots  chan struct{}
	checks map[string]*providerCatalogDirectoryCheck
	// Controlled filesystem boundary; production uses statProviderCatalogDirectory.
	stat func(string) error
}

type providerCatalogWorkspace struct {
	cwd     string
	catalog *providerCatalog
}

type providerCatalogWorkspaceCheck struct {
	workspace providerCatalogWorkspace
	missing   bool
}

func statProviderCatalogDirectory(cwd string) error {
	info, err := os.Stat(cwd)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &os.PathError{Op: "stat", Path: cwd, Err: syscall.ENOTDIR}
	}
	return nil
}

// Uncertain I/O and checks which exceed the whole pruning budget retain the target. Stat itself
// is not cancellable on every OS; slots stay occupied until it returns, bounding stranded checks.
func (s *Server) providerCatalogDirectoryMissing(ctx context.Context, cwd string) bool {
	if ctx.Err() != nil {
		return false
	}
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || ctx.Err() != nil {
		s.providerCatalogMu.Unlock()
		return false
	}
	state := &s.providerCatalogDirectories
	if state.slots == nil {
		state.slots = make(chan struct{}, providerCatalogProbeLimit)
		state.checks = make(map[string]*providerCatalogDirectoryCheck)
	}
	check := state.checks[cwd]
	if check == nil {
		check = &providerCatalogDirectoryCheck{done: make(chan struct{})}
		state.checks[cwd] = check
		stat := state.stat
		if stat == nil {
			stat = statProviderCatalogDirectory
		}
		slots := state.slots
		go func() {
			var err error
			select {
			case slots <- struct{}{}:
				if ctx.Err() == nil {
					err = stat(cwd)
				} else {
					err = ctx.Err()
				}
				<-slots
			case <-ctx.Done():
				err = ctx.Err()
			}
			s.providerCatalogMu.Lock()
			check.err = err
			delete(state.checks, cwd)
			close(check.done)
			s.providerCatalogMu.Unlock()
		}()
	}
	s.providerCatalogMu.Unlock()
	select {
	case <-ctx.Done():
		return false
	case <-check.done:
		return errors.Is(check.err, os.ErrNotExist) || errors.Is(check.err, syscall.ENOTDIR)
	}
}

func (s *Server) pruneProviderCatalogWorkspaces(ctx context.Context, invalidated <-chan struct{}) []string {
	s.providerCatalogMu.Lock()
	workspaces := make([]providerCatalogWorkspace, 0, len(s.providerCatalogs))
	for cwd, catalog := range s.providerCatalogs {
		if cwd != "" {
			workspaces = append(workspaces, providerCatalogWorkspace{cwd: cwd, catalog: catalog})
		}
	}
	s.providerCatalogMu.Unlock()
	checkCtx, cancel := context.WithTimeout(ctx, providerCatalogDirectoryTimeout)
	defer cancel()
	pending := make(chan providerCatalogWorkspace, len(workspaces))
	checked := make(chan providerCatalogWorkspaceCheck, len(workspaces))
	for _, workspace := range workspaces {
		pending <- workspace
	}
	close(pending)
	for range min(providerCatalogProbeLimit, len(workspaces)) {
		go func() {
			for workspace := range pending {
				checked <- providerCatalogWorkspaceCheck{workspace: workspace, missing: s.providerCatalogDirectoryMissing(checkCtx, workspace.cwd)}
			}
		}()
	}
	live := make([]string, 0, len(workspaces))
	removed := false
	for range workspaces {
		check := <-checked
		s.providerCatalogMu.Lock()
		if invalidated != s.providerCatalogInvalidated || s.providerCatalogCacheClosed {
			s.providerCatalogMu.Unlock()
			continue
		}
		cwd := check.workspace.cwd
		if !check.missing {
			if s.providerCatalogs[cwd] != nil {
				live = append(live, cwd)
			}
		} else if s.providerCatalogs[cwd] == check.workspace.catalog && s.providerCatalogRefreshing[cwd] == nil && len(s.providerCatalogProviderRefreshing[cwd]) == 0 {
			delete(s.providerCatalogs, cwd)
			delete(s.providerCatalogDiscovered, cwd)
			delete(s.providerCatalogPublished, cwd)
			removed = true
		}
		s.providerCatalogMu.Unlock()
	}
	if removed {
		configHash := providerCatalogConfigHash(s.store.LoadDaemonConfig(), s.piCommand)
		s.catalogCacheWriteMu.Lock()
		s.providerCatalogMu.Lock()
		data, ok := s.providerCatalogCacheDataLocked(configHash)
		s.providerCatalogMu.Unlock()
		if ok {
			s.writeProviderCatalogCache(data)
		}
		s.catalogCacheWriteMu.Unlock()
	}
	return live
}
