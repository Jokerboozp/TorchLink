package backup

import (
	"path"
	"regexp"
	"strings"
)

var harnessSessionPath = regexp.MustCompile(`^sessions/[^/]+/[^/]+/session(?:\.v[1-9][0-9]*)?\.jsonl(?:\.zstd)?$`)

// validHarnessSnapshotPath validates legacy FormatVersion 2 Harness archive
// paths during backward-compatible restore verification.
func validHarnessSnapshotPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00\r\n") || path.Clean(p) != p || path.IsAbs(p) {
		return false
	}
	if strings.HasPrefix(p, "plugins/") {
		rest := strings.TrimPrefix(p, "plugins/")
		return !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".json") && rest != ".json"
	}
	return harnessSessionPath.MatchString(p)
}
