// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("parsing byte sizes", func() {
	DescribeTable("should accept the byte sizes that the file_log receiver accepts", func(raw string, expected uint64) {
		size, err := parseByteSize(raw)
		Expect(err).ToNot(HaveOccurred())
		Expect(size).To(Equal(expected))
	},
		Entry("zero", "0", uint64(0)),
		Entry("bytes without unit", "1048576", uint64(1048576)),
		Entry("a fraction of a byte", "3.3", uint64(3)),
		Entry("a trailing decimal point", "3.", uint64(3)),
		Entry("kB", "1kB", uint64(1000)),
		Entry("KiB", "512KiB", uint64(512*1024)),
		Entry("MB", "1MB", uint64(1000*1000)),
		Entry("MiB", "1MiB", uint64(1024*1024)),
		Entry("lower case", "1mib", uint64(1024*1024)),
		Entry("a fraction of a unit", "0.5MiB", uint64(512*1024)),
		Entry("whitespace before the unit", "1 MiB", uint64(1024*1024)),
		Entry("GiB", "1GiB", uint64(1024*1024*1024)),
		Entry("TB", "1TB", uint64(1000*1000*1000*1000)),
		Entry("PiB", "1PiB", uint64(1024*1024*1024*1024*1024)),
		Entry("a size that exceeds int64", "10000PiB", uint64(math.MaxInt64)),
	)

	DescribeTable("should reject the byte sizes that the file_log receiver rejects", func(raw string) {
		_, err := parseByteSize(raw)
		Expect(err).To(HaveOccurred())
	},
		Entry("empty string", ""),
		Entry("negative number", "-1"),
		Entry("Kubernetes unit", "1Mi"),
		Entry("unit without b", "1M"),
		Entry("plain bytes unit", "100B"),
		Entry("unknown unit", "1EiB"),
		Entry("scientific notation", "1e6"),
		Entry("leading decimal point", ".5MiB"),
		Entry("unit only", "MiB"),
		Entry("leading whitespace", " 1MiB"),
	)
})
