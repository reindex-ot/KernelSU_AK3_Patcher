//go:build !windows

// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import "os"

func main() {
	SetLang(DetectLang())
	os.Exit(runCLI(os.Args[1:]))
}
