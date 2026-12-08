package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const localNodesFile = "local-nodes.json"

func (s *Store) loadLocalNodes() (*Snapshot, error) {
	path := filepath.Join(s.dir, localNodesFile)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil, nil
	}
	data, err := readPrivateFile(path)
	if err != nil {
		return nil, err
	}
	var local persistedSnapshot
	if err := json.Unmarshal(data, &local); err != nil {
		return nil, errCode("malformed_store")
	}
	snap := local.toSnapshot()
	RememberSecrets(snap, "")
	return snap, nil
}

func (s *Store) localSnapshot(now time.Time) (*Snapshot, bool, bool, error) {
	ps, err := s.Load()
	if err != nil {
		return nil, false, true, err
	}
	snap, stale, expired, subscriptionErr := UsableSnapshot(ps, now)
	local, err := s.loadLocalNodes()
	if err != nil {
		return snap, stale, expired, err
	}
	if local == nil || len(local.Nodes) == 0 {
		return snap, stale, expired, subscriptionErr
	}
	if expired {
		return local, false, false, nil
	}
	seen := make(map[string]bool, len(snap.Nodes))
	for _, node := range snap.Nodes {
		seen[node.TransportKey()] = true
	}
	for _, node := range local.Nodes {
		if !seen[node.TransportKey()] {
			snap.Nodes = append(snap.Nodes, node)
		}
	}
	snap.NodeCount = len(snap.Nodes)
	return snap, stale, false, nil
}

func cmdLocalNodes(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 1 || args[0] != "--stdin" {
		return errCode("usage")
	}
	store, err := OpenStore()
	if err != nil {
		return err
	}
	if store.ManagedActive() {
		return errCode("managed_active")
	}
	raw, err := io.ReadAll(io.LimitReader(in, MaxDocumentBytes+1))
	if err != nil {
		return errCode("stdin_read")
	}
	snap, err := ParseDocument(raw, FormatAuto)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(snapshotPersist(snap), "", "  ")
	if err != nil {
		return errCode("store_io")
	}
	if err := atomicWrite(filepath.Join(store.dir, localNodesFile), data, privateFilePerm); err != nil {
		return err
	}
	fmt.Fprintf(out, "saved %d local nodes (%d skipped)\n", snap.NodeCount, snap.Skipped)
	if _, running := IsSupervisorRunning(); running {
		resp, err := DialControl("reload-managed", 5*time.Second)
		if err != nil {
			return err
		}
		if !resp.OK {
			return errCode(orCode(resp.Error, "reload_failed"))
		}
	}
	return nil
}
