# KernelSU AnyKernel3 Patcher (PC版)

KernelSUのAnyKernel3 zipを、PC上で `boot.img` に適用するツール。
KernelSU公式の手動手順（magiskbootでunpack → `kernel` をzip内の `Image` に差し替え → repack）を、magiskboot無し・Python標準ライブラリだけで再現したもの。

## 使い方

### Windows exe（推奨・単体で動作）
`KernelSU_AK3_Patcher.exe`（5.7MB、Go製・依存なし）をダブルクリックするとGUIが開く。GUIサブシステムでビルドしているため、起動時にコンソール（CUI）は表示されない。
引数付きで実行するとCLIとしても動く（その場合だけ親コンソールへ再接続して出力する。同じコマンド体系）。
多言語対応: 日本語 / English / 简体中文 / 繁體中文。既定はWindowsの表示言語に追従し、GUI右下の言語コンボボックスで即時切替可能。CLIは `--lang ja|en|zh-CN|zh-TW` または環境変数 `AK3_LANG` で指定。
Windows実機での起動確認は未実施（PE32+ GUI x86-64形式・ロジックと言語切替のテストは検証済み）。

### GUI（Python版・ダブルクリック起動）
```
python kernelsu_ak3_patcher.py
```
boot.img、AnyKernel3 zip、出力先を選んで「パッチ適用」。

Python版をWindowsでexe化する場合（Windows側で実行）:
```
build_exe.bat
```
`dist\KernelSU_AK3_Patcher.exe` ができる（PyInstaller使用）。

Go版の再ビルド: `go/` 内で `GOOS=windows GOARCH=amd64 go build -o ../KernelSU_AK3_Patcher.exe .`（要 Go 1.23）

### CLI
```
python kernelsu_ak3_patcher.py patch boot.img KernelSU-AnyKernel3.zip -o boot_patched.img
python kernelsu_ak3_patcher.py info boot.img
python kernelsu_ak3_patcher.py info KernelSU-AnyKernel3.zip
```

## 対応・仕様
- boot header **v0 / v1 / v2 / v3 / v4**
- zip内のカーネル探索: `Image`, `Image.gz`, `Image.lz4`, `Image.gz-dtb`, `zImage`, `kernel` 等（ルート優先、サブフォルダも探索）
- cmdline / extra_cmdline / os_version / patch level / ページサイズ / 各アドレスを保持し、v0〜v2は id (SHA-1) を再計算
- zip内に `dtb` ファイルがあれば dtb セクションへ反映
- zip内に `ramdisk/` オーバーレイがあれば ramdisk (cpio) へ重ねる。圧縮形式は raw / gzip / xz / lzma / bzip2 / lz4 (frame・legacy) に対応し、元の形式で再圧縮
- パッチ後に再パースして「カーネルがzipのものと一致するか」を自動検証。不一致なら出力しない
- 出力先の既定は **exeと同じディレクトリの `Patched_boot.img`**（GUIでは初期表示、変更も可能。CLIで `-o` 指定時はそちら優先）
- AVBフッタ付き boot.img は検出する。除去するかは切替可能: GUIのチェックボックス「AVBフッターを取り除く」（既定ON）／ CLIの `--keep-avb`（付けると保持）。保持する場合は元のvbmeta blobを付け直し、フッタ内のサイズ情報だけ新しいイメージに合わせて更新する。ただしvbmeta内のハッシュは元のbootに対するものなので、保持しても検証は通らない

## 注意（焼く前に必ず確認）
- **対象機種・対応Androidバージョン・パッチレベルの照合はPCではできない。** `info` で表示される `anykernel.sh` の `device.name` / `supported.versions` を目視で確認すること。KernelSUのGKI用zipはカーネルバージョン（例: 5.10 / 5.15 / 6.1）が機種のカーネルと一致していないと起動しない
- ブートローダーがアンロックされていない機種では焼けない／起動しない
- AVB (vbmeta) の検証を無効化していない構成では、パッチ済みbootは検証で弾かれる場合がある
- `vendor_boot.img` は対象外（v3/v4のramdisk実体はそちらにあるが、カーネル差し替え自体はboot.img側で完結する）。zip内に `dtbo.img` がある場合は別パーティションなので別途焼く必要がある
- 未対応: MTKヘッダ付きイメージ、ChromeOS署名付きイメージ、ELF形式
- **元のboot.imgのバックアップは必須。** 復旧路（fastboot / Odin等）を確認してから焼くこと

## テスト
```
python test_patcher.py
```
合成した v0〜v4 のboot.img + AnyKernel3 zip で、差し替え・ramdisk保持・オーバーレイ・dtb反映・LZ4ラウンドトリップを検証する。

## ライセンス
MIT License ( [LICENSE](LICENSE) 参照)。

サードパーティライブラリのライセンスは [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) にまとめている（いずれも BSD / MIT 系で、MIT と両立しないものは含まれていない）。

## 免責・商標について
本ツールは非公式の個人制作ツールであり、KernelSU / AnyKernel3 / Magisk の各プロジェクトとは関係がない。それらの名称は対象フォーマットを指すためにのみ使用している。本ツールはそれらのプロジェクトのコードを含まない（フォーマット情報のみを自前実装で処理）。パッチ済みイメージの使用は自己責任で。
