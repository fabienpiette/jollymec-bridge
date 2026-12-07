package store

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestLifespanInPlaceAndRemoved(t *testing.T) {
	inst := time.Date(2024, 10, 2, 0, 0, 0, 0, time.UTC)
	rem := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	h := 1440.0
	in := Installation{InstalledAt: inst, RemovedAt: &rem, InstalledHours: 100, RemovedHours: &h}
	l := in.Lifespan(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), 9999)
	if l.Hours != 1340 || l.InPlace || math.Abs(l.Days-773) > 1 {
		t.Fatalf("removed lifespan = %+v", l)
	}
	open := Installation{InstalledAt: inst, InstalledHours: 100}
	l = open.Lifespan(inst.Add(48*time.Hour), 160)
	if !l.InPlace || l.Hours != 60 || l.Days != 2 {
		t.Fatalf("open lifespan = %+v", l)
	}
}

func TestPartsArchivedHidden(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.AddPart(ctx, Part{}); err == nil {
		t.Fatal("empty name accepted")
	}
	b, _ := s.AddPart(ctx, Part{Name: "Burn pot"})
	a, _ := s.AddPart(ctx, Part{Name: "Auger", Reference: "R1"})
	price := int64(1990)
	p, err := s.Part(ctx, a)
	if err != nil || p.Reference != "R1" || p.UsualPriceCents != nil {
		t.Fatalf("part = %+v, %v", p, err)
	}
	p.UsualPriceCents = &price
	p.Archived = true
	if err := s.UpdatePart(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Parts(ctx, false)
	if len(got) != 1 || got[0].ID != b {
		t.Fatalf("visible = %+v", got)
	}
	got, _ = s.Parts(ctx, true)
	if len(got) != 2 || got[0].Name != "Auger" || *got[0].UsualPriceCents != 1990 {
		t.Fatalf("all = %+v", got)
	}
	if _, err := s.Part(ctx, 999); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallReplacesCurrent(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Igniter"})
	t1 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: t1, InstalledHours: 10}, false, "")
	if err != nil {
		t.Fatal(err)
	}
	eid, _ := s.AddEntry(ctx, Entry{At: t2, Type: TypeRepair, Title: "Igniter swap"})
	second, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: t2, InstalledHours: 500, InstallEntryID: &eid}, true, "worn")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := s.Installations(ctx, pid)
	if len(list) != 2 || list[0].ID != second || list[1].ID != first {
		t.Fatalf("list = %+v", list)
	}
	old := list[1]
	if old.RemovedAt == nil || !old.RemovedAt.Equal(t2) || *old.RemovedHours != 500 ||
		old.RemovalReason != "worn" || old.RemovalEntryID == nil || *old.RemovalEntryID != eid {
		t.Fatalf("old = %+v", old)
	}
	cur, err := s.CurrentInstallation(ctx, pid)
	if err != nil || cur == nil || cur.ID != second {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	forEntry, _ := s.InstallationsForEntry(ctx, eid)
	if len(forEntry) != 2 {
		t.Fatalf("forEntry = %d", len(forEntry))
	}
	pid2, _ := s.AddPart(ctx, Part{Name: "Other"})
	if c, err := s.CurrentInstallation(ctx, pid2); err != nil || c != nil {
		t.Fatalf("current of none = %+v, %v", c, err)
	}
}

func TestInstallMarksLinkedTaskDone(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Gasket"})
	days := 30
	linked, _ := s.AddTask(ctx, Task{Name: "Check gasket", EveryDays: &days, PartID: &pid, WarnRatio: 0.1, Enabled: true})
	other, _ := s.AddTask(ctx, Task{Name: "Other", EveryDays: &days, WarnRatio: 0.1, Enabled: true})
	at := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	eid, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeRepair, Title: "Gasket"})
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: at, InstalledHours: 77, InstallEntryID: &eid}, false, ""); err != nil {
		t.Fatal(err)
	}
	tk, _ := s.Task(ctx, linked)
	if tk.LastDoneAt == nil || !tk.LastDoneAt.Equal(at) || *tk.LastDoneHours != 77 {
		t.Fatalf("linked = %+v", tk)
	}
	hist, _ := s.TaskHistory(ctx, linked)
	if len(hist) != 1 || hist[0].ID != eid {
		t.Fatalf("history = %+v", hist)
	}
	if tk, _ := s.Task(ctx, other); tk.LastDoneAt != nil {
		t.Fatalf("unlinked task touched: %+v", tk)
	}
}

func TestInstallBackdatedKeepsLastDone(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Gasket"})
	days := 30
	tid, _ := s.AddTask(ctx, Task{Name: "Check", EveryDays: &days, PartID: &pid, WarnRatio: 0.1, Enabled: true})
	now := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -30)
	e1, _ := s.AddEntry(ctx, Entry{At: now, Type: TypeRepair, Title: "new"})
	e2, _ := s.AddEntry(ctx, Entry{At: old, Type: TypeRepair, Title: "old"})
	s.Install(ctx, Installation{PartID: pid, InstalledAt: now, InstalledHours: 90, InstallEntryID: &e1}, false, "")
	s.Install(ctx, Installation{PartID: pid, InstalledAt: old, InstalledHours: 40, InstallEntryID: &e2}, false, "")
	tk, _ := s.Task(ctx, tid)
	if !tk.LastDoneAt.Equal(now) || *tk.LastDoneHours != 90 {
		t.Fatalf("task rewound: %+v", tk)
	}
	if hist, _ := s.TaskHistory(ctx, tid); len(hist) != 2 {
		t.Fatalf("history = %d", len(hist))
	}
}
