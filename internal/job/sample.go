package job

import "strconv"

// SampleBucket assigns a stable bucket to an anonymous session key.
func SampleBucket(key string) int {
	if len(key) < 8 {
		return 100
	}
	value, err := strconv.ParseUint(key[:8], 16, 32)
	if err != nil {
		return 100
	}
	return int(value % 100)
}
