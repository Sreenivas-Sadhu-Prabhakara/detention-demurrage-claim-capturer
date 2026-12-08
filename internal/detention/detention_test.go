package detention

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

var ist = time.FixedZone("IST", 5*3600+1800)

func at(day, hh, mm int) time.Time { return time.Date(2026, 11, day, hh, mm, 0, 0, ist) }

func hourly() Contract {
	return Contract{
		ID: "c1", Party: "Acme Cements", Currency: INR, Basis: Elapsed, ClockStart: FromGateIn,
		FreeLoadingMin: 240, FreeUnloadingMin: 360, UnitMinutes: 60,
		Slabs:     []Slab{{Units: 4, Rate: 50000}, {Units: 0, Rate: 75000}}, // ₹500/h for 4h, then ₹750/h
		GeofenceM: 500, TaxLabel: "GST", TaxBps: 1800,
	}
}

func live(t time.Time) Evidence {
	return Evidence{At: t, Live: true, RecordedAt: t, Geo: &Point{Lat: 12.9716, Lon: 77.5946, AccuracyM: 15},
		Photo: strings.Repeat("a", 64)}
}

func TestParseMoney(t *testing.T) {
	cases := map[string]Money{"1250": 125000, "1,250.5": 125050, "₹ 12,34,567.89": 123456789, ".5": 50, "": 0, "-3.10": -310}
	for in, want := range cases {
		got, err := ParseMoney(in)
		if err != nil || got != want {
			t.Errorf("ParseMoney(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"1.234", "12a", "1.2.3", "-", "."} {
		if _, err := ParseMoney(bad); err == nil {
			t.Errorf("ParseMoney(%q) accepted", bad)
		}
	}
}

func TestFormatGrouping(t *testing.T) {
	if got := Money(123456789).Format(INR); got != "₹12,34,567.89" {
		t.Errorf("INR = %s", got)
	}
	if got := Money(123456789).Format(PHP); got != "₱1,234,567.89" {
		t.Errorf("PHP = %s", got)
	}
	if got := Money(-5).Plain(); got != "-0.05" {
		t.Errorf("plain = %s", got)
	}
}

func TestPercentRoundsHalfUp(t *testing.T) {
	// 18% of ₹0.25 = 4.5 paise → 5; 18% of ₹0.24 = 4.32 → 4
	if got := Money(25).Percent(1800); got != 5 {
		t.Errorf("got %d", got)
	}
	if got := Money(24).Percent(1800); got != 4 {
		t.Errorf("got %d", got)
	}
	if got := Money(-25).Percent(1800); got != -5 {
		t.Errorf("negative got %d", got)
	}
}

func TestBillUnits(t *testing.T) {
	cases := []struct{ min, unit, grace, want int }{
		{0, 60, 0, 0}, {1, 60, 0, 1}, {60, 60, 0, 1}, {61, 60, 0, 2},
		{75, 60, 15, 1}, {76, 60, 15, 2}, {119, 60, 60, 1}, {-5, 60, 0, 0},
	}
	for _, c := range cases {
		if got := billUnits(c.min, c.unit, c.grace); got != c.want {
			t.Errorf("billUnits(%d,%d,%d) = %d want %d", c.min, c.unit, c.grace, got, c.want)
		}
	}
}

func TestSlabCharge(t *testing.T) {
	lines, total := slabCharge([]Slab{{Units: 4, Rate: 50000}, {Units: 0, Rate: 75000}}, 7)
	if total != 4*50000+3*75000 || len(lines) != 2 || lines[1].Units != 3 {
		t.Fatalf("got %v %d", lines, total)
	}
	_, total = slabCharge([]Slab{{Units: 4, Rate: 50000}, {Units: 0, Rate: 75000}}, 2)
	if total != 100000 {
		t.Fatalf("within first slab: %d", total)
	}
	_, total = slabCharge([]Slab{{Units: 0, Rate: 100}}, 0)
	if total != 0 {
		t.Fatalf("zero units: %d", total)
	}
}

func TestWorkElapsedBreach(t *testing.T) {
	c := hourly()
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 18, 10))}
	r := Work(c, Trip{ID: "t1", Vehicle: "KA01AB1234"}, s, at(4, 0, 0))
	// dwell 610 min, free 240, chargeable 370 → 7 units (6h10m, part counts) = 4×500 + 3×750
	if r.Status != Breach || r.DwellMin != 610 || r.ChargeableMin != 370 || r.Units != 7 {
		t.Fatalf("got %+v", r)
	}
	if r.Amount != 425000 {
		t.Fatalf("amount = %d", r.Amount)
	}
	if !r.FreeEndsAt.Equal(at(3, 12, 0)) {
		t.Fatalf("free ends %v", r.FreeEndsAt)
	}
	if r.Proof.Grade != Strong {
		t.Fatalf("proof %+v", r.Proof)
	}
}

func TestWorkWithinFreeTime(t *testing.T) {
	c := hourly()
	s := Stop{ID: "s1", Kind: Unloading, Place: "DC", GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 14, 0))}
	r := Work(c, Trip{}, s, at(4, 0, 0))
	if r.Status != Within || r.Amount != 0 {
		t.Fatalf("got %s %d", r.Status, r.Amount)
	}
}

func TestWorkRunningUsesNow(t *testing.T) {
	c := hourly()
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0))}
	r := Work(c, Trip{}, s, at(3, 13, 30))
	if r.Status != Running || r.ChargeableMin != 90 || r.Units != 2 || r.Amount != 100000 {
		t.Fatalf("got %+v", r)
	}
}

func TestClockStartsAtAppointmentWhenEarly(t *testing.T) {
	c := hourly()
	c.ClockStart = FromLaterOfAppointment
	appt := at(3, 10, 0)
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", Appointment: &appt, GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 15, 0))}
	r := Work(c, Trip{}, s, at(4, 0, 0))
	// clock 10:00 → 15:00 = 300 min, free 240 → 60 chargeable → 1 unit
	if !r.ClockStart.Equal(appt) || r.DwellMin != 300 || r.Units != 1 || r.Amount != 50000 {
		t.Fatalf("got %+v", r)
	}
	c.ClockStart = FromGateIn
	if r := Work(c, Trip{}, s, at(4, 0, 0)); r.DwellMin != 420 {
		t.Fatalf("gate-in clock dwell %d", r.DwellMin)
	}
}

func TestLateArrivalForfeits(t *testing.T) {
	c := hourly()
	c.LateForfeitMin = 120
	appt := at(3, 6, 0)
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", Appointment: &appt, GateIn: live(at(3, 8, 1)), GateOut: live(at(3, 20, 0))}
	r := Work(c, Trip{}, s, at(4, 0, 0))
	if r.Status != Forfeited || r.Amount != 0 || r.LateByMin != 121 {
		t.Fatalf("got %s %d late %d", r.Status, r.Amount, r.LateByMin)
	}
	s.GateIn = live(at(3, 8, 0)) // exactly at the limit is not past it
	if r := Work(c, Trip{}, s, at(4, 0, 0)); r.Status != Breach {
		t.Fatalf("at limit: %s", r.Status)
	}
}

func TestExclusionsClipAndMerge(t *testing.T) {
	c := hourly()
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 18, 0)),
		Exclusions: []Exclusion{
			{From: at(3, 7, 0), To: at(3, 9, 0), Reason: "driver absent"},       // clipped to 8–9 → 60
			{From: at(3, 12, 0), To: at(3, 13, 0), Reason: "breakdown"},         // 12–13
			{From: at(3, 12, 30), To: at(3, 13, 30), Reason: "breakdown again"}, // overlaps → 12–13:30 = 90
		}}
	if got := excludedMinutes(s.Exclusions, at(3, 8, 0), at(3, 18, 0)); got != 150 {
		t.Fatalf("excluded = %d", got)
	}
	r := Work(c, Trip{}, s, at(4, 0, 0))
	// dwell 600 − 150 excluded − 240 free = 210 → 4 units at ₹500
	if r.ChargeableMin != 210 || r.Units != 4 || r.Amount != 200000 {
		t.Fatalf("got %+v", r)
	}
}

func TestCapPerStop(t *testing.T) {
	c := hourly()
	c.CapPerStop = 300000
	s := Stop{ID: "s1", Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0)), GateOut: live(at(4, 8, 0))}
	r := Work(c, Trip{}, s, at(5, 0, 0))
	if !r.Capped || r.Amount != 300000 || r.Gross <= r.Amount {
		t.Fatalf("got %+v", r)
	}
}

func TestCalendarDayDemurrage(t *testing.T) {
	c := Contract{ID: "c2", Party: "Line", Currency: INR, Basis: CalendarDay, FreeDays: 3,
		Slabs: []Slab{{Units: 7, Rate: 100000}, {Units: 0, Rate: 200000}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	// in 3 Nov 23:50, out 14 Nov 00:10 → dates 3..14 = 12 days, 9 over free → 7×1000 + 2×2000
	s := Stop{ID: "s1", Kind: Unloading, Place: "ICD", GateIn: live(at(3, 23, 50)), GateOut: live(at(14, 0, 10))}
	r := Work(c, Trip{}, s, at(20, 0, 0))
	if r.Days != 12 || r.Units != 9 || r.Amount != 1100000 {
		t.Fatalf("got days %d units %d amount %d", r.Days, r.Units, r.Amount)
	}
	same := Stop{ID: "s2", Kind: Unloading, Place: "ICD", GateIn: live(at(3, 1, 0)), GateOut: live(at(3, 23, 0))}
	if r := Work(c, Trip{}, same, at(20, 0, 0)); r.Days != 1 || r.Status != Within {
		t.Fatalf("same day: %+v", r)
	}
}

func TestProofGrades(t *testing.T) {
	c := hourly()
	site := Point{Lat: 12.9716, Lon: 77.5946}
	s := Stop{Kind: Loading, Place: "Plant", Site: &site, GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 18, 0))}
	if p := Check(c, s); p.Grade != Strong || len(p.Flags) != 0 {
		t.Fatalf("strong: %+v", p)
	}
	far := s
	far.GateOut.Geo = &Point{Lat: 12.99, Lon: 77.5946}
	if p := Check(c, far); p.Grade != Fair || !strings.Contains(strings.Join(p.Flags, "|"), "outside the 500 m fence") {
		t.Fatalf("far: %+v", p)
	}
	typed := s
	typed.GateOut = Evidence{At: at(3, 18, 0), RecordedAt: at(6, 9, 0)}
	p := Check(c, typed)
	if p.Grade != Weak || !strings.Contains(strings.Join(p.Flags, "|"), "entered 2 days after") {
		t.Fatalf("typed: %+v", p)
	}
}

func TestDistance(t *testing.T) {
	// one minute of latitude is about 1853 m
	d := Distance(Point{Lat: 14.0, Lon: 121.0}, Point{Lat: 14.0 + 1.0/60, Lon: 121.0})
	if d < 1850 || d > 1856 {
		t.Fatalf("distance %f", d)
	}
}

func book(t *testing.T) *Book {
	t.Helper()
	b := New()
	c := hourly()
	c.ID = ""
	if _, err := b.PutContract(c); err != nil {
		t.Fatal(err)
	}
	trip := Trip{ContractID: b.Contracts[0].ID, Vehicle: "ka01ab1234", Document: "LR 5512", Stops: []Stop{
		{Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 18, 10))},
		{Kind: Unloading, Place: "DC", GateIn: live(at(4, 9, 0)), GateOut: live(at(4, 12, 0))},
	}}
	if _, err := b.PutTrip(trip); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDraftIssueAndLock(t *testing.T) {
	b := book(t)
	cid := b.Contracts[0].ID
	if b.Trips[0].Vehicle != "KA01AB1234" {
		t.Fatalf("vehicle not normalised: %s", b.Trips[0].Vehicle)
	}
	st, err := b.Draft(cid, "2026-11-01", "2026-11-30", at(10, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Lines) != 1 || st.Subtotal != 425000 || st.Tax != 76500 || st.Total != 501500 {
		t.Fatalf("draft %+v", st)
	}
	if out, _ := b.Draft(cid, "2026-11-04", "2026-11-30", at(10, 0, 0)); len(out.Lines) != 0 {
		t.Fatal("period filter ignored")
	}
	claim, err := b.Issue(cid, "2026-11-01", "2026-11-30", at(10, 0, 0))
	if err != nil || claim.ID != "DC-2026-0001" || claim.Statement.Number != claim.ID {
		t.Fatalf("issue %+v %v", claim, err)
	}
	if _, err := b.Issue(cid, "2026-11-01", "2026-11-30", at(10, 0, 0)); err == nil {
		t.Fatal("stop claimed twice")
	}

	trip := b.Trips[0]
	trip.Stops = append([]Stop(nil), trip.Stops...)
	trip.Stops[0].GateOut.At = at(3, 22, 0)
	if _, err := b.PutTrip(trip); err == nil || !strings.Contains(err.Error(), "void") {
		t.Fatalf("locked stop edited: %v", err)
	}
	if err := b.DeleteTrip(trip.ID); err == nil {
		t.Fatal("trip with claimed stop deleted")
	}
	// the unclaimed stop may still be edited
	trip = b.Trips[0]
	trip.Stops = append([]Stop(nil), trip.Stops...)
	trip.Driver = "Ravi"
	trip.Stops[1].Place = "DC Hoskote"
	if _, err := b.PutTrip(trip); err != nil {
		t.Fatalf("unclaimed stop edit refused: %v", err)
	}

	if _, err := b.UpdateClaim(claim.ID, Settled, 0, "paid by NEFT"); err != nil {
		t.Fatal(err)
	}
	got, _ := b.Claim(claim.ID)
	if got.Received != 501500 {
		t.Fatalf("settled received %d", got.Received)
	}
	if _, err := b.UpdateClaim(claim.ID, Sent, 999999999, ""); err == nil {
		t.Fatal("over-receipt accepted")
	}
	if _, err := b.UpdateClaim(claim.ID, Void, 0, ""); err != nil {
		t.Fatal(err)
	}
	if b.ClaimedBy(trip.ID, trip.Stops[0].ID) != "" {
		t.Fatal("void claim still locks the stop")
	}
	if _, err := b.UpdateClaim(claim.ID, Sent, 0, ""); err == nil {
		t.Fatal("void claim reopened")
	}
	again, err := b.Issue(cid, "2026-11-01", "2026-11-30", at(11, 0, 0))
	if err != nil || again.ID != "DC-2026-0002" {
		t.Fatalf("reissue %v %v", again.ID, err)
	}
}

func TestSummary(t *testing.T) {
	b := book(t)
	cid := b.Contracts[0].ID
	if s := b.Summarise(at(10, 0, 0)); len(s) != 1 || s[0].Unclaimed != 425000 {
		t.Fatalf("before: %+v", s)
	}
	claim, _ := b.Issue(cid, "2026-11-01", "2026-11-30", at(10, 0, 0))
	if _, err := b.UpdateClaim(claim.ID, PartSettled, 300000, ""); err != nil {
		t.Fatal(err)
	}
	s := b.Summarise(at(10, 0, 0))[0]
	if s.Unclaimed != 0 || s.Outstanding != 201500 || s.Received != 300000 {
		t.Fatalf("after: %+v", s)
	}
}

func TestClaimWindow(t *testing.T) {
	c := hourly()
	c.ClaimWindowDays = 30
	s := Stop{Kind: Loading, Place: "Plant", GateIn: live(at(3, 8, 0)), GateOut: live(at(3, 18, 10))}
	if r := Work(c, Trip{}, s, at(20, 0, 0)); r.PastWindow {
		t.Fatal("inside window flagged")
	}
	if r := Work(c, Trip{}, s, time.Date(2026, 12, 4, 0, 0, 0, 0, ist)); !r.PastWindow {
		t.Fatal("past window not flagged")
	}
}

func TestValidation(t *testing.T) {
	bad := []func(*Contract){
		func(c *Contract) { c.Party = " " },
		func(c *Contract) { c.Currency = "USD" },
		func(c *Contract) { c.Slabs = nil },
		func(c *Contract) { c.Slabs = []Slab{{Units: 3, Rate: 1}} },
		func(c *Contract) { c.Slabs = []Slab{{Units: 0, Rate: 1}, {Units: 0, Rate: 2}} },
		func(c *Contract) { c.GraceMinutes = 61 },
		func(c *Contract) { c.TaxBps = 20000 },
		func(c *Contract) { c.FreeLoadingMin = -1 },
		func(c *Contract) { c.Basis = "weekly" },
	}
	for i, mutate := range bad {
		c := hourly()
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	b := book(t)
	trip := Trip{ContractID: b.Contracts[0].ID, Vehicle: "X", Stops: []Stop{
		{Kind: Loading, Place: "P", GateIn: live(at(3, 10, 0)), GateOut: live(at(3, 9, 0))}}}
	if _, err := b.PutTrip(trip); err == nil {
		t.Error("out-before-in accepted")
	}
	trip.Stops[0] = Stop{Kind: Loading, Place: "P", GateOut: live(at(3, 9, 0))}
	if _, err := b.PutTrip(trip); err == nil {
		t.Error("out without in accepted")
	}
	trip.Stops[0] = Stop{Kind: Loading, Place: "P", GateIn: Evidence{At: at(3, 9, 0), Photo: "../etc/passwd"}}
	if _, err := b.PutTrip(trip); err == nil {
		t.Error("bad photo reference accepted")
	}
	if err := b.DeleteContract(b.Contracts[0].ID); err == nil {
		t.Error("contract in use deleted")
	}
}

func TestGateLive(t *testing.T) {
	b := book(t)
	trip := Trip{ContractID: b.Contracts[0].ID, Vehicle: "MH12", Stops: []Stop{{Kind: Unloading, Place: "Port"}}}
	trip, _ = b.PutTrip(trip)
	stop := trip.Stops[0].ID
	if _, err := b.Gate(trip.ID, stop, "out", Evidence{Live: true}, at(5, 9, 0)); err == nil {
		t.Fatal("gate-out before gate-in accepted")
	}
	got, err := b.Gate(trip.ID, stop, "in", Evidence{Live: true, At: at(1, 0, 0)}, at(5, 9, 0))
	if err != nil || !got.Stops[0].GateIn.At.Equal(at(5, 9, 0)) {
		t.Fatalf("live gate-in should take the clock: %v %v", got.Stops[0].GateIn.At, err)
	}
	if _, err := b.Gate(trip.ID, stop, "out", Evidence{At: at(6, 9, 0)}, at(5, 10, 0)); err == nil {
		t.Fatal("future typed time accepted")
	}
	got, err = b.Gate(trip.ID, stop, "out", Evidence{At: at(5, 9, 45)}, at(5, 18, 0))
	if err != nil || got.Stops[0].GateOut.Live || !got.Stops[0].GateOut.RecordedAt.Equal(at(5, 18, 0)) {
		t.Fatalf("typed gate-out: %+v %v", got.Stops[0].GateOut, err)
	}
}

func TestStatementOutputs(t *testing.T) {
	b := book(t)
	b.Business = Business{Name: "Sri Durga Transport", Contact: "98450 00000"}
	claim, err := b.Issue(b.Contracts[0].ID, "2026-11-01", "2026-11-30", at(10, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := claim.Statement.WriteCSV(&buf); err != nil {
		t.Fatal(err)
	}
	csvOut := buf.String()
	if !strings.Contains(csvOut, "KA01AB1234") || !strings.Contains(csvOut, "5015.00") || !strings.Contains(csvOut, "GST @ 18.00%") {
		t.Fatalf("csv:\n%s", csvOut)
	}
	text := claim.Statement.Text()
	for _, want := range []string{"DC-2026-0001", "₹4,250.00", "Total claimed ₹5,015.00", "6h 10m over 4h 00m free", "Sri Durga Transport"} {
		if !strings.Contains(text, want) {
			t.Errorf("text missing %q:\n%s", want, text)
		}
	}
}
