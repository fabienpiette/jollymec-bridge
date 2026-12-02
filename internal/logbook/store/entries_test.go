package store

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	return loc
}

func TestAddAndGetEntry(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	cost, burn := int64(12500), 321.5
	at := time.Date(2026, 3, 4, 10, 30, 0, 0, paris(t))
	id, err := s.AddEntry(ctx, Entry{At: at, Type: TypeRepair, Title: "Igniter", Notes: "n",
		CostCents: &cost, By: "fab", Source: "manual", BurnHoursAt: &burn, Hidden: true})
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Entry(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != id || !e.At.Equal(at) || e.At.Location() != time.UTC || e.Type != TypeRepair ||
		e.Title != "Igniter" || e.Notes != "n" || e.CostCents == nil || *e.CostCents != 12500 ||
		e.By != "fab" || e.Source != "manual" || e.BurnHoursAt == nil || *e.BurnHoursAt != 321.5 || !e.Hidden {
		t.Fatalf("round trip: %+v", e)
	}
	if e.CreatedAt.Location() != time.UTC || e.CreatedAt.IsZero() || e.UpdatedAt.IsZero() {
		t.Fatalf("timestamps: %+v", e)
	}
	id2, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeNote, Title: "x"})
	e2, _ := s.Entry(ctx, id2)
	if e2.CostCents != nil || e2.BurnHoursAt != nil || e2.By != "" || e2.Source != "manual" {
		t.Fatalf("defaults: %+v", e2)
	}
}

func TestAddEntryRejectsBadType(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.AddEntry(ctx, Entry{At: time.Now(), Type: "bogus", Title: "x"}); err == nil {
		t.Fatal("bad type accepted")
	}
	if _, err := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypeNote, Title: "  "}); err == nil {
		t.Fatal("empty title accepted")
	}
}

func TestUpdateAutoEntryOnlyNotesCostHidden(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeAlarm, Title: "Alarm 12", Source: "auto"})
	cost := int64(500)
	err := s.UpdateEntry(ctx, Entry{ID: id, At: at.Add(time.Hour), Type: TypeNote, Title: "changed",
		Notes: "hello", CostCents: &cost, By: "x", Hidden: true})
	if err != nil {
		t.Fatal(err)
	}
	e, _ := s.Entry(ctx, id)
	if e.Title != "Alarm 12" || e.Type != TypeAlarm || !e.At.Equal(at) || e.By != "" {
		t.Fatalf("immutable fields changed: %+v", e)
	}
	if e.Notes != "hello" || e.CostCents == nil || *e.CostCents != 500 || !e.Hidden {
		t.Fatalf("editable fields not saved: %+v", e)
	}
	mid, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeNote, Title: "m"})
	if err := s.UpdateEntry(ctx, Entry{ID: mid, At: at, Type: TypeService, Title: "new"}); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Entry(ctx, mid)
	if m.Title != "new" || m.Type != TypeService {
		t.Fatalf("manual update: %+v", m)
	}
	if err := s.UpdateEntry(ctx, Entry{ID: 999, Type: TypeNote, Title: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestDeleteManualSoft(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypeNote, Title: "x"})
	if err := s.DeleteEntry(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Entry(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Entry after delete: %v", err)
	}
	list, _ := s.Entries(ctx, EntryFilter{IncludeHidden: true})
	if len(list) != 0 {
		t.Fatalf("listed: %v", list)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM entry WHERE id = ?`, id).Scan(&n)
	if n != 1 {
		t.Fatal("row hard-deleted")
	}
}

func TestDeleteAutoRefused(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypeAlarm, Title: "a", Source: "auto"})
	if err := s.DeleteEntry(ctx, id); !errors.Is(err, ErrAutoEntry) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Entry(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func TestEntriesFilters(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	loc := paris(t)
	// 2025-12-31 23:30 UTC is 2026-01-01 00:30 in Paris.
	a, _ := s.AddEntry(ctx, Entry{At: time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC), Type: TypeService, Title: "Entretien"})
	b, _ := s.AddEntry(ctx, Entry{At: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), Type: TypeRepair, Title: "Vis", Notes: "Remplacé le joint"})
	c, _ := s.AddEntry(ctx, Entry{At: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC), Type: TypeNote, Title: "Caché", Hidden: true})
	ids := func(f EntryFilter) []int64 {
		f.Loc = loc
		l, err := s.Entries(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, e := range l {
			out = append(out, e.ID)
		}
		return out
	}
	eq := func(name string, got []int64, want ...int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v want %v", name, got, want)
			}
		}
	}
	eq("default hides hidden", ids(EntryFilter{}), b, a)
	eq("include hidden", ids(EntryFilter{IncludeHidden: true}), c, b, a)
	eq("types", ids(EntryFilter{Types: []EntryType{TypeRepair, TypeNote}, IncludeHidden: true}), c, b)
	eq("year 2026 local", ids(EntryFilter{Year: 2026}), b, a)
	eq("year 2025 local", ids(EntryFilter{Year: 2025}))
	eq("query title", ids(EntryFilter{Query: "ENTRETIEN"}), a)
	eq("query notes accent", ids(EntryFilter{Query: "REMPLACÉ"}), b)
	eq("query accent title", ids(EntryFilter{Query: "caché", IncludeHidden: true}), c)
	eq("query wildcard literal", ids(EntryFilter{Query: "%"}))
}

func TestEntriesKeysetPagination(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		// several entries share a timestamp to exercise the id tiebreak
		if _, err := s.AddEntry(ctx, Entry{At: base.Add(time.Duration(i/3) * time.Hour), Type: TypeNote, Title: "n"}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int64]bool{}
	var sizes []int
	f := EntryFilter{Limit: 50}
	for {
		page, err := s.Entries(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		sizes = append(sizes, len(page))
		for _, e := range page {
			if seen[e.ID] {
				t.Fatalf("duplicate %d", e.ID)
			}
			seen[e.ID] = true
		}
		last := page[len(page)-1]
		f.BeforeAt, f.BeforeID = last.At, last.ID
	}
	if len(sizes) != 3 || sizes[0] != 50 || sizes[1] != 50 || sizes[2] != 20 || len(seen) != 120 {
		t.Fatalf("sizes %v seen %d", sizes, len(seen))
	}
}

func TestEntriesPartFilter(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	in, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeService, Title: "install"})
	out, _ := s.AddEntry(ctx, Entry{At: at.Add(time.Hour), Type: TypeService, Title: "remove"})
	other, _ := s.AddEntry(ctx, Entry{At: at, Type: TypeService, Title: "other"})
	for _, q := range []string{
		`INSERT INTO part (id, name) VALUES (1, 'Igniter'), (2, 'Gasket')`,
		`INSERT INTO installation (part_id, installed_at, install_entry_id, removal_entry_id) VALUES (1, '2026-01-01T00:00:00Z', ` + itoa(in) + `, ` + itoa(out) + `)`,
		`INSERT INTO installation (part_id, installed_at, install_entry_id) VALUES (2, '2026-01-01T00:00:00Z', ` + itoa(other) + `)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.Entries(ctx, EntryFilter{PartID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].ID != out || l[1].ID != in {
		t.Fatalf("got %+v", l)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestLastEntryOfType(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.LastEntryOfType(ctx, TypeService); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.AddEntry(ctx, Entry{At: at, Type: TypeService, Title: "old"})
	want, _ := s.AddEntry(ctx, Entry{At: at.Add(time.Hour), Type: TypeService, Title: "new"})
	s.AddEntry(ctx, Entry{At: at.Add(2 * time.Hour), Type: TypeNote, Title: "n"})
	e, err := s.LastEntryOfType(ctx, TypeService)
	if err != nil || e.ID != want {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestCountEntriesRange(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	d := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	s.AddEntry(ctx, Entry{At: d.Add(-time.Second), Type: TypeAlarm, Title: "before"})
	s.AddEntry(ctx, Entry{At: d, Type: TypeAlarm, Title: "start"})
	s.AddEntry(ctx, Entry{At: d.Add(5 * time.Hour), Type: TypeAlarm, Title: "mid"})
	s.AddEntry(ctx, Entry{At: d.Add(6 * time.Hour), Type: TypeNote, Title: "other type"})
	s.AddEntry(ctx, Entry{At: d.Add(24 * time.Hour), Type: TypeAlarm, Title: "end excluded"})
	gone, _ := s.AddEntry(ctx, Entry{At: d.Add(7 * time.Hour), Type: TypeAlarm, Title: "deleted"})
	s.DeleteEntry(ctx, gone)
	n, err := s.CountEntries(ctx, TypeAlarm, d, d.Add(24*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
