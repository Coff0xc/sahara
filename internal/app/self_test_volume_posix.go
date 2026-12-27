//go:build !windows

package app

import "strings"

func localSelfTestVolume(path string) bool { return !strings.HasPrefix(path, "//") }
