package db_test

import (
	"testing"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
)

func TestWaitingSinceTransitions(t *testing.T) {
	database := openReorderTestDB(t)

	// 作成時に waiting なら開始日時と相手が記録される
	id, err := db.CreateItem(database, &model.Item{Title: "見積もり回答", Status: "waiting", WaitingOn: "経理部"})
	if err != nil {
		t.Fatalf("CreateItem failed: %v", err)
	}
	it, _ := db.GetItemByID(database, id)
	if it.WaitingSince == nil || it.WaitingOn != "経理部" {
		t.Fatalf("waiting info not recorded on create: since=%v on=%q", it.WaitingSince, it.WaitingOn)
	}

	// 開始日時を過去にずらしておき、保持されるかを見分けられるようにする
	past := time.Now().Add(-10 * 24 * time.Hour).UTC().Format("2006-01-02 15:04:05")
	if _, err := database.Exec("UPDATE items SET waiting_since = ? WHERE id = ?", past, id); err != nil {
		t.Fatal(err)
	}
	original, _ := db.GetItemByID(database, id)

	// waiting のまま詳細を保存しても開始日時は変わらない（相手欄なしなら相手も変わらない）
	original.Body = "メモ"
	if err := db.UpdateItem(database, original); err != nil {
		t.Fatalf("UpdateItem failed: %v", err)
	}
	it, _ = db.GetItemByID(database, id)
	if it.WaitingSince == nil || !it.WaitingSince.Equal(*original.WaitingSince) || it.WaitingOn != "経理部" {
		t.Fatalf("waiting info changed by UpdateItem: since=%v on=%q", it.WaitingSince, it.WaitingOn)
	}

	// done にして元に戻すと、元の開始日時のまま waiting に戻る
	if _, err := db.UpdateItemStatus(database, id, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateItemStatus(database, id, db.StatusUndone); err != nil {
		t.Fatal(err)
	}
	it, _ = db.GetItemByID(database, id)
	if it.Status != "waiting" || it.WaitingSince == nil || !it.WaitingSince.Equal(*original.WaitingSince) {
		t.Fatalf("after done→undone: status=%q since=%v, want original %v", it.Status, it.WaitingSince, original.WaitingSince)
	}
	if d := it.WaitingDays(); d < 9 || d > 11 {
		t.Fatalf("WaitingDays = %d, want about 10", d)
	}

	// waiting 以外へ移すと開始日時は消え、相手は残る（再び waiting にしたとき使える）
	if _, err := db.UpdateItemStatus(database, id, "next"); err != nil {
		t.Fatal(err)
	}
	it, _ = db.GetItemByID(database, id)
	if it.WaitingSince != nil || it.WaitingOn != "経理部" {
		t.Fatalf("after next: since=%v on=%q", it.WaitingSince, it.WaitingOn)
	}

	// 再び waiting にすると今の日時から数え直す
	if _, err := db.UpdateItemStatus(database, id, "waiting"); err != nil {
		t.Fatal(err)
	}
	it, _ = db.GetItemByID(database, id)
	if it.WaitingSince == nil || it.WaitingDays() != 0 {
		t.Fatalf("after waiting again: since=%v days=%d", it.WaitingSince, it.WaitingDays())
	}

	// 相手欄つきの保存で相手を書き換えられる
	it.WaitingOn = "  部長 "
	it.WaitingOnSet = true
	if err := db.UpdateItem(database, it); err != nil {
		t.Fatal(err)
	}
	it, _ = db.GetItemByID(database, id)
	if it.WaitingOn != "部長" {
		t.Fatalf("WaitingOn = %q, want 部長", it.WaitingOn)
	}

	people, err := db.GetWaitingPeople(database, 10)
	if err != nil || len(people) != 1 || people[0] != "部長" {
		t.Fatalf("GetWaitingPeople = %v, %v", people, err)
	}
}

func TestWaitingViewSortsOldestFirst(t *testing.T) {
	database := openReorderTestDB(t)

	newer, _ := db.CreateItem(database, &model.Item{Title: "新しい", Status: "waiting"})
	older, _ := db.CreateItem(database, &model.Item{Title: "古い", Status: "waiting"})
	if _, err := database.Exec("UPDATE items SET waiting_since = datetime('now', '-5 days') WHERE id = ?", older); err != nil {
		t.Fatal(err)
	}

	items, err := db.GetItems(database, model.ItemFilter{View: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != older || items[1].ID != newer {
		t.Fatalf("waiting order = %+v, want older first", items)
	}
}

func TestConvertItemToProject(t *testing.T) {
	database := openReorderTestDB(t)
	ctx, _ := db.FindOrCreateContext(database, "#PC")

	// 本文のあるアイテム: 資料としてプロジェクトに残り、コンテキストは最初の Next Action に引き継ぐ
	id, _ := db.CreateItem(database, &model.Item{Title: "社内勉強会を開く", Body: "候補日: 1/20", Status: "inbox", Contexts: []model.Context{*ctx}})
	pid, firstID, kept, err := db.ConvertItemToProject(database, id, "  会議室を押さえる ")
	if err != nil {
		t.Fatalf("ConvertItemToProject failed: %v", err)
	}
	if !kept || firstID == 0 {
		t.Fatalf("kept=%v firstID=%d", kept, firstID)
	}
	p, _ := db.GetProjectByID(database, pid)
	if p.Name != "社内勉強会を開く" || p.Description != "候補日: 1/20" || p.Status != "active" {
		t.Fatalf("project = %+v", p)
	}
	first, _ := db.GetItemByID(database, firstID)
	if first.Title != "会議室を押さえる" || first.Status != "next" || first.ProjectID == nil || *first.ProjectID != pid || !first.HasContext(ctx.ID) {
		t.Fatalf("first action = %+v", first)
	}
	orig, _ := db.GetItemByID(database, id)
	if orig.Status != "reference" || orig.ProjectID == nil || *orig.ProjectID != pid {
		t.Fatalf("original item = %+v", orig)
	}

	// 本文も添付もないアイテム・最初の行動なし: 元のアイテムは消え、空のプロジェクトだけができる
	id2, _ := db.CreateItem(database, &model.Item{Title: "引っ越し", Status: "next"})
	pid2, firstID2, kept2, err := db.ConvertItemToProject(database, id2, "")
	if err != nil || kept2 || firstID2 != 0 || pid2 == 0 {
		t.Fatalf("pid=%d first=%d kept=%v err=%v", pid2, firstID2, kept2, err)
	}
	if _, err := db.GetItemByID(database, id2); err == nil {
		t.Fatalf("empty original item should be deleted")
	}

	// 存在しないアイテムはエラーで、プロジェクトも作らない
	before, _ := db.GetProjects(database, "")
	if _, _, _, err := db.ConvertItemToProject(database, 9999, "x"); err == nil {
		t.Fatalf("expected error for missing item")
	}
	after, _ := db.GetProjects(database, "")
	if len(after) != len(before) {
		t.Fatalf("project created for missing item")
	}
}
