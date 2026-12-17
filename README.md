# GTD (Getting Things Done) タスク管理ツール

[![Release](https://github.com/masapico/gtd/actions/workflows/release.yml/badge.svg)](https://github.com/masapico/gtd/actions/workflows/release.yml)
[![Latest Release](https://img.shields.io/github/v/release/masapico/gtd)](https://github.com/masapico/gtd/releases/latest)

シングルバイナリ・**完全な個人向け**GTDタスク・情報管理ツールです。

Goで描かれたGTDサーバーが、WebUIを提供します。

![メイン画面 (3ペインUI)](docs/images/views_inbox.png)

---

## 主な機能

- **3ペインUIによる快適なGTDワークフロー**
  - **Quick Capture (Smart Add)**: 画面上部から即座にインボックスへ投入。`#コンテキスト`、`^期日`、`~開始日`、`@相手`（Waiting For として登録）、`+プロジェクト名`（進行中プロジェクトに前方一致すればその Next として登録）のスマート入力に対応（例: `資料作成 #PC ^金 ~明日`、`見積もり回答 @経理部`、`会議室を押さえる +勉強会`。日付は `today` / `tomorrow` / 曜日 / `10/31` / `+3d` などが使える）。登録後は解釈結果が通知され、「開く」で詳細を開ける。入力欄は空になってフォーカスが残るので続けて書き出せる。`@` と `+` は Quick Capture だけで解釈する（詳細ペインのタイトル編集では文字のまま。相手とプロジェクトは専用の欄で設定する）。
  - **ステータス管理**: Inbox（未整理）、Next Actions（次にやる行動）、Waiting（連絡待ち）、Someday（いつかやる）、Reference（資料・メモ）、Done（完了）。
  - **予定・期限ビュー (Scheduled)**: 期限超過、今日、明日、今後7日間、開始待ちタスクを自動グルーピング（未来の開始日タスクはNext Actionsから自動除外）。
  - **詳細インスペクタ（右ペイン）**: 本文メモ、期限・開始日、プロジェクト、コンテキストの編集および自動保存（ヘッダーに「保存済み」を表示）。日付は「今日 / 明日 / 来週月曜」のチップでも入力できる。
  - **ダークモード**: OS の設定に追従する。ヘッダーのボタンで「システム / ライト / ダーク」を切り替えられる（ブラウザに記憶）。
  - **完了の記録**: Done ビューは完了日ごと（今日 / 昨日 / 今週 / 先週 / 月別）に区切って直近 100 件を表示し、「さらに表示」で過去分も見られる。チェックを外すと、完了にする前のステータス（Waiting など）に戻る。
  - **元に戻す**: 完了・ステータス変更・削除の直後に表示される Snackbar の「元に戻す」で取り消せる（削除は 5 秒間保留してから確定）。
  - **プロジェクト内の並び替え**: カード左端のハンドルをドラッグして、同じセクション（Next Actions、Waiting、順次プロジェクトのステップ列など）の中で順序を入れ替えられる。
  - **キーボード操作**: `j` / `k` で選択、`Enter` で詳細、`x` で完了、`1`〜`5` でステータス移動、`Alt` + `↑` / `↓` でプロジェクト内の並び替え、`g` に続けて `i` / `n` / `s` / `w` などでビュー移動、`?` でショートカット一覧。
- **週次レビューウィザード**
  - Get Clear → Get Current → Get Creative の順に進めるレビュー画面。トリガーリストでの洗い出し、Inbox Zero、予定・Next Actions・Waiting For の見直し、Someday の見直しまでを 1 本の流れで行う。
  - **プロジェクト点検**: プロジェクトを 1 件ずつ、目指す結果・残っている行動・待っているもの・最近の完了まで見ながら点検し、その場で Next Action を追加できる（`n` で点検完了して次へ）。次の行動がない「停滞プロジェクト」から順に出る。
  - **Waiting の催促**: 「催促する」で「相手に〜を確認する」という Next Action を作る。
  - **実施記録**: 完了するとサマリー（完了数・Inbox の変化・点検したプロジェクト数など）を表示し、サイドバーに「前回: N日前」を出す。
  
  ![週次レビューウィザード](docs/images/views_review.png)

- **オムニサーチ & アプリケーションランチャー**
  - **オムニサーチ (`Ctrl + F`)**: タスク、プロジェクト、メモ、ランチャーを横断したリアルタイム検索。
  - **アプリランチャー (`Ctrl + L`)**: よく使うローカルアプリやURLを登録し、ブラウザ上からワンクリック起動。
  
  ![オムニサーチ](docs/images/omnisearch.png)

- **添付ファイル・画像ペースト**
  - **スクショ貼り付け (`Ctrl + V`)**: クリップボード内の画像をローカル（`data/images/`）に自動保存・プレビュー表示。
  - **ファイル・URL起動**: ローカルパス（`C:\...` や `\\server\...`）やWeb URLをOSの既定アプリで直接起動。
- **アラーム・作業タイマー**: ヘッダー部から利用できるカウントダウンタイマー。当日のアラームには用件（例: 定例会議）を付けられ、バッジと通知に表示されます。
- **軽量・高ポータビリティ**
  - Go標準の `embed` により全アセット（htmx、CSS、テンプレート）を単一バイナリに内包。
  - CGO不要（Pure Go SQLite: `modernc.org/sqlite`）かつCDN不使用で、完全オフライン環境でも動作。

---

## コマンド一覧

### 1. Webサーバーの起動（通常起動）
```bash
# ビルド済みバイナリの場合
./gtd

# Goソースコードから直接実行する場合
go run main.go
```
起動後、ブラウザで [http://localhost:8080](http://localhost:8080) にアクセスしてください。  
※ポート番号を変更する場合は環境変数 `PORT=xxxx ./gtd` を指定します。

### 2. バックアップコマンド
```bash
# ビルド済みバイナリの場合
./gtd backup

# Goソースコードから直接実行する場合
go run main.go backup
```
- **無停止オンラインバックアップ**: Webサーバーが起動中（WALモード）であっても、SQLiteの `VACUUM INTO` を用いてロックやデータ破損なしに安全にスナップショットを取得します。
- **ZIPアーカイブ作成**: データベース（`data/gtd.db`）と貼り付け画像フォルダ（`data/images/`）をひとまとめにし、`backup/YYYYMMDDHHMMSS_gtd.zip` として保存します。
- **実行結果の確認**: 処理時間、ZIPファイルサイズ、含まれる画像ファイル数が出力されます。

### 3. バージョン情報の確認
```bash
./gtd version
```

### 4. ヘルプ表示
```bash
./gtd help
```

---

## 配布用リリースパッケージの作成

各プラットフォーム（macOS, Windows, Linux）向けのシングルバイナリおよび配布用 `.zip` を一括生成します。

```bash
# 全プラットフォーム向けパッケージを一括作成
./release -version v1.0.0

# または go run から直接実行
go run ./cmd/release -version v1.0.0
```

### 生成されるファイル (`dist/`)
- `dist/gtd_<version>_darwin_arm64.zip` (macOS Apple Silicon)
- `dist/gtd_<version>_darwin_amd64.zip` (macOS Intel)
- `dist/gtd_<version>_windows_amd64.zip` (Windows 64-bit)
- `dist/gtd_<version>_windows_arm64.zip` (Windows ARM64)
- `dist/gtd_<version>_linux_amd64.zip` (Linux 64-bit)
- `dist/gtd_<version>_linux_arm64.zip` (Linux ARM64)
- `dist/checksums.txt` (SHA256 チェックサム一覧)

各 ZIP アーカイブには、実行可能バイナリ（Unix系は実行権限保持）と `README.md` が同梱されます。
特定OSやアーキテクチャのみビルドしたい場合は `-os` / `-arch` オプションが利用可能です：
```bash
./release -version v1.0.0 -os windows -arch amd64
```

### GitHub Actions による自動リリース
`v1.0.0` のようなタグを push すると、[release ワークフロー](.github/workflows/release.yml) がテスト → 全プラットフォーム向けビルドを行い、zip と `checksums.txt` を添付した GitHub Release を自動作成します（`v1.1.0-rc1` のようにハイフンを含むタグはプレリリース扱い）。
```bash
git tag v1.0.0
git push origin v1.0.0
```
