//go:build windows

// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole   = kernel32.NewProc("AttachConsole")
	procSetConsoleCP    = kernel32.NewProc("SetConsoleOutputCP")
	procGetUserLangID   = kernel32.NewProc("GetUserDefaultUILanguage")
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

// attachParentConsole はCLI実行時に親コンソールへ接続し直す。
// 本exeはwindowsguiサブシステムでビルドされるため、引数なし起動では
// コンソールは出ないが、コマンドライン実行時の出力はこの処理で表示される。
func attachParentConsole() {
	procAttachConsole.Call(attachParentProcess)
	procSetConsoleCP.Call(65001) // UTF-8
	if h, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE); err == nil && h != 0 {
		os.Stdout = os.NewFile(uintptr(h), "stdout")
	}
	if h, err := syscall.GetStdHandle(syscall.STD_ERROR_HANDLE); err == nil && h != 0 {
		os.Stderr = os.NewFile(uintptr(h), "stderr")
	}
	if h, err := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE); err == nil && h != 0 {
		os.Stdin = os.NewFile(uintptr(h), "stdin")
	}
}

func osLang() Lang {
	if l, ok := ParseLang(os.Getenv("AK3_LANG")); ok {
		return l
	}
	id, _, _ := procGetUserLangID.Call()
	switch uint16(id) {
	case 0x0411:
		return LangJA
	case 0x0804, 0x1004: // zh-CN, zh-SG
		return LangZhCN
	case 0x0404, 0x0C04, 0x1404: // zh-TW, zh-HK, zh-MO
		return LangZhTW
	}
	if uint16(id)&0x3FF == 0x09 { // English
		return LangEN
	}
	if uint16(id)&0x3FF == 0x04 { // Chinese (その他)
		return LangZhCN
	}
	return LangJA
}

func main() {
	SetLang(osLang())
	if len(os.Args) > 1 {
		attachParentConsole()
		os.Exit(runCLI(os.Args[1:]))
	}
	runGUI()
}

var langNames = []string{"日本語", "English", "简体中文", "繁體中文"}
var langCodes = []Lang{LangJA, LangEN, LangZhCN, LangZhTW}

func runGUI() {
	var bootEdit, ak3Edit, outEdit *walk.LineEdit
	var logEdit *walk.TextEdit
	var outLabel, langLabel *walk.Label
	var selBootBtn, selAk3Btn, selOutBtn, patchBtn *walk.PushButton
	var langCombo *walk.ComboBox
	var avbCheck *walk.CheckBox

	applyTexts := func() {
		outLabel.SetText(T("output"))
		langLabel.SetText(T("language"))
		selBootBtn.SetText(T("select"))
		selAk3Btn.SetText(T("select"))
		selOutBtn.SetText(T("select"))
		patchBtn.SetText(T("patch"))
		avbCheck.SetText(T("avb_remove"))
	}
	logf := func(s string) {
		if logEdit != nil {
			logEdit.AppendText(s + "\r\n")
		}
	}
	pickOpen := func(edit *walk.LineEdit, filter string) {
		dlg := &walk.FileDialog{Filter: filter, Title: T("pick_file")}
		if ok, _ := dlg.ShowOpen(nil); ok {
			edit.SetText(dlg.FilePath)
		}
	}
	pickSave := func(edit *walk.LineEdit) {
		dlg := &walk.FileDialog{Filter: "boot image (*.img)|*.img", Title: T("pick_output")}
		if ok, _ := dlg.ShowSave(nil); ok {
			edit.SetText(dlg.FilePath)
		}
	}

	initialIndex := 0
	for i, c := range langCodes {
		if c == CurrentLang() {
			initialIndex = i
		}
	}

	MainWindow{
		Title:  "KernelSU AnyKernel3 Patcher",
		Size:   Size{Width: 640, Height: 500},
		Layout: VBox{},
		Children: []Widget{
			Composite{
				Layout: Grid{Columns: 3},
				Children: []Widget{
					Label{Text: "boot.img"},
					LineEdit{AssignTo: &bootEdit},
					PushButton{AssignTo: &selBootBtn, Text: T("select"), OnClicked: func() { pickOpen(bootEdit, "boot image (*.img)|*.img") }},
					Label{Text: "AnyKernel3 zip"},
					LineEdit{AssignTo: &ak3Edit},
					PushButton{AssignTo: &selAk3Btn, Text: T("select"), OnClicked: func() { pickOpen(ak3Edit, "zip (*.zip)|*.zip") }},
					Label{AssignTo: &outLabel, Text: T("output")},
					LineEdit{AssignTo: &outEdit, Text: DefaultOutputPath()},
					PushButton{AssignTo: &selOutBtn, Text: T("select"), OnClicked: func() { pickSave(outEdit) }},
					Label{AssignTo: &langLabel, Text: T("language")},
					ComboBox{
						AssignTo:     &langCombo,
						Model:        langNames,
						CurrentIndex: initialIndex,
						OnCurrentIndexChanged: func() {
							idx := langCombo.CurrentIndex()
							if idx >= 0 && idx < len(langCodes) {
								SetLang(langCodes[idx])
								applyTexts()
							}
						},
					},
					Label{Text: ""},
				},
			},
			CheckBox{AssignTo: &avbCheck, Text: T("avb_remove"), Checked: true},
			PushButton{
				AssignTo: &patchBtn,
				Text:     T("patch"),
				OnClicked: func() {
					boot := strings.TrimSpace(bootEdit.Text())
					ak3 := strings.TrimSpace(ak3Edit.Text())
					out := strings.TrimSpace(outEdit.Text())
					if boot == "" || ak3 == "" {
						walk.MsgBox(nil, T("not_selected_title"), T("not_selected"), walk.MsgBoxIconWarning)
						return
					}
					if out == "" {
						out = DefaultOutputPath()
						outEdit.SetText(out)
					}
					if err := PatchBoot(boot, ak3, out, avbCheck.Checked(), logf); err != nil {
						logf(T("error_prefix") + err.Error())
						walk.MsgBox(nil, T("error_title"), err.Error(), walk.MsgBoxIconError)
						return
					}
					walk.MsgBox(nil, T("done_title"), fmt.Sprintf(T("done_msg"), out), walk.MsgBoxIconInformation)
				},
			},
			TextEdit{AssignTo: &logEdit, ReadOnly: true, VScroll: true},
		},
	}.Run()
}
