package agmsg

import (
	"strconv"
	"strings"
)

// TestedAgmsgVersion is the agmsg release panemux's integration was checked
// against: the script argument shapes in
// docs/backend/agent-board/agmsg.md#integration-with-agmsg were read from this
// version's own source, not inferred.
//
// docs/backend/agent-board/agmsg.md's version coverage rules require a pinned
// tested version because agmsg's own compatibility promise covers reading
// through scripts/api.sh only. The send.sh argument contract
// and install.sh behavior used by managed Install / Update carry no such
// promise, so an agmsg upgrade can change them without that being a bug
// on agmsg's side.
const TestedAgmsgVersion = "1.10.1"

// agmsgRelease is a parsed major.minor.patch, the only part of an agmsg
// version string panemux compares.
type agmsgRelease struct {
	major, minor, patch int
}

// parseAgmsgRelease extracts the release from one of the several strings an
// agmsg install's VERSION file can hold.
//
// There is no single canonical form. agmsg's repository carries a bare
// "1.2.0", but install.sh writes a provenance version into the install root
// instead: `git describe` output when installing from a checkout ("v1.2.0",
// "v1.2.0-6-g1a2b3c4" past the tag, "-dirty" on a modified tree), falling
// back to the bare VERSION only for a tarball install (npx/setup.sh, which
// has no .git to describe). Only a leading "v" is normalized.
//
// Non-release provenance (describe counts, dirty trees and prereleases) cannot
// be ordered against the pinned release. Return unknown instead of treating a
// different source tree as equal or offering a possible downgrade.
func parseAgmsgRelease(raw string) (agmsgRelease, bool) {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")

	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return agmsgRelease{}, false
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return agmsgRelease{}, false
		}
		nums[i] = n
	}
	return agmsgRelease{major: nums[0], minor: nums[1], patch: nums[2]}, true
}
