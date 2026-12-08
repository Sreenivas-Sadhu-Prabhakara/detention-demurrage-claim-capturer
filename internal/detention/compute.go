package detention

import (
	"sort"
	"time"
)

// Status is where a stop's clock stands.
type Status string

const (
	NotArrived Status = "not_arrived" // no gate-in yet
	Running    Status = "running"     // gated in, not out: the clock is still going
	Within     Status = "within"      // out inside free time; nothing owed
	Breach     Status = "breach"      // out after free time; detention owed
	Forfeited  Status = "forfeited"   // reported too late after appointment under the contract
)

// ChargeLine is one slab's share of a stop's charge.
type ChargeLine struct {
	Units  int   `json:"units"`
	Rate   Money `json:"rate"`
	Amount Money `json:"amount"`
}

// Result is the worked detention for one stop.
type Result struct {
	TripID     string   `json:"tripId"`
	StopID     string   `json:"stopId"`
	Kind       StopKind `json:"kind"`
	Place      string   `json:"place"`
	Vehicle    string   `json:"vehicle"`
	Document   string   `json:"document"`
	ContractID string   `json:"contractId"`
	Party      string   `json:"party"`
	Currency   Currency `json:"currency"`
	Basis      Basis    `json:"basis"`

	Status     Status    `json:"status"`
	GateIn     time.Time `json:"gateIn"`
	GateOut    time.Time `json:"gateOut"`
	ClockStart time.Time `json:"clockStart"`
	// FreeEndsAt is when free time runs out (elapsed basis, exclusions so far
	// taken into account) — the number a dispatcher on the phone wants.
	FreeEndsAt time.Time `json:"freeEndsAt"`

	DwellMin      int `json:"dwellMin"`
	ExcludedMin   int `json:"excludedMin"`
	FreeMin       int `json:"freeMin"`
	ChargeableMin int `json:"chargeableMin"`
	Days          int `json:"days"`
	FreeDays      int `json:"freeDays"`

	Units  int          `json:"units"`
	Lines  []ChargeLine `json:"lines"`
	Gross  Money        `json:"gross"`
	Amount Money        `json:"amount"`
	Capped bool         `json:"capped"`

	LateByMin     int       `json:"lateByMin"`
	ClaimBy       time.Time `json:"claimBy"`
	PastWindow    bool      `json:"pastWindow"`
	ClaimedBy     string    `json:"claimedBy"`
	ExclusionNote string    `json:"exclusionNote,omitempty"`
	Proof         Proof     `json:"proof"`
}

// Work computes one stop under its contract. For a stop that is still
// running, now stands in for gate-out so the board can show what is accruing.
func Work(c Contract, t Trip, s Stop, now time.Time) Result {
	r := Result{
		TripID: t.ID, StopID: s.ID, Kind: s.Kind, Place: s.Place, Vehicle: t.Vehicle,
		Document: t.Document, ContractID: c.ID, Party: c.Party, Currency: c.Currency,
		Basis: c.Basis, Lines: []ChargeLine{}, GateIn: s.GateIn.At, GateOut: s.GateOut.At,
	}
	r.Proof = Check(c, s)
	if !s.GateIn.Logged() {
		r.Status = NotArrived
		return r
	}

	r.ClockStart = s.GateIn.At
	if s.Appointment != nil {
		if c.ClockStart == FromLaterOfAppointment && s.Appointment.After(r.ClockStart) {
			r.ClockStart = *s.Appointment
		}
		if late := s.GateIn.At.Sub(*s.Appointment); late > 0 {
			r.LateByMin = int(late / time.Minute)
		}
	}

	end := s.GateOut.At
	r.Status = Breach
	if !s.GateOut.Logged() {
		end = now
		r.Status = Running
	}
	if end.Before(r.ClockStart) {
		end = r.ClockStart // gated out before the appointment: no time on the customer's clock
	}

	r.DwellMin = int(end.Sub(r.ClockStart) / time.Minute)
	r.ExcludedMin = excludedMinutes(s.Exclusions, r.ClockStart, end)

	if c.Basis == CalendarDay {
		r.FreeDays = c.FreeDays
		r.Days = calendarDays(r.ClockStart, end)
		r.Units = max(0, r.Days-c.FreeDays)
		if len(s.Exclusions) > 0 {
			r.ExclusionNote = "excluded periods are listed but not deducted on a calendar-day basis"
		}
	} else {
		r.FreeMin = c.FreeUnloadingMin
		if s.Kind == Loading {
			r.FreeMin = c.FreeLoadingMin
		}
		r.FreeEndsAt = r.ClockStart.Add(time.Duration(r.FreeMin+r.ExcludedMin) * time.Minute)
		r.ChargeableMin = max(0, r.DwellMin-r.ExcludedMin-r.FreeMin)
		r.Units = billUnits(r.ChargeableMin, c.UnitMinutes, c.GraceMinutes)
	}

	r.Lines, r.Gross = slabCharge(c.Slabs, r.Units)
	r.Amount = r.Gross
	if c.CapPerStop > 0 && r.Amount > c.CapPerStop {
		r.Amount = c.CapPerStop
		r.Capped = true
	}

	if c.LateForfeitMin > 0 && s.Appointment != nil && r.LateByMin > c.LateForfeitMin {
		r.Status = Forfeited
		r.Amount = 0
	} else if r.Status == Breach && r.Units == 0 {
		r.Status = Within
	}

	if s.GateOut.Logged() && c.ClaimWindowDays > 0 {
		r.ClaimBy = s.GateOut.At.AddDate(0, 0, c.ClaimWindowDays)
		r.PastWindow = now.After(r.ClaimBy)
	}
	return r
}

// billUnits turns chargeable minutes into billing units. A part unit is
// billed in full once it runs past the grace; grace 0 means any part counts,
// grace equal to the unit means only completed units count.
func billUnits(minutes, unit, grace int) int {
	if minutes <= 0 || unit <= 0 {
		return 0
	}
	units, rest := minutes/unit, minutes%unit
	if rest > grace {
		units++
	}
	return units
}

// slabCharge prices units across tiered slabs in order.
func slabCharge(slabs []Slab, units int) ([]ChargeLine, Money) {
	lines := []ChargeLine{}
	var total Money
	left := units
	for i, s := range slabs {
		if left <= 0 {
			break
		}
		take := left
		if s.Units > 0 && i < len(slabs)-1 && s.Units < take {
			take = s.Units
		}
		amount := Money(int64(take) * int64(s.Rate))
		lines = append(lines, ChargeLine{Units: take, Rate: s.Rate, Amount: amount})
		total += amount
		left -= take
	}
	return lines, total
}

// excludedMinutes clips each excluded period to the window and merges
// overlaps, so two notes about the same breakdown are not deducted twice.
func excludedMinutes(xs []Exclusion, from, to time.Time) int {
	type span struct{ a, b time.Time }
	var spans []span
	for _, x := range xs {
		a, b := x.From, x.To
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if b.After(a) {
			spans = append(spans, span{a, b})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a.Before(spans[j].a) })
	var total time.Duration
	var cur span
	for i, s := range spans {
		if i == 0 {
			cur = s
			continue
		}
		if !s.a.After(cur.b) {
			if s.b.After(cur.b) {
				cur.b = s.b
			}
			continue
		}
		total += cur.b.Sub(cur.a)
		cur = s
	}
	if len(spans) > 0 {
		total += cur.b.Sub(cur.a)
	}
	return int(total / time.Minute)
}

// calendarDays counts the calendar dates from start to end, both included,
// each read in the zone the time was recorded in.
func calendarDays(start, end time.Time) int {
	a := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	if b.Before(a) {
		return 1
	}
	return int(b.Sub(a)/(24*time.Hour)) + 1
}

// Board works every stop in the book, newest gate-in first, with stops not yet
// reached at the end.
func (b *Book) Board(now time.Time) []Result {
	out := []Result{}
	for _, t := range b.Trips {
		c, ok := b.Contract(t.ContractID)
		if !ok {
			continue
		}
		for _, s := range t.Stops {
			r := Work(c, t, s, now)
			r.ClaimedBy = b.ClaimedBy(t.ID, s.ID)
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].GateIn.IsZero() != out[j].GateIn.IsZero() {
			return !out[i].GateIn.IsZero()
		}
		return out[i].GateIn.After(out[j].GateIn)
	})
	return out
}
