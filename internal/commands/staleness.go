package commands

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
	"github.com/GPULab-AI/gpulab-cli/internal/output"
)

// staleResult records whether a replica started before the volume's newest
// (code) file, i.e. it may be running code older than what's on disk — the
// classic stale-replica trap where a /restart that didn't reload code leaves an
// old worker crashing while the volume already has the fix.
type staleResult struct {
	Checked    bool
	Stale      bool
	Unknown    bool // could not determine (unparseable time or no code file found)
	NewestFile string
	NewestTime time.Time
}

// noiseFileSuffixes are runtime-written artifacts that should not count as
// "newer code" — they change constantly and would make every replica look stale.
var noiseFileSuffixes = []string{
	".log", ".pyc", ".pyo", ".pid", ".lock", ".tmp", ".temp",
	".swp", ".swo", ".cache", ".out", ".err", ".sqlite", ".db",
}

// noiseDirNames are directories skipped entirely during the newest-file scan.
var noiseDirNames = map[string]bool{
	"__pycache__": true, ".cache": true, ".git": true, "logs": true,
	"log": true, "tmp": true, "temp": true, "node_modules": true,
	".ipynb_checkpoints": true, "outputs": true, "output": true,
	"generations": true, "results": true, "samples": true, "uploads": true,
}

func isNoiseFile(name string) bool {
	lower := strings.ToLower(name)
	for _, suffix := range noiseFileSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return lower == ".ds_store"
}

// inferServerLocation extracts the explicit timezone offset emitted on replica
// timestamps (e.g. "+05:30" on `2026-12-12T16:46:32+05:30`). The volume file
// listing endpoint omits the timezone suffix (`2026-12-12T16:44:22`) while
// formatting wall-clock times in the same server timezone; parsing those naive
// mtimes as UTC made fresh replicas appear stale for +offset hours.
func inferServerLocation(replicas []api.ServerlessReplica) *time.Location {
	for _, r := range replicas {
		for _, raw := range []string{r.CreatedAt, r.UpdatedAt} {
			if t, ok := output.ParseTimestamp(raw); ok {
				if _, offset := t.Zone(); offset != 0 {
					return t.Location()
				}
			}
		}
	}
	return time.UTC
}

// newestVolumeFile walks a volume up to maxDepth directory levels and returns
// the most recently modified non-noise file and its mtime. The walk is bounded
// so this stays cheap for the common case (code in the root or a subdirectory).
func newestVolumeFile(client *api.Client, volumeUUID, dir string, maxDepth int, naiveLoc *time.Location) (newestPath string, newest time.Time, err error) {
	resp, err := client.ListVolumeFiles(volumeUUID, dir)
	if err != nil {
		return "", time.Time{}, err
	}
	for _, item := range resp.Items {
		if item.IsDirectory {
			if maxDepth > 0 && !noiseDirNames[strings.ToLower(item.Name)] {
				childPath, childTime, cerr := newestVolumeFile(client, volumeUUID, item.Path, maxDepth-1, naiveLoc)
				if cerr == nil && childTime.After(newest) {
					newest, newestPath = childTime, childPath
				}
			}
			continue
		}
		if isNoiseFile(item.Name) {
			continue
		}
		if t, ok := output.ParseTimestampInLocation(item.Modified, naiveLoc); ok && t.After(newest) {
			newest, newestPath = t, item.Path
		}
	}
	return newestPath, newest, nil
}

// computeReplicaStaleness flags each replica that started before the volume's
// newest code file. codePath scopes the scan to a subdirectory (empty = whole
// volume). An empty volumeUUID (endpoint has no volume) returns an error so
// callers can explain why staleness can't be determined.
func computeReplicaStaleness(client *api.Client, volumeUUID, codePath string, replicas []api.ServerlessReplica, maxDepth int) (map[string]*staleResult, error) {
	if volumeUUID == "" {
		return nil, fmt.Errorf("endpoint has no network volume to compare against")
	}
	naiveLoc := inferServerLocation(replicas)
	newestFile, newest, err := newestVolumeFile(client, volumeUUID, strings.Trim(codePath, "/"), maxDepth, naiveLoc)
	if err != nil {
		return nil, err
	}
	return evaluateReplicaStaleness(replicas, newestFile, newest), nil
}

func evaluateReplicaStaleness(replicas []api.ServerlessReplica, newestFile string, newest time.Time) map[string]*staleResult {
	out := make(map[string]*staleResult, len(replicas))
	for _, r := range replicas {
		res := &staleResult{Checked: true, NewestFile: newestFile, NewestTime: newest}
		t, ok := output.ParseTimestamp(r.CreatedAt)
		if !ok || newest.IsZero() {
			// Can't compare — don't claim "fresh" when we simply don't know.
			res.Unknown = true
		} else {
			res.Stale = t.Before(newest)
		}
		out[r.UUID] = res
	}
	return out
}

// shortVolumePath trims a long volume path to its last two segments for display.
func shortVolumePath(p string) string {
	p = strings.Trim(p, "/")
	if p == "" {
		return "(root)"
	}
	parts := strings.Split(p, "/")
	if len(parts) <= 2 {
		return p
	}
	return ".../" + path.Join(parts[len(parts)-2:]...)
}
