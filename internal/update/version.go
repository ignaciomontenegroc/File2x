package update

import (
	"fmt"
	"strconv"
	"strings"
)

type semanticVersion struct {
	major uint64
	minor uint64
	patch uint64
}

func parseStableVersion(value string) (semanticVersion, error) {
	original := value
	if strings.HasPrefix(value, "v") {
		value = strings.TrimPrefix(value, "v")
	}
	if value == "" || strings.ContainsAny(value, "+-") {
		return semanticVersion{}, fmt.Errorf("%q is not a stable semantic version", original)
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return semanticVersion{}, fmt.Errorf("%q is not a stable semantic version", original)
	}
	parsed := semanticVersion{}
	values := []*uint64{&parsed.major, &parsed.minor, &parsed.patch}
	for index, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return semanticVersion{}, fmt.Errorf("%q is not a stable semantic version", original)
		}
		for _, character := range part {
			if character < '0' || character > '9' {
				return semanticVersion{}, fmt.Errorf("%q is not a stable semantic version", original)
			}
		}
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return semanticVersion{}, fmt.Errorf("%q is not a stable semantic version: %w", original, err)
		}
		*values[index] = number
	}
	return parsed, nil
}

func compareVersions(first, second semanticVersion) int {
	firstParts := [...]uint64{first.major, first.minor, first.patch}
	secondParts := [...]uint64{second.major, second.minor, second.patch}
	for index := range firstParts {
		if firstParts[index] < secondParts[index] {
			return -1
		}
		if firstParts[index] > secondParts[index] {
			return 1
		}
	}
	return 0
}

func formatPublicVersion(version semanticVersion) string {
	if version.patch == 0 {
		return fmt.Sprintf("%d.%d", version.major, version.minor)
	}
	return fmt.Sprintf("%d.%d.%d", version.major, version.minor, version.patch)
}

// PublicVersionForRelease converts a canonical stable release version to the
// compact version exposed by the public version command.
func PublicVersionForRelease(release string) (string, error) {
	version, err := parseStableVersion(release)
	if err != nil {
		return "", err
	}
	return formatPublicVersion(version), nil
}
