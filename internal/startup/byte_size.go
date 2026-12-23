// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// byteSizeRegex is the syntax for byte sizes of the file_log receiver, see
// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.167.0/pkg/stanza/operator/helper/bytesize.go.
// The Helm chart validates operator.collectors.file_log.max_log_size with the same expression.
var byteSizeRegex = regexp.MustCompile(`^(\d+\.?\d*)\s*([kKmMgGtTpP]i?[bB])?$`)

// parseByteSize parses a byte size with the same syntax as the file_log receiver: a number with an optional decimal
// (kB, MB, ...) or binary (KiB, MiB, ...) unit, which is not case-sensitive. Fractions of a byte are cut off, and sizes
// that exceed the range of int64 are reduced to its maximum.
func parseByteSize(raw string) (uint64, error) {
	matches := byteSizeRegex.FindStringSubmatch(raw)
	if matches == nil {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	size, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte size %q: %w", raw, err)
	}
	if unit := strings.ToLower(matches[2]); unit != "" {
		base := 1000.0
		if strings.Contains(unit, "i") {
			base = 1024.0
		}
		size *= math.Pow(base, float64(strings.IndexByte("kmgtp", unit[0])+1))
	}
	if size >= math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return uint64(size), nil
}
