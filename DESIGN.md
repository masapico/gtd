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

\-- 6\. 週次レビューの実施記録（前回の実施日・完了サマリー・レビュー中の点検済み判定に使う）

CREATE TABLE reviews (

    id INTEGER PRIMARY KEY AUTOINCREMENT,

    started\_at DATETIME NOT NULL DEFAULT CURRENT\_TIMESTAMP,

    completed\_at DATETIME,               \-- 完了として記録した日時（未完了は NULL）

    inbox\_at\_start INTEGER NOT NULL DEFAULT 0 \-- 開始時点の Inbox 件数

);

\-- 7\. トリガーリスト（週次レビューの「洗い出し」で頭の中を空にするための問いかけ。編集可）

CREATE TABLE trigger\_prompts (

    id INTEGER PRIMARY KEY AUTOINCREMENT,

    category TEXT NOT NULL DEFAULT '',   \-- '仕事', '個人' など

    text TEXT NOT NULL,

    sort\_order INTEGER NOT NULL DEFAULT 0

);

\-- 既定の項目はテーブルを新しく作ったときだけ入れる（ユーザーが消した項目は戻さない）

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

### 3.5 見た目のルール（文字サイズ・配色）

- **文字サイズ**: 小さい文字は `style.css` の `:root` にある 4 段階のトークンに揃える。`--fs-2xs`（0.72rem、下限）/ `--fs-xs`（0.75rem）/ `--fs-sm`（0.8rem）/ `--fs-md`（0.875rem）。これより小さい値は使わない。
- **コントラスト**: バッジやタグの文字は、背景に対して 4.5:1 以上（WCAG AA）にする。補助テキストには `--md-sys-color-outline` ではなく `--md-sys-color-on-surface-variant` を使う（outline は罫線・あえて薄く見せる表示用）。
- **期限バッジ**: 期限切れ = 赤（`--gtd-red-700` × error-container）、今日 = 琥珀（`--gtd-orange-800` × `--gtd-amber-100`）、近日 = 黄（`--gtd-amber-800` × `--gtd-yellow-50`、枠線付き）。オムニサーチの期限バッジも同じ配色にする。
- **モーダル内のフォーム**: `.form-group` / `.form-label` のモーダル用スタイルは `.modal-dialog` の中に限定し、詳細ペインのスタイルを上書きしない。

---

## 4\. 週次レビュー機能（Get Clear → Get Current → Get Creative のウィザード）

GTDの要である週次レビューを、手順どおりに進めれば「システムが全部最新で信頼できる」状態になるよう導く専用フロー。3 つのフェーズを 8 つのステップに分け、中央ペインに 1 ステップずつ表示する。

### 共通仕様

- URL: `GET /review/step/{slug}`、画面 URL は `/?view=review&step={slug}`（プロジェクト点検は `&project={id}`、Someday の全件表示は `&all=1`）。旧 URL の `step=1/2/3` は `sweep` / `projects` / `someday` に読み替える。
- ステッパー: フェーズの見出しの下にステップのタブを並べ、Inbox 件数・期限切れ・Waiting 件数・停滞プロジェクト数をバッジで出す。各ステップの下部に「前へ / 次へ」。
- レビューの記録（`reviews`）: どのステップを開いても `GetOrStartReview` で表示中のレビューを取り、なければ始める。開始から 48 時間以内の未完了のものは再開し、完了から 6 時間以内のものはそのまま表示する（完了直後に見返しても新しいレビューが始まらない）。「レビュー中に点検済み」は `last_reviewed_at >= reviews.started_at` で判定する。
- 自動再描画: 各ステップの一覧部分（`#review-step-body`）は `itemChanged` / `projectChanged` で `?part=body` を取り直す。捕捉の入力欄や「目指す結果」の入力欄は、入力やフォーカスを失わないよう再描画の外に置く。
- サイドバー: 「Weekly Review」の下に「前回: N日前」（7 日超・未実施は強調）、レビュー中は「レビュー中」。

### Get Clear

1. **洗い出し（`sweep`）**: トリガーリスト（`trigger_prompts`）をカテゴリ別のチェックリストで表示し、上部の入力欄から Smart Add で Inbox に捕捉する。チェック状態はレビュー ID ごとに localStorage に保存する。横に「このレビューで捕捉」したもの（レビュー開始以降に作成したアイテム）を表示。「リストを編集」で追加・文言変更・削除・並び替え（カテゴリ内）ができる（`/review/triggers`）。
2. **Inbox（`inbox`）**: Inbox 処理モード（`process_item.html`）をレビューの中で描画する（`ProcessData.InReview`）。取り直しは `GET /views/process?review=1` でレビュー画面ごと返す。Inbox Zero になったら次のステップへ促す。

### Get Current

3. **予定（`calendar`）**: 期限切れ、今日から 14 日以内の期限・開始予定、この 1 週間に完了したものを表示し、やり残しや準備を捕捉する。
4. **Next Actions（`next`）**: 実行可能な Next Action をコンテキスト別に表示する。追加から 30 日を超えたものには「N日前から」を付けて見直しを促す。カードの操作・キーボード操作は通常の一覧と同じ。
5. **Waiting For（`waiting`）**: 待っている期間が長い順。「催促する」は `{相手}に「{タイトル}」を確認する` という Next Action を同じプロジェクト・コンテキストで作り、待っているアイテムは点検済みにする（`POST /review/items/{id}/follow-up`）。ほかに「受け取った（完了）」「引き続き待つ」。確認済みは下にまとめる。
6. **プロジェクト（`projects`）**: アクティブなプロジェクトを 1 件ずつ点検する。
   - 順番: 停滞（実行可能な Next も Waiting もない）→ 相手待ちのみ → その他（各区分は名前順）。指定がなければ最初の未点検のものを開く。上部に進捗バーと目次（点検済みに印）。
   - 中身: 目指す結果（`projects.description`、自動保存）、次にやること / 待っているもの / 後続のステップ（順次プロジェクト）/ 開始日待ち / いつか / 最近の完了（14 日以内・5 件まで）/ 資料の件数。
   - 追加欄: Smart Add の `#コンテキスト` `~開始日` `^期日` を解釈して Next Action を追加する（`@` と `+` は解釈しない）。
   - 操作: 「点検完了 → 次へ」（`n`。停滞中は 1 回目で追加欄へ促し、2 回目で点検済みにする）、Someday へ、プロジェクト完了（Undo 付き）。`[` / `]` で前後のプロジェクト、`a` で追加欄へ。

### Get Creative

7. **Someday（`someday`）**: 7 日以上見直していない Someday のアイテムとプロジェクト（「すべて表示」で全件）。アイテムは「今週やる / プロジェクト化 / 引き続き保留 / 削除」、プロジェクトは「再開する / 引き続き保留」。上部の入力欄で新しいアイデアを Someday に登録する。

### 完了

8. **サマリー（`summary`）**: 前回のレビュー以降（初回は 7 日以内）の完了数、Inbox の開始時と今の件数、レビュー中に追加したアイテム（うち Next Action）、点検したプロジェクト数、見直した Waiting / Someday の件数を表示する。残っている Inbox・未点検のプロジェクト・停滞プロジェクトがあればリンク付きで知らせる。「レビューを完了として記録する」で `reviews.completed_at` を記録し、完了後は「新しいレビューを始める」（`POST /review/restart`）を出す。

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