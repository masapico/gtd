package db_test

import (
	"path/filepath"
	"testing"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
)

func TestGetOrStartReviewResumesAndExpires(t *testing.T) {
	database := openReorderTestDB(t)

	if _, err := db.CreateItem(database, &model.Item{Title: "未整理", Status: "inbox"}); err != nil {
		t.Fatal(err)
	}
	r1, err := db.GetOrStartReview(database)
	if err != nil {
		t.Fatal(err)
	}
	if r1.InboxAtStart != 1 {
		t.Errorf("inbox_at_start = %d, want 1", r1.InboxAtStart)
	}
	r2, _ := db.GetOrStartReview(database)
	if r2.ID != r1.ID {
		t.Fatalf("open review should be resumed: %d != %d", r2.ID, r1.ID)
	}

	// 48 時間を過ぎた未完了のレビューは再開しない
	if _, err := database.Exec(`UPDATE reviews SET started_at = datetime('now', '-3 days') WHERE id = ?`, r1.ID); err != nil {
		t.Fatal(err)
	}
	r3, _ := db.GetOrStartReview(database)
	if r3.ID == r1.ID {
		t.Fatalf("stale open review should not be resumed")
	}

	// 完了直後は同じレビューを返し、時間がたてば新しく始める
	if err := db.CompleteReview(database, r3.ID); err != nil {
		t.Fatal(err)
	}
	r4, _ := db.GetOrStartReview(database)
	if r4.ID != r3.ID || !r4.IsCompleted() {
		t.Fatalf("just-completed review should still be current: %+v", r4)
	}
	if _, err := database.Exec(`UPDATE reviews SET completed_at = datetime('now', '-1 days') WHERE id = ?`, r3.ID); err != nil {
		t.Fatal(err)
	}
	r5, _ := db.GetOrStartReview(database)
	if r5.ID == r3.ID || r5.IsCompleted() {
		t.Fatalf("a new review should start a day after completion: %+v", r5)
	}

	last, _ := db.GetLastCompletedReview(database)
	if last == nil || last.ID != r3.ID {
		t.Fatalf("last completed review = %+v, want %d", last, r3.ID)
	}
}

func TestReviewStats(t *testing.T) {
	database := openReorderTestDB(t)

	// 前回のレビュー（2 日前に完了）
	prev, _ := db.StartReview(database)
	db.CompleteReview(database, prev.ID)
	database.Exec(`UPDATE reviews SET started_at = datetime('now', '-2 days', '-1 hours'), completed_at = datetime('now', '-2 days') WHERE id = ?`, prev.ID)

	// 前回より前に完了したもの（数えない）と、前回以降に完了したもの（数える）
	oldID, _ := db.CreateItem(database, &model.Item{Title: "古い完了", Status: "next"})
	db.UpdateItemStatus(database, oldID, "done")
	database.Exec(`UPDATE items SET completed_at = datetime('now', '-5 days'), created_at = datetime('now', '-6 days') WHERE id = ?`, oldID)
	newID, _ := db.CreateItem(database, &model.Item{Title: "最近の完了", Status: "next"})
	db.UpdateItemStatus(database, newID, "done")
	database.Exec(`UPDATE items SET created_at = datetime('now', '-1 days') WHERE id = ?`, newID)
	inboxID, _ := db.CreateItem(database, &model.Item{Title: "未整理", Status: "inbox"})
	database.Exec(`UPDATE items SET created_at = datetime('now', '-1 days') WHERE id = ?`, inboxID)

	pReviewed, _ := db.CreateProject(database, &model.Project{Name: "A", Status: "active"})
	db.CreateProject(database, &model.Project{Name: "B", Status: "active"})

	cur, _ := db.StartReview(database)
	database.Exec(`UPDATE reviews SET started_at = datetime('now', '-1 minutes') WHERE id = ?`, cur.ID)
	cur, _ = db.GetReviewByID(database, cur.ID)

	db.CreateItem(database, &model.Item{Title: "レビュー中に追加した行動", Status: "next", ProjectID: &pReviewed})
	db.CreateItem(database, &model.Item{Title: "レビュー中に捕捉", Status: "inbox"})
	db.MarkProjectReviewed(database, pReviewed)
	waitID, _ := db.CreateItem(database, &model.Item{Title: "待ち", Status: "waiting"})
	db.MarkItemReviewed(database, waitID)

	stats, err := db.GetReviewStats(database, cur)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.HasPrevious {
		t.Errorf("previous review should be detected")
	}
	if stats.Completed != 1 {
		t.Errorf("Completed = %d, want 1 (only since the previous review)", stats.Completed)
	}
	if stats.InboxAtStart != 1 || stats.InboxRemaining != 2 {
		t.Errorf("inbox = %d -> %d, want 1 -> 2", stats.InboxAtStart, stats.InboxRemaining)
	}
	if stats.ItemsAdded != 3 || stats.ActionsAdded != 1 {
		t.Errorf("added = %d (actions %d), want 3 (1)", stats.ItemsAdded, stats.ActionsAdded)
	}
	if stats.ProjectsTotal != 2 || stats.ProjectsReviewed != 1 || stats.ProjectsUnreviewed() != 1 {
		t.Errorf("projects = %d/%d", stats.ProjectsReviewed, stats.ProjectsTotal)
	}
	if stats.ItemsReviewed != 1 {
		t.Errorf("ItemsReviewed = %d, want 1", stats.ItemsReviewed)
	}
}

func TestTriggerPromptsSeededOnceAndEditable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "triggers.db")
	database, err := db.InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	prompts, _ := db.GetTriggerPrompts(database)
	if len(prompts) < 10 {
		t.Fatalf("default triggers should be seeded, got %d", len(prompts))
	}
	if prompts[0].Category != "仕事" {
		t.Errorf("first category = %q", prompts[0].Category)
	}

	// 全部消してから開き直しても、既定の項目は戻らない
	for _, p := range prompts {
		db.DeleteTriggerPrompt(database, p.ID)
	}
	database.Close()
	database, err = db.InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if prompts, _ := db.GetTriggerPrompts(database); len(prompts) != 0 {
		t.Fatalf("deleted defaults must not come back: %d", len(prompts))
	}

	a, _ := db.CreateTriggerPrompt(database, "仕事", "A")
	b, _ := db.CreateTriggerPrompt(database, "個人", "B")
	c, _ := db.CreateTriggerPrompt(database, "仕事", "C")
	// カテゴリの登場順でまとまる: 仕事(A, C) → 個人(B)
	assertOrder := func(want ...string) {
		t.Helper()
		got, _ := db.GetTriggerPrompts(database)
		if len(got) != len(want) {
			t.Fatalf("got %d prompts, want %d", len(got), len(want))
		}
		for i, p := range got {
			if p.Text != want[i] {
				t.Fatalf("order = %v, want %v", got, want)
			}
		}
	}
	assertOrder("A", "C", "B")

	db.MoveTriggerPrompt(database, c, "up")
	assertOrder("C", "A", "B")
	db.MoveTriggerPrompt(database, a, "down") // カテゴリの境界は越えない
	assertOrder("C", "A", "B")
	db.MoveTriggerPrompt(database, b, "up")
	assertOrder("C", "A", "B")

	if err := db.UpdateTriggerPrompt(database, a, "A2"); err != nil {
		t.Fatal(err)
	}
	assertOrder("C", "A2", "B")
	if _, err := db.CreateTriggerPrompt(database, "仕事", " "); err == nil {
		t.Errorf("empty text should be rejected")
	}
	if err := db.UpdateTriggerPrompt(database, a, ""); err == nil {
		t.Errorf("empty text should be rejected")
	}
}

func TestProjectReviewDetailGroups(t *testing.T) {
	database := openReorderTestDB(t)
	now := time.Now()

	pID, _ := db.CreateProject(database, &model.Project{Name: "順次", Status: "active", Type: "sequential"})
	future := now.AddDate(0, 0, 5).Format("2006-01-02")
	db.CreateItem(database, &model.Item{Title: "1 番目", Status: "next", ProjectID: &pID})
	db.CreateItem(database, &model.Item{Title: "2 番目", Status: "next", ProjectID: &pID})
	db.CreateItem(database, &model.Item{Title: "資料", Status: "reference", ProjectID: &pID})
	db.CreateItem(database, &model.Item{Title: "いつか", Status: "someday", ProjectID: &pID})
	for i := 0; i < 7; i++ {
		id, _ := db.CreateItem(database, &model.Item{Title: "完了", Status: "next", ProjectID: &pID})
		db.UpdateItemStatus(database, id, "done")
	}
	oldID, _ := db.CreateItem(database, &model.Item{Title: "昔の完了", Status: "next", ProjectID: &pID})
	db.UpdateItemStatus(database, oldID, "done")
	database.Exec(`UPDATE items SET completed_at = datetime('now', '-30 days') WHERE id = ?`, oldID)

	pPar, _ := db.CreateProject(database, &model.Project{Name: "並列", Status: "active"})
	db.CreateItem(database, &model.Item{Title: "開始待ち", Status: "next", ProjectID: &pPar, StartDate: &future})
	db.CreateItem(database, &model.Item{Title: "待ち", Status: "waiting", ProjectID: &pPar})

	d, err := db.GetProjectReviewDetail(database, pID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Available) != 1 || d.Available[0].Title != "1 番目" || d.Available[0].StepNo != 1 {
		t.Errorf("available = %+v", d.Available)
	}
	if len(d.Blocked) != 1 || d.Blocked[0].Title != "2 番目" || d.Blocked[0].StepNo != 2 {
		t.Errorf("blocked = %+v", d.Blocked)
	}
	if d.ReferenceCount != 1 || len(d.Someday) != 1 {
		t.Errorf("reference = %d, someday = %d", d.ReferenceCount, len(d.Someday))
	}
	if len(d.RecentDone) != model.ProjectReviewRecentLimit || d.RecentDoneMore != 2 {
		t.Errorf("recent done = %d (+%d), want %d (+2)", len(d.RecentDone), d.RecentDoneMore, model.ProjectReviewRecentLimit)
	}
	if d.OpenCount() != 3 {
		t.Errorf("OpenCount = %d, want 3", d.OpenCount())
	}

	d, _ = db.GetProjectReviewDetail(database, pPar, now)
	if len(d.Deferred) != 1 || len(d.Waiting) != 1 || len(d.Available) != 0 {
		t.Errorf("parallel project groups: deferred %d, waiting %d, available %d", len(d.Deferred), len(d.Waiting), len(d.Available))
	}
}

func TestReviewProjectQueueOrder(t *testing.T) {
	database := openReorderTestDB(t)

	a, _ := db.CreateProject(database, &model.Project{Name: "A 動いている", Status: "active"})
	db.CreateItem(database, &model.Item{Title: "x", Status: "next", ProjectID: &a})
	b, _ := db.CreateProject(database, &model.Project{Name: "B 待ち", Status: "active"})
	db.CreateItem(database, &model.Item{Title: "y", Status: "waiting", ProjectID: &b})
	db.CreateProject(database, &model.Project{Name: "C 停滞", Status: "active"})
	db.CreateProject(database, &model.Project{Name: "D 保留", Status: "someday"})

	queue, err := db.GetReviewProjectQueue(database)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range queue {
		names = append(names, p.Name)
	}
	want := []string{"C 停滞", "B 待ち", "A 動いている"}
	if len(names) != len(want) {
		t.Fatalf("queue = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("queue = %v, want %v", names, want)
		}
	}
}
