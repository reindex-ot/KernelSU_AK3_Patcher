// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"strings"
)

// 対応言語: 日本語 / English / 简体中文 / 繁體中文
// 既定はOSの表示言語に追従 (auto)。GUIのコンボボックスと CLI の --lang / 環境変数 AK3_LANG で切替可能。

type Lang string

const (
	LangJA    Lang = "ja"
	LangEN    Lang = "en"
	LangZhCN  Lang = "zh-CN"
	LangZhTW  Lang = "zh-TW"
)

var currentLang = LangJA

func SetLang(l Lang) {
	switch l {
	case LangJA, LangEN, LangZhCN, LangZhTW:
		currentLang = l
	}
}

func CurrentLang() Lang { return currentLang }

func ParseLang(s string) (Lang, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ja", "ja-jp", "japanese":
		return LangJA, true
	case "en", "en-us", "en-gb", "english":
		return LangEN, true
	case "zh", "zh-cn", "zh-hans", "zh-sg":
		return LangZhCN, true
	case "zh-tw", "zh-hant", "zh-hk", "zh-mo":
		return LangZhTW, true
	}
	return "", false
}

// DetectLang は環境変数 AK3_LANG / LANG から言語を推定する (Windows版はOS言語で上書きする)。
func DetectLang() Lang {
	for _, v := range []string{os.Getenv("AK3_LANG"), os.Getenv("LANG"), os.Getenv("LC_ALL")} {
		if l, ok := ParseLang(strings.Split(v, ".")[0]); ok {
			return l
		}
	}
	return LangJA
}

var tr = map[string]map[Lang]string{
	"select": {
		LangJA: "選択", LangEN: "Browse", LangZhCN: "选择", LangZhTW: "選擇",
	},
	"output": {
		LangJA: "出力先", LangEN: "Output", LangZhCN: "输出到", LangZhTW: "輸出到",
	},
	"language": {
		LangJA: "言語", LangEN: "Language", LangZhCN: "语言", LangZhTW: "語言",
	},
	"patch": {
		LangJA: "パッチ適用", LangEN: "Apply patch", LangZhCN: "应用补丁", LangZhTW: "套用修補",
	},
	"pick_file": {
		LangJA: "ファイルを選択", LangEN: "Select a file", LangZhCN: "选择文件", LangZhTW: "選擇檔案",
	},
	"pick_output": {
		LangJA: "出力先を選択", LangEN: "Select output file", LangZhCN: "选择输出文件", LangZhTW: "選擇輸出檔案",
	},
	"not_selected_title": {
		LangJA: "未選択", LangEN: "Not selected", LangZhCN: "未选择", LangZhTW: "未選擇",
	},
	"not_selected": {
		LangJA: "boot.img と AnyKernel3 zip を選んでください",
		LangEN: "Please select a boot.img and an AnyKernel3 zip",
		LangZhCN: "请选择 boot.img 和 AnyKernel3 zip",
		LangZhTW: "請選擇 boot.img 和 AnyKernel3 zip",
	},
	"done_title": {
		LangJA: "完了", LangEN: "Done", LangZhCN: "完成", LangZhTW: "完成",
	},
	"done_msg": {
		LangJA: "出力しました:\n%s", LangEN: "Written to:\n%s", LangZhCN: "已输出到:\n%s", LangZhTW: "已輸出到:\n%s",
	},
	"error_title": {
		LangJA: "エラー", LangEN: "Error", LangZhCN: "错误", LangZhTW: "錯誤",
	},
	"error_prefix": {
		LangJA: "エラー: ", LangEN: "Error: ", LangZhCN: "错误: ", LangZhTW: "錯誤: ",
	},
	"usage1": {
		LangJA: "使い方:", LangEN: "Usage:", LangZhCN: "用法:", LangZhTW: "用法:",
	},
	"usage_gui": {
		LangJA: "  引数なしで実行するとGUIが開きます",
		LangEN: "  Run without arguments to open the GUI",
		LangZhCN: "  不带参数运行将打开 GUI",
		LangZhTW: "  不帶參數執行將開啟 GUI",
	},
	"usage_lang": {
		LangJA: "  --lang ja|en|zh-CN|zh-TW で言語指定 (環境変数 AK3_LANG でも可)",
		LangEN: "  Use --lang ja|en|zh-CN|zh-TW to set the language (or env AK3_LANG)",
		LangZhCN: "  使用 --lang ja|en|zh-CN|zh-TW 指定语言 (也可用环境变量 AK3_LANG)",
		LangZhTW: "  使用 --lang ja|en|zh-CN|zh-TW 指定語言 (也可用環境變數 AK3_LANG)",
	},
	"header_version": {
		LangJA: "header version", LangEN: "header version", LangZhCN: "header version", LangZhTW: "header version",
	},
	"page_size": {
		LangJA: "page size", LangEN: "page size", LangZhCN: "page size", LangZhTW: "page size",
	},
	"os_version": {
		LangJA: "os version", LangEN: "os version", LangZhCN: "os version", LangZhTW: "os version",
	},
	"patch_level_word": {
		LangJA: "patch", LangEN: "patch", LangZhCN: "补丁级别", LangZhTW: "修補層級",
	},
	"avb_footer_note": {
		LangJA: "あり",
		LangEN: "present",
		LangZhCN: "有",
		LangZhTW: "有",
	},
	"avb_remove": {
		LangJA: "AVBフッターを取り除く",
		LangEN: "Remove AVB footer",
		LangZhCN: "移除 AVB 页脚",
		LangZhTW: "移除 AVB 頁尾",
	},
	"avb_kept_log": {
		LangJA: "AVBフッターを保持しました (サイズ情報のみ更新。vbmeta内のハッシュは元のbootのままなので検証は通りません)",
		LangEN: "Kept the AVB footer (size fields updated; the hash in vbmeta still covers the original boot, so verification will not pass)",
		LangZhCN: "已保留 AVB 页脚 (仅更新了大小字段; vbmeta 中的哈希仍对应原始 boot, 校验不会通过)",
		LangZhTW: "已保留 AVB 頁尾 (僅更新了大小欄位; vbmeta 中的雜湊仍對應原始 boot, 校驗不會通過)",
	},
	"usage_avb": {
		LangJA: "  patch時の --keep-avb でAVBフッターを保持 (既定は取り除く)",
		LangEN: "  Use --keep-avb with patch to keep the AVB footer (removed by default)",
		LangZhCN: "  patch 时加 --keep-avb 可保留 AVB 页脚 (默认移除)",
		LangZhTW: "  patch 時加 --keep-avb 可保留 AVB 頁尾 (預設移除)",
	},
	"device_note": {
		LangJA: " (PCでは照合できません。対象機種か目視確認を)",
		LangEN: " (cannot be verified on PC; check your device manually)",
		LangZhCN: " (无法在 PC 上校验, 请手动确认机型)",
		LangZhTW: " (無法在 PC 上校驗, 請手動確認機型)",
	},
	"dtbo_note": {
		LangJA: "zip内にありますが boot.img 対象外です (別パーティション)",
		LangEN: "present in the zip but not part of boot.img (separate partition)",
		LangZhCN: "zip 中包含, 但不属于 boot.img (独立分区)",
		LangZhTW: "zip 中包含, 但不屬於 boot.img (獨立分區)",
	},
	"avb_warning": {
		LangJA: "警告: AVBフッタを取り除きます。vbmeta側で検証を無効化していないと起動しません",
		LangEN: "Warning: removing the AVB footer. The device will not boot unless vbmeta verification is disabled",
		LangZhCN: "警告: 将移除 AVB 页脚。若 vbmeta 校验未禁用, 设备将无法启动",
		LangZhTW: "警告: 將移除 AVB 頁尾。若 vbmeta 校驗未停用, 裝置將無法啟動",
	},
	"overlay_applied": {
		LangJA: "ramdiskオーバーレイ適用: %dファイル",
		LangEN: "ramdisk overlay applied: %d files",
		LangZhCN: "已应用 ramdisk 覆盖层: %d 个文件",
		LangZhTW: "已套用 ramdisk 覆蓋層: %d 個檔案",
	},
	"done_log": {
		LangJA: "完了: %s (%d bytes, 元 %d bytes)",
		LangEN: "Done: %s (%d bytes, was %d bytes)",
		LangZhCN: "完成: %s (%d 字节, 原 %d 字节)",
		LangZhTW: "完成: %s (%d 位元組, 原 %d 位元組)",
	},
	"backup_warning": {
		LangJA: "焼く前に元のboot.imgのバックアップを必ず残してください",
		LangEN: "Always keep a backup of the original boot.img before flashing",
		LangZhCN: "刷入前请务必保留原始 boot.img 的备份",
		LangZhTW: "刷入前請務必保留原始 boot.img 的備份",
	},
	"err_too_small": {
		LangJA: "ファイルが小さすぎます (boot.imgではありません)",
		LangEN: "File is too small (not a boot.img)",
		LangZhCN: "文件过小 (不是 boot.img)",
		LangZhTW: "檔案過小 (不是 boot.img)",
	},
	"err_not_boot": {
		LangJA: "ANDROID! マジックがありません (boot.imgではありません)",
		LangEN: "No ANDROID! magic (not a boot.img)",
		LangZhCN: "没有 ANDROID! 魔数 (不是 boot.img)",
		LangZhTW: "沒有 ANDROID! 魔數 (不是 boot.img)",
	},
	"err_no_kernel": {
		LangJA: "zip内にカーネル (Image / zImage 等) が見つかりません。AnyKernel3形式のzipか確認してください",
		LangEN: "No kernel (Image / zImage, etc.) found in the zip. Check that it is an AnyKernel3 zip",
		LangZhCN: "zip 中未找到内核 (Image / zImage 等)。请确认是 AnyKernel3 格式的 zip",
		LangZhTW: "zip 中未找到核心 (Image / zImage 等)。請確認是 AnyKernel3 格式的 zip",
	},
	"err_verify": {
		LangJA: "検証失敗: %w", LangEN: "Verification failed: %w", LangZhCN: "校验失败: %w", LangZhTW: "校驗失敗: %w",
	},
	"err_kernel_mismatch": {
		LangJA: "検証失敗: 再パースしたカーネルがzipのカーネルと一致しません",
		LangEN: "Verification failed: re-parsed kernel does not match the kernel in the zip",
		LangZhCN: "校验失败: 重新解析的内核与 zip 中的内核不一致",
		LangZhTW: "校驗失敗: 重新解析的核心與 zip 中的核心不一致",
	},
	"err_version_changed": {
		LangJA: "検証失敗: header versionが変わりました",
		LangEN: "Verification failed: header version changed",
		LangZhCN: "校验失败: header version 已改变",
		LangZhTW: "校驗失敗: header version 已改變",
	},
	"err_ramdisk_empty": {
		LangJA: "ramdiskが空のためオーバーレイできません",
		LangEN: "Ramdisk is empty, cannot apply overlay",
		LangZhCN: "ramdisk 为空, 无法应用覆盖层",
		LangZhTW: "ramdisk 為空, 無法套用覆蓋層",
	},
}

func T(key string) string {
	if m, ok := tr[key]; ok {
		if s, ok := m[currentLang]; ok {
			return s
		}
		if s, ok := m[LangEN]; ok {
			return s
		}
	}
	return key
}
