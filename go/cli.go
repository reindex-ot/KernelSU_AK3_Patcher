// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func printUsage() {
	fmt.Println(T("usage1"))
	fmt.Println("  KernelSU_AK3_Patcher.exe patch <boot.img> <AnyKernel3.zip> [-o output]")
	fmt.Println("  KernelSU_AK3_Patcher.exe info <boot.img|AnyKernel3.zip>")
	fmt.Println(T("usage_gui"))
	fmt.Println(T("usage_lang"))
	fmt.Println(T("usage_avb"))
}

// stripLangArgs は --lang xx / --lang=xx を取り除き、言語を設定する。
func stripLangArgs(args []string) []string {
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--lang" && i+1 < len(args) {
			if l, ok := ParseLang(args[i+1]); ok {
				SetLang(l)
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "--lang=") {
			if l, ok := ParseLang(strings.TrimPrefix(a, "--lang=")); ok {
				SetLang(l)
			}
			continue
		}
		rest = append(rest, a)
	}
	return rest
}

func runCLI(args []string) int {
	args = stripLangArgs(args)
	if len(args) == 0 {
		printUsage()
		return 1
	}
	switch args[0] {
	case "patch":
		if len(args) < 3 {
			printUsage()
			return 1
		}
		boot, ak3 := args[1], args[2]
		out := DefaultOutputPath()
		removeAVB := true
		for i := 3; i < len(args); i++ {
			if args[i] == "-o" && i+1 < len(args) {
				out = args[i+1]
				i++
			}
			if args[i] == "--keep-avb" {
				removeAVB = false
			}
		}
		if err := PatchBoot(boot, ak3, out, removeAVB, func(s string) { fmt.Println(s) }); err != nil {
			fmt.Fprintln(os.Stderr, T("error_prefix")+err.Error())
			return 1
		}
		return 0
	case "info":
		if len(args) < 2 {
			printUsage()
			return 1
		}
		data, err := os.ReadFile(args[1])
		if err == nil && len(data) >= 8 && string(data[:8]) == "ANDROID!" {
			boot, err := ParseBootImage(data)
			if err != nil {
				fmt.Fprintln(os.Stderr, T("error_prefix")+err.Error())
				return 1
			}
			for _, l := range boot.InfoLines() {
				fmt.Println(l)
			}
			return 0
		}
		ak3, err := OpenAnyKernel3(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, T("error_prefix")+err.Error())
			return 1
		}
		for _, l := range ak3.InfoLines() {
			fmt.Println(l)
		}
		return 0
	default:
		printUsage()
		return 1
	}
}

func mustAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}
