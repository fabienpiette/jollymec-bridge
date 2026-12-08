package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func i64(v int64) *int64 { return &v }

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }

// invoice2025 mirrors FAC/2025/08560: a vermiculite set and a screw.
func invoice2025() NewPurchase {
	return NewPurchase{
		At: date(2025, time.July, 3), Title: "La Centrale du Poêle FAC/2025/08560",
		Supplier: "La Centrale du Poêle", InvoiceNumber: "FAC/2025/08560", OrderRef: "000239886", Source: "import",
		ShippingCents: 870, TotalCents: 8160,
		Lines: []NewPurchaseLine{
			{NewPart: &Part{Name: "Set complet vermiculite", Reference: "G/SET/9", Manufacturer: "Jolly Mec", Supplier: "La Centrale du Poêle"}, Quantity: 1, UnitCents: 7200},
			{NewPart: &Part{Name: "Vis panneaux latéraux", Reference: "VITI/149"}, Quantity: 1, UnitCents: 90},
		},
	}
}

func partByRef(t *testing.T, s *Store, ref string) Part {
	t.Helper()
	ps, err := s.Parts(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Reference == ref {
			return p
		}
	}
	t.Fatalf("no part %s", ref)
	return Part{}
}

func stockOf(t *testing.T, s *Store, partID int64) int {
	t.Helper()
	n, err := s.Stock(context.Background(), partID)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreatePurchaseRecordsEntryLinesAndStock(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, err := s.CreatePurchase(ctx, invoice2025())
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Entry(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.Type != TypePurchase || e.CostCents == nil || *e.CostCents != 8160 || e.Source != "manual" {
		t.Fatalf("entry = %+v", e)
	}
	set := partByRef(t, s, "G/SET/9")
	if set.UsualPriceCents == nil || *set.UsualPriceCents != 7200 || set.Manufacturer != "Jolly Mec" {
		t.Fatalf("part = %+v", set)
	}
	if n := stockOf(t, s, set.ID); n != 1 {
		t.Fatalf("stock = %d", n)
	}
	p, ok, err := s.PurchaseForEntry(ctx, id)
	if err != nil || !ok || len(p.Lines) != 2 || p.InvoiceNumber != "FAC/2025/08560" || p.ShippingCents != 870 {
		t.Fatalf("purchase = %+v ok=%v err=%v", p, ok, err)
	}
	byPart, err := s.StockByPart(ctx)
	if err != nil || byPart[set.ID] != 1 || byPart[partByRef(t, s, "VITI/149").ID] != 1 {
		t.Fatalf("stock by part = %v, %v", byPart, err)
	}
}

func TestCreatePurchaseUsesExistingPartAndUpdatesUsualPrice(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, err := s.AddPart(ctx, Part{Name: "Joint", Reference: "J/1", UsualPriceCents: i64(500)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreatePurchase(ctx, NewPurchase{At: date(2026, 1, 2), Title: "x", Supplier: "Shop", Source: "manual", TotalCents: 650,
		Lines: []NewPurchaseLine{{PartID: &pid, Quantity: 1, UnitCents: 650}}})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Part(ctx, pid)
	if *p.UsualPriceCents != 650 || stockOf(t, s, pid) != 1 {
		t.Fatalf("part = %+v", p)
	}
}

func TestCreatePurchaseSameRefTwiceCreatesOnePart(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	_, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 1, 2), Title: "x", Supplier: "Shop", Source: "import", TotalCents: 300,
		Lines: []NewPurchaseLine{
			{NewPart: &Part{Name: "Vis", Reference: "X/1"}, Quantity: 1, UnitCents: 100},
			{NewPart: &Part{Name: "Vis", Reference: "X/1"}, Quantity: 2, UnitCents: 100},
		}})
	if err != nil {
		t.Fatal(err)
	}
	ps, _ := s.Parts(ctx, true)
	if len(ps) != 1 || stockOf(t, s, ps[0].ID) != 3 {
		t.Fatalf("parts = %+v", ps)
	}
}

func TestCreatePurchaseRejectsBadLines(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	for _, l := range []NewPurchaseLine{
		{Quantity: 1, UnitCents: 100},                            // no part
		{NewPart: &Part{Name: "a"}, PartID: i64(1), Quantity: 1}, // both
		{NewPart: &Part{Name: "a"}, Quantity: 0, UnitCents: 100}, // qty
	} {
		if _, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 1, 2), Title: "x", Supplier: "S", Source: "manual", Lines: []NewPurchaseLine{l}}); err == nil {
			t.Errorf("line %+v accepted", l)
		}
	}
	if _, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 1, 2), Title: "x", Supplier: "S", Source: "manual"}); err == nil {
		t.Error("purchase without lines accepted")
	}
}

func TestCreatePurchaseRejectsDuplicateNumber(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	first, err := s.CreatePurchase(ctx, invoice2025())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePurchase(ctx, invoice2025()); !errors.Is(err, ErrDuplicateInvoice) {
		t.Fatalf("err = %v", err)
	}
	got, ok, err := s.PurchaseByNumber(ctx, "La Centrale du Poêle", "FAC/2025/08560")
	if err != nil || !ok || got != first {
		t.Fatalf("by number = %d %v %v", got, ok, err)
	}
	es, _ := s.Entries(ctx, EntryFilter{})
	if len(es) != 1 {
		t.Fatalf("entries = %d", len(es))
	}
	// Purchases without a number never collide.
	for range 2 {
		if _, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 1, 2), Title: "x", Supplier: "S", Source: "manual",
			Lines: []NewPurchaseLine{{NewPart: &Part{Name: "a"}, Quantity: 1, UnitCents: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreatePurchaseInstalledAtConsumesStock(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p := invoice2025()
	when := date(2025, time.July, 10)
	p.Lines[0].InstalledAt = &when
	id, err := s.CreatePurchase(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	set := partByRef(t, s, "G/SET/9")
	if n := stockOf(t, s, set.ID); n != 0 {
		t.Fatalf("stock = %d", n)
	}
	cur, err := s.CurrentInstallation(ctx, set.ID)
	if err != nil || cur == nil || cur.PurchaseLineID == nil || cur.PriceCents == nil || *cur.PriceCents != 7200 ||
		!cur.InstalledAt.Equal(when) || cur.InstallEntryID == nil || *cur.InstallEntryID != id {
		t.Fatalf("installation = %+v, %v", cur, err)
	}
}

func TestPastInstallDoesNotReplaceNewerOne(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Set complet vermiculite", Reference: "G/SET/9"})
	newer := date(2026, 1, 1)
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: newer}, true, "replaced"); err != nil {
		t.Fatal(err)
	}
	old := date(2025, time.July, 3)
	p := invoice2025()
	p.Lines[0] = NewPurchaseLine{PartID: &pid, Quantity: 1, UnitCents: 7200, InstalledAt: &old}
	if _, err := s.CreatePurchase(ctx, p); err != nil {
		t.Fatal(err)
	}
	ins, _ := s.Installations(ctx, pid)
	if len(ins) != 2 {
		t.Fatalf("installations = %+v", ins)
	}
	if ins[0].RemovedAt != nil || !ins[0].InstalledAt.Equal(newer) {
		t.Fatalf("newer installation changed: %+v", ins[0])
	}
	if ins[1].RemovedAt == nil || !ins[1].RemovedAt.Equal(newer) || ins[1].RemovalReason != "replaced" {
		t.Fatalf("past installation not closed at the newer one: %+v", ins[1])
	}
}

func TestPastInstallReplacesOlderOne(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Set", Reference: "G/SET/9"})
	older := date(2024, 1, 1)
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: older}, true, "replaced"); err != nil {
		t.Fatal(err)
	}
	when := date(2025, time.July, 3)
	p := invoice2025()
	p.Lines[0] = NewPurchaseLine{PartID: &pid, Quantity: 1, UnitCents: 7200, InstalledAt: &when}
	if _, err := s.CreatePurchase(ctx, p); err != nil {
		t.Fatal(err)
	}
	ins, _ := s.Installations(ctx, pid)
	if len(ins) != 2 || ins[0].RemovedAt != nil || ins[1].RemovedAt == nil || !ins[1].RemovedAt.Equal(when) {
		t.Fatalf("installations = %+v", ins)
	}
}

func TestOldestStockLineIsFIFO(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Support", Reference: "G/602986"})
	mk := func(at time.Time, num string, unit int64) {
		if _, err := s.CreatePurchase(ctx, NewPurchase{At: at, Title: num, Supplier: "S", InvoiceNumber: num, Source: "manual", TotalCents: unit,
			Lines: []NewPurchaseLine{{PartID: &pid, Quantity: 1, UnitCents: unit}}}); err != nil {
			t.Fatal(err)
		}
	}
	mk(date(2026, 10, 22), "B", 2520) // created first, but newer
	mk(date(2025, 7, 3), "A", 2400)
	l, ok, err := s.OldestStockLine(ctx, pid, date(2030, 1, 1))
	if err != nil || !ok || l.UnitCents != 2400 || !l.At.Equal(date(2025, 7, 3)) {
		t.Fatalf("oldest = %+v %v %v", l, ok, err)
	}
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: date(2026, 11, 1), PurchaseLineID: &l.ID, PriceCents: &l.UnitCents}, true, "replaced"); err != nil {
		t.Fatal(err)
	}
	l2, ok, _ := s.OldestStockLine(ctx, pid, date(2030, 1, 1))
	if !ok || l2.UnitCents != 2520 {
		t.Fatalf("next = %+v", l2)
	}
	if n := stockOf(t, s, pid); n != 1 {
		t.Fatalf("stock = %d", n)
	}
	hist, err := s.PurchaseLinesOfPart(ctx, pid)
	if err != nil || len(hist) != 2 || hist[0].UnitCents != 2520 || hist[1].Used != 1 {
		t.Fatalf("history (newest first) = %+v %v", hist, err)
	}
}

func TestInstallFromEmptyLineRefused(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.CreatePurchase(ctx, invoice2025()); err != nil {
		t.Fatal(err)
	}
	set := partByRef(t, s, "G/SET/9")
	l, ok, _ := s.OldestStockLine(ctx, set.ID, date(2030, 1, 1))
	if !ok {
		t.Fatal("no stock line")
	}
	in := Installation{PartID: set.ID, InstalledAt: date(2026, 1, 1), PurchaseLineID: &l.ID}
	if _, err := s.Install(ctx, in, true, "replaced"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ctx, in, true, "replaced"); !errors.Is(err, ErrNoStock) {
		t.Fatalf("err = %v", err)
	}
	if n := stockOf(t, s, set.ID); n != 0 {
		t.Fatalf("stock = %d", n)
	}
	if _, ok, _ := s.OldestStockLine(ctx, set.ID, date(2030, 1, 1)); ok {
		t.Fatal("empty line still offered")
	}
}

func TestInstallFromAnotherPartsLineRefused(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.CreatePurchase(ctx, invoice2025()); err != nil {
		t.Fatal(err)
	}
	set, screw := partByRef(t, s, "G/SET/9"), partByRef(t, s, "VITI/149")
	l, _, _ := s.OldestStockLine(ctx, set.ID, date(2030, 1, 1))
	if _, err := s.Install(ctx, Installation{PartID: screw.ID, InstalledAt: date(2026, 1, 1), PurchaseLineID: &l.ID}, false, ""); !errors.Is(err, ErrNoStock) {
		t.Fatalf("err = %v", err)
	}
}

func installFromStock(t *testing.T, s *Store, partID int64) {
	t.Helper()
	l, ok, err := s.OldestStockLine(context.Background(), partID, date(2030, 1, 1))
	if err != nil || !ok {
		t.Fatalf("no stock: %v", err)
	}
	if _, err := s.Install(context.Background(), Installation{PartID: partID, InstalledAt: date(2026, 1, 1), PurchaseLineID: &l.ID, PriceCents: &l.UnitCents}, true, "replaced"); err != nil {
		t.Fatal(err)
	}
}

func TestDeletePurchaseLockedWhenInstalled(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	set := partByRef(t, s, "G/SET/9")
	installFromStock(t, s, set.ID)
	if err := s.DeleteEntry(ctx, id); !errors.Is(err, ErrPurchaseLocked) {
		t.Fatalf("err = %v", err)
	}
	ins, err := s.InstallationsFromPurchase(ctx, id)
	if err != nil || len(ins) != 1 || ins[0].PartID != set.ID {
		t.Fatalf("installations = %+v %v", ins, err)
	}

	id2, _ := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 2, 1), Title: "x", Supplier: "S", Source: "manual",
		Lines: []NewPurchaseLine{{PartID: &set.ID, Quantity: 1, UnitCents: 7000}}})
	if n := stockOf(t, s, set.ID); n != 1 {
		t.Fatalf("stock = %d", n)
	}
	if err := s.DeleteEntry(ctx, id2); err != nil {
		t.Fatal(err)
	}
	if n := stockOf(t, s, set.ID); n != 0 {
		t.Fatalf("stock after delete = %d", n)
	}
	if _, ok, _ := s.PurchaseByNumber(ctx, "S", ""); ok {
		t.Fatal("empty number matched")
	}
}

func TestReplacePurchaseLockedWhenInstalled(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	installFromStock(t, s, partByRef(t, s, "G/SET/9").ID)
	if err := s.ReplacePurchase(ctx, id, invoice2025()); !errors.Is(err, ErrPurchaseLocked) {
		t.Fatalf("err = %v", err)
	}
}

func TestReplacePurchaseRewritesLinesAndTotal(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	set := partByRef(t, s, "G/SET/9")
	p := invoice2025()
	p.TotalCents = 15000
	p.Lines = []NewPurchaseLine{{PartID: &set.ID, Quantity: 2, UnitCents: 7200}}
	if err := s.ReplacePurchase(ctx, id, p); err != nil {
		t.Fatal(err)
	}
	if n := stockOf(t, s, set.ID); n != 2 {
		t.Fatalf("stock = %d", n)
	}
	if n := stockOf(t, s, partByRef(t, s, "VITI/149").ID); n != 0 {
		t.Fatalf("removed line still stocked: %d", n)
	}
	e, _ := s.Entry(ctx, id)
	if *e.CostCents != 15000 {
		t.Fatalf("cost = %d", *e.CostCents)
	}
	// Its own number is not a duplicate of itself.
	if _, ok, _ := s.PurchaseByNumber(ctx, "La Centrale du Poêle", "FAC/2025/08560"); !ok {
		t.Fatal("number lost")
	}
}

func TestStockIgnoresDeletedPurchases(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	set := partByRef(t, s, "G/SET/9")
	if err := s.DeleteEntry(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := stockOf(t, s, set.ID); n != 0 {
		t.Fatalf("stock = %d", n)
	}
	if _, ok, _ := s.OldestStockLine(ctx, set.ID, date(2030, 1, 1)); ok {
		t.Fatal("deleted purchase offered")
	}
	if _, ok, _ := s.PurchaseByNumber(ctx, "La Centrale du Poêle", "FAC/2025/08560"); ok {
		t.Fatal("deleted invoice still blocks re-import")
	}
	if _, err := s.CreatePurchase(ctx, invoice2025()); err != nil {
		t.Fatalf("re-import after delete: %v", err)
	}
}

func TestMigrationFromV1KeepsInstallations(t *testing.T) {
	// Build a genuine v1 database (001 only) with an installation, then open
	// it: 002 must apply and keep the row as a manual installation.
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "logbook.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	v1, err := migrationFS.ReadFile("migrations/001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{string(v1),
		`INSERT INTO kv(key, value) VALUES('schema_version', '1')`,
		`INSERT INTO part(id, name) VALUES(1, 'Joint')`,
		`INSERT INTO installation(part_id, installed_at, price_cents) VALUES(1, '2025-01-01T00:00:00Z', 1500)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if v, _, _ := s.GetKV(ctx, "schema_version"); v != "2" {
		t.Fatalf("schema_version = %q", v)
	}
	cur, err := s.CurrentInstallation(ctx, 1)
	if err != nil || cur == nil || cur.PurchaseLineID != nil || *cur.PriceCents != 1500 {
		t.Fatalf("installation = %+v %v", cur, err)
	}
}

func TestUpdatePurchaseEntryKeepsTypeAndCost(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	e, _ := s.Entry(ctx, id)
	e.Type, e.Title, e.CostCents = TypeNote, "Vermiculite", i64(1)
	if err := s.UpdateEntry(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Entry(ctx, id)
	if got.Type != TypePurchase || *got.CostCents != 8160 || got.Title != "Vermiculite" {
		t.Fatalf("entry = %+v", got)
	}
}

func TestEntryCannotBecomePurchase(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.AddEntry(ctx, Entry{At: date(2026, 1, 1), Type: TypePurchase, Title: "x"}); err == nil {
		t.Fatal("AddEntry created a purchase entry without a purchase")
	}
	id, _ := s.AddEntry(ctx, Entry{At: date(2026, 1, 1), Type: TypeNote, Title: "x"})
	e, _ := s.Entry(ctx, id)
	e.Type = TypePurchase
	if err := s.UpdateEntry(ctx, e); err == nil {
		t.Fatal("UpdateEntry turned a note into a purchase")
	}
}

// --- final review fixes ---

func TestPastInstallAtImportLeavesHoursUnknown(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p := invoice2025()
	when := date(2025, time.July, 10)
	p.Lines[0].InstalledAt = &when
	if _, err := s.CreatePurchase(ctx, p); err != nil {
		t.Fatal(err)
	}
	set := partByRef(t, s, "G/SET/9")
	every := 1000.0
	tid, err := s.AddTask(ctx, Task{Name: "Vermiculite", EveryHours: &every, PartID: &set.ID, WarnRatio: 0.1, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ctx, Installation{PartID: set.ID, InstalledAt: date(2024, 1, 1), InstalledHours: 500}, false, ""); err != nil {
		t.Fatal(err)
	}
	when2 := date(2025, time.August, 1)
	p2 := NewPurchase{At: date(2025, 7, 30), Title: "y", Supplier: "S", Source: "manual",
		Lines: []NewPurchaseLine{{PartID: &set.ID, Quantity: 1, UnitCents: 7000, InstalledAt: &when2}}}
	if _, err := s.CreatePurchase(ctx, p2); err != nil {
		t.Fatal(err)
	}
	task, _ := s.Task(ctx, tid)
	if task.LastDoneHours != nil {
		t.Fatalf("task last done hours = %v, want unknown", *task.LastDoneHours)
	}
	ins, _ := s.Installations(ctx, set.ID)
	for _, in := range ins {
		if in.RemovedAt != nil && in.RemovedHours != nil {
			t.Fatalf("closed with made-up hours: %+v", in)
		}
	}
}

func TestOldestStockLineIgnoresLaterPurchases(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Support"})
	if _, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 10, 22), Title: "x", Supplier: "S", Source: "manual",
		Lines: []NewPurchaseLine{{PartID: &pid, Quantity: 1, UnitCents: 2520}}}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.OldestStockLine(ctx, pid, date(2024, 1, 1)); ok {
		t.Fatal("a 2024 installation drew a 2026 spare")
	}
	if _, ok, _ := s.OldestStockLine(ctx, pid, date(2026, 10, 22)); !ok {
		t.Fatal("same-day purchase not offered")
	}
}

func TestReplacePurchaseKeepsNotes(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePurchase(ctx, invoice2025())
	p := invoice2025()
	p.Notes = "Livré en point relais"
	if err := s.ReplacePurchase(ctx, id, p); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Entry(ctx, id); e.Notes != "Livré en point relais" {
		t.Fatalf("notes = %q", e.Notes)
	}
}

func TestUsualPriceFollowsLatestPurchase(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Support"})
	mk := func(at time.Time, num string, unit int64) {
		if _, err := s.CreatePurchase(ctx, NewPurchase{At: at, Title: num, Supplier: "S", InvoiceNumber: num, Source: "manual",
			Lines: []NewPurchaseLine{{PartID: &pid, Quantity: 1, UnitCents: unit}}}); err != nil {
			t.Fatal(err)
		}
	}
	mk(date(2026, 10, 22), "NEW", 2520)
	mk(date(2025, 7, 3), "OLD", 2400) // imported later, but older
	if p, _ := s.Part(ctx, pid); *p.UsualPriceCents != 2520 {
		t.Fatalf("usual price = %d, want the latest purchase's", *p.UsualPriceCents)
	}
}

func TestLinkManualInstallationToPurchaseLine(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Set", Reference: "G/SET/9"})
	instID, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: date(2025, 7, 10), PriceCents: i64(7000)}, true, "")
	if err != nil {
		t.Fatal(err)
	}
	p := invoice2025()
	p.Lines[0] = NewPurchaseLine{PartID: &pid, Quantity: 1, UnitCents: 7200, LinkInstallationID: &instID}
	if _, err := s.CreatePurchase(ctx, p); err != nil {
		t.Fatal(err)
	}
	ins, _ := s.Installations(ctx, pid)
	if len(ins) != 1 || ins[0].PurchaseLineID == nil || *ins[0].PriceCents != 7200 {
		t.Fatalf("installations = %+v", ins)
	}
	if n := stockOf(t, s, pid); n != 0 {
		t.Fatalf("stock = %d", n)
	}
	r, _ := s.Costs(ctx, time.Local)
	if r.Total != 8160 {
		t.Fatalf("costs = %d, want the invoice only", r.Total)
	}
	cands, err := s.ManualInstallations(ctx, pid)
	if err != nil || len(cands) != 0 {
		t.Fatalf("still offered for linking: %+v %v", cands, err)
	}
	// A second line cannot link the same installation.
	p2 := NewPurchase{At: date(2025, 8, 1), Title: "z", Supplier: "S", Source: "manual",
		Lines: []NewPurchaseLine{{PartID: &pid, Quantity: 1, UnitCents: 1, LinkInstallationID: &instID}}}
	if _, err := s.CreatePurchase(ctx, p2); err == nil {
		t.Fatal("linked an installation twice")
	}
}
