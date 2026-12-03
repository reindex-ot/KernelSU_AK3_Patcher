// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import "testing"

func TestI18nKeysAllLangs(t *testing.T) {
	langs := []Lang{LangJA, LangEN, LangZhCN, LangZhTW}
	for key, m := range tr {
		for _, l := range langs {
			if m[l] == "" {
				t.Errorf("キー %s に言語 %s の訳がありません", key, l)
			}
		}
	}
}

func TestParseLang(t *testing.T) {
	cases := map[string]Lang{
		"ja": LangJA, "en-US": LangEN, "zh-CN": LangZhCN, "zh-TW": LangZhTW, "zh-Hant": LangZhTW,
	}
	for in, want := range cases {
		got, ok := ParseLang(in)
		if !ok || got != want {
			t.Errorf("ParseLang(%q) = %v,%v want %v", in, got, ok, want)
		}
	}
	if _, ok := ParseLang("xx"); ok {
		t.Error("不明な言語が受理されました")
	}
}
