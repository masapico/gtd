# DESIGN.md \- 職場用パーソナルGTDツール 設計書

## 1\. コンセプトと設計思想

GTD（Getting Things Done）の本来の目的である\*\*「頭の中を空にして、次にやるべき具体的な行動（Next Action）を迷わず選ぶこと」\*\*に特化した個人用ツール。

### コア原則

1. **すべてを「Item」として統合する**: 「Inbox（未整理）」「タスク（Next Action）」「メモ（Reference）」を別テーブルに分けず、単一の `items` テーブルの `status` カラムで管理する。これにより、「最初はメモだったものがタスクになり、やがて資料として保管される」という状態変化をシームレスに扱える。  
2. **加工はOSに任せ、ツールは「貼るだけ」にする**: 以前のClip機能の反省を活かし、ツール内での画像書き込みやCSVグラフ化は行わない。WindowsのSnipping Tool等で加工したスクショを `Ctrl + V` で即座に貼り付けられる軽快さに特化する。  
3. **週次レビューをシステム化する**: GTDが形骸化しないよう、「止まっているプロジェクト（Next Actionが0件のプロジェクト）」を自動抽出する3ステップのレビュー画面を組み込む。
4. Materialデザインに準拠すること
5. UIに絵文字は使わない（SVGアイコン等を利用する）

---

## 2\. データベース設計 (SQLite)

-- 1. プロジェクト（複数の行動を要するゴール）
CREATE TABLE projects (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    description TEXT,
    status TEXT NOT NULL DEFAULT 'active', -- 'active', 'someday', 'done'
    type TEXT NOT NULL DEFAULT 'parallel', -- 'parallel'(並列実行), 'sequential'(順次実行)
    last_reviewed_at DATETIME,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 2. アイテム（Inbox / タスク / メモ の統合モデル）
CREATE TABLE items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER REFERENCES projects(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    body TEXT, -- 詳細メモ（プレーンテキスト / 簡易Markdown）
    status TEXT NOT NULL DEFAULT 'inbox', 
    -- status: 'inbox'(未整理), 'next'(次にやる), 'waiting'(待ち), 'someday'(いつか), 'reference'(資料・メモ), 'done'(完了)
    sort_order INTEGER NOT NULL DEFAULT 0, -- プロジェクト内の手動順序
    start_date DATE, -- 開始日（Tickler / Defer Date）
    due_date DATE, -- 厳密な締切があるもののみ設定
    recurrence TEXT NOT NULL DEFAULT 'none',
    last_reviewed_at DATETIME,
    completed_at DATETIME, -- done になった日時（done 以外では NULL）。Done ビューの区切りと並び順に使う
    prev_status TEXT, -- done になる直前のステータス。チェックを外したとき（status=undone）の戻し先
    waiting_on TEXT, -- Waiting For の相手（Smart Add の @相手 または詳細ペインで入力）。waiting 以外へ移しても残す
    waiting_since DATETIME, -- waiting になった日時。経過日数の表示と 7 日超の強調に使う。waiting / done 以外へ移すと NULL（done は元に戻せるよう保持）
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 3. アイテム状態導出ビュー（順次実行ブロック判定・実行可能判定の単一の情報源）
CREATE VIEW item_state AS
SELECT 
    i.id AS id,
    CASE WHEN p.type = 'sequential'
          AND i.status IN ('next', 'waiting')
          AND EXISTS (
            SELECT 1 FROM items j 
            WHERE j.project_id = i.project_id 
              AND j.status IN ('next', 'waiting') 
              AND (j.sort_order < i.sort_order OR (j.sort_order = i.sort_order AND j.id < i.id))
          ) THEN 1 ELSE 0 END AS is_blocked,
    CASE WHEN i.status = 'next'
          AND (i.start_date IS NULL OR i.start_date = '' OR i.start_date <= date('now', 'localtime'))
          AND NOT (
            p.type = 'sequential'
            AND EXISTS (
                SELECT 1 FROM items j 
                WHERE j.project_id = i.project_id 
                  AND j.status IN ('next', 'waiting') 
                  AND (j.sort_order < i.sort_order OR (j.sort_order = i.sort_order AND j.id < i.id))
            )
          ) THEN 1 ELSE 0 END AS is_available
FROM items i
LEFT JOIN projects p ON p.id = i.project_id;

\-- 3\. コンテキスト（場所・状況・相手のタグ）

CREATE TABLE contexts (

    id INTEGER PRIMARY KEY AUTOINCREMENT,

    name TEXT NOT NULL UNIQUE \-- 例: '@PC', '@会議', '@Aさん', '@5分'

);

\-- 4\. アイテムとコンテキストの中間テーブル

CREATE TABLE item\_contexts (

    item\_id INTEGER REFERENCES items(id) ON DELETE CASCADE,

    context\_id INTEGER REFERENCES contexts(id) ON DELETE CASCADE,

    PRIMARY KEY (item\_id, context\_id)

);

\-- 5\. 添付・関連リンク（URL / ローカルパス / スクショ画像の統合管理）

CREATE TABLE attachments (

    id INTEGER PRIMARY KEY AUTOINCREMENT,

    item\_id INTEGER REFERENCES items(id) ON DELETE CASCADE,

    label TEXT,          \-- 表示名（例: '仕様書Excel', 'エラー画面スクショ'）

    target TEXT NOT NULL, \-- URL文字列、ファイルパス(C:\\..., \\\\server\\...)、または保存画像ファイル名

    type TEXT NOT NULL,   \-- 'url', 'path', 'image'

    created\_at DATETIME DEFAULT CURRENT\_TIMESTAMP

);

---

## 3\. 画面レイアウト（1画面完結・3ペイン構成）

画面遷移（フルリロード）を行わず、htmxによる部分書き換えで動作する構成。

### 3.1 上部バー：Quick Capture（即時投入）

- 画面上部に常時フォーカス可能な1行テキスト入力欄を配置（ショートカットキー `Alt + N` や `/` 等でいつでもフォーカス可能にするとなお良い）。  
- 入力して `Enter` を押すと `hx-post="/items"` が実行され、`status = 'inbox'` として即座に登録される。

### 3.2 左ペイン：ナビゲーション＆フィルタ

- **Inbox**（未処理件数バッジ付き）  
- **Next Actions**（今やるべき行動一覧。中央ペイン上部で `#PC` などのContextタグによる絞り込みが可能）  
- **Scheduled**（期限・開始日のある行動を時系列でグルーピング）  
- **Waiting For**（他人の返信・外部要因待ち一覧）  
- **Someday**（保留リスト）  
- **Reference**（行動を伴わない資料・メモ一覧）  
- **Weekly Review**（週次レビュー開始）  
- **Done**（完了ログ。主要ビューと区切って最下部に配置）  
- **Contexts / Projects**（見出しの「+」でインライン追加フォームを展開）  
- ビュー名は英語の GTD 用語で統一する。中央ペインに表示中のビューは `.active` / `aria-current` でハイライトする。

### 3.3 中央ペイン：メインリスト（またはレビュー画面）

- 左ペインで選択したビューのアイテム一覧を表示。  
- 各行にはチェックボックス（クリックで `hx-patch="/items/{id}/status"` により `done` へ変更しフェードアウト）、タイトル、所属Projectバッジ、Contextタグ、添付アイコンを表示。ステータスバッジは表示中のビューと異なる場合のみ表示する。  
- ステータス変更のレスポンスは `HX-Trigger` に `itemStatusChanged`（`id` / `prev` / `status` / `title` / `recurring`）を含め、クライアントが「元に戻す」付き Snackbar を出す（繰り返しタスクの完了は次回分が生成されるため Undo 対象外）。  
- 削除は確認ダイアログを出さず、5 秒間クライアント側で保留して Snackbar の「元に戻す」で取り消せるようにする。  
- キーボード: `j` / `k` 選択、`Enter` / `o` 詳細、`x` 完了、`1`〜`5` ステータス移動、`g` + キーでビュー移動、`?` ヘルプ（入力欄にフォーカスがある間は無効）。`x` / `1`〜`5` で選択中のカードが一覧から消えた場合は隣のカードへ選択を移す。  
- URL: 中央ペインを差し替える遷移ではサーバーが `HX-Push-Url` で `/?view=…` 形式の URL を返す（一覧の自動再描画では返さない）。`GET /` は同じクエリから画面全体を復元する。「戻る / 進む」はページ再読み込みで復元する（htmx の `history: "reload"`）。ビューへのリンクは `href` 付きの `<a>` にする。  
- 行をクリックすると `hx-get="/items/{id}/detail"` が走り、右ペインに詳細が表示される。

### 3.4 右ペイン：インスペクタ（詳細編集・GTD仕分け・Clip貼り付け）

- **ステータス切り替え**: `Inbox` / `Next` / `Waiting` / `Someday` / `Reference` の Segmented Button と、独立した主要ボタン「完了にする」（完了済みなら「未完了に戻す」）。  
- **日付**: 未設定時は「未設定」と表示し、設定時はクリアボタンを表示。繰り返し設定は折りたたみ（設定済みなら展開）。  
- **Project選択プルダウン** ＆ **Contextタグ選択**: `hx-put` \+ `hx-trigger="change"` で変更時に自動保存。  
- **詳細メモ (`body`)**: テキストエリア（フォーカスアウト時や一定時間入力停止時に自動保存）。  
- **Attachments（関連ファイル・URL・スクショ）**:  
  - URLや社内ファイルパス（`\\server\...`）の追加フォーム。  
  - `type = 'path'` の項目には **「開く」ボタン**（`hx-post="/attachments/{id}/open"` でGoサーバー側がエクスプローラーや関連付けアプリを起動）と **「パスをコピー」ボタン** を配置。  
  - **スクリーンショット貼り付け**: 詳細ペイン表示中に `Ctrl + V` を押すと、クリップボード内の画像データを検知して `POST /items/{id}/paste-image` へ自動送信。`./data/images/` に保存し、サムネイル一覧に即座に追加する。

---

## 4\. 週次レビュー機能（3ステップ・ウィザード）

GTDの要である週次レビューを迷わず完了させるための専用フロー。

### Step 1: Get Clear（Inboxを空にする）

- **抽出条件**: `SELECT * FROM items WHERE status = 'inbox' ORDER BY created_at ASC`  
- **アクション**: 1件ずつ（またはリストで）表示し、その場で `Next Action` / `Waiting` / `Someday` / `Reference` / `Done` / `Delete` のいずれかに振り分ける。残り0件になったらStep 2へ進む。

### Step 2: Get Current（止まっているプロジェクトの点検）

- **抽出条件**: `status = 'active'` の全プロジェクトを取得し、特に\*\*「紐づく `status = 'next'` のアイテムが0件のプロジェクト」\*\*を最上部に警告表示する。  
    
  SELECT p.\*, COUNT(i.id) AS next\_action\_count  
    
  FROM projects p  
    
  LEFT JOIN items i ON p.id \= i.project\_id AND i.status \= 'next'  
    
  WHERE p.status \= 'active'  
    
  GROUP BY p.id  
    
  ORDER BY next\_action\_count ASC, p.id ASC;  
    
- **アクション**: `next_action_count = 0` のプロジェクトに対し、その場で「次にやる具体的な行動（Item）」を1つ追加するか、プロジェクト自体を `done` / `someday` に変更する。確認したプロジェクトは `last_reviewed_at` を現在日時に更新する。

### Step 3: Get Creative（Waiting / Somedayの棚卸し）

- **抽出条件**: `status IN ('waiting', 'someday')` のうち、`last_reviewed_at`（未設定なら `updated_at`）が7日以上前のアイテム。  
- **アクション**:  
  - 「今週やる」→ `status = 'next'` に変更  
  - 「引き続き待つ/保留」→ `last_reviewed_at = CURRENT_TIMESTAMP` に更新してリストから消す  
  - 「もう不要」→ 削除または `done`

---

## 5\. 主要機能の実装仕様メモ

### 5.1 Launcher: ローカルパス起動（Windows/Mac）

ブラウザのセキュリティ制約（`file://` リンクのブロック）を回避するため、ローカルで稼働するGoサーバーがOSコマンドを実行してファイルやフォルダを開く。

- エンドポイント: `POST /attachments/{id}/open`  
- Go側の処理イメージ:  
    
  // 例: Windows環境でパスを既定のアプリまたはエクスプローラーで開く  
    
  cmd := exec.Command("cmd", "/c", "start", "", targetPath)  
    
  err := cmd.Start()

### 5.2 Ctrl \+ V によるスクショ即時保存（軽量Clip機能）

フロントエンドのビルドを行わず、`static/app.js` に20行程度のイベントリスナーを記述する。

document.addEventListener('paste', async (e) \=\> {

  const detailPane \= document.getElementById('item-detail-pane');

  if (\!detailPane \|\| \!detailPane.dataset.itemId) return;

  const items \= e.clipboardData?.items;

  if (\!items) return;

  for (const item of items) {

    if (item.type.indexOf('image') \!== \-1) {

      const file \= item.getAsFile();

      const formData \= new FormData();

      formData.append('image', file);

      const itemId \= detailPane.dataset.itemId;

      await fetch(\`/items/\${itemId}/paste-image\`, {

        method: 'POST',

        body: formData

      });

      // htmxで添付一覧部分をリロード発火

      htmx.trigger('\#attachments-list', 'reload-attachments');

    }

  }

});