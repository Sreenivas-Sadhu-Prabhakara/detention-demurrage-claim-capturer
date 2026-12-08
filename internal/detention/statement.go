package detention

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DateISO is the only date format read or written.
const DateISO = "2006-01-02"

// Line is one stop on a statement.
type Line struct {
	Ref string   `json:"ref"` // tripID/stopID
	In  Evidence `json:"in"`
	Out Evidence `json:"out"`
	Result
}

// Statement is a detention claim for one party over one period.
type Statement struct {
	Number   string   `json:"number"`
	IssuedOn string   `json:"issuedOn"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Claimant Business `json:"claimant"`
	Contract Contract `json:"contract"`
	Lines    []Line   `json:"lines"`

	Subtotal Money `json:"subtotal"`
	Tax      Money `json:"tax"`
	Total    Money `json:"total"`

	WeakProof  int `json:"weakProof"`
	PastWindow int `json:"pastWindow"`
}

// Draft builds the statement for a contract's unclaimed breaches whose
// gate-out date falls in [from, to]. Nothing is recorded; Issue does that.
func (b *Book) Draft(contractID, from, to string, now time.Time) (Statement, error) {
	c, ok := b.Contract(contractID)
	if !ok {
		return Statement{}, ErrNotFound
	}
	for _, d := range []string{from, to} {
		if _, err := time.Parse(DateISO, d); err != nil {
			return Statement{}, fmt.Errorf("%q is not a date (YYYY-MM-DD)", d)
		}
	}
	if to < from {
		return Statement{}, errors.New("the period ends before it starts")
	}
	st := Statement{
		IssuedOn: now.Format(DateISO), From: from, To: to,
		Claimant: b.Business, Contract: c, Lines: []Line{},
	}
	for _, t := range b.Trips {
		if t.ContractID != c.ID {
			continue
		}
		for _, s := range t.Stops {
			if !s.GateOut.Logged() {
				continue
			}
			day := s.GateOut.At.Format(DateISO)
			if day < from || day > to || b.ClaimedBy(t.ID, s.ID) != "" {
				continue
			}
			r := Work(c, t, s, now)
			if r.Status != Breach || r.Amount <= 0 {
				continue
			}
			st.Lines = append(st.Lines, Line{Ref: t.ID + "/" + s.ID, In: s.GateIn, Out: s.GateOut, Result: r})
		}
	}
	sort.SliceStable(st.Lines, func(i, j int) bool { return st.Lines[i].GateOut.Before(st.Lines[j].GateOut) })
	for _, l := range st.Lines {
		st.Subtotal += l.Amount
		if l.Proof.Grade == Weak {
			st.WeakProof++
		}
		if l.PastWindow {
			st.PastWindow++
		}
	}
	st.Tax = st.Subtotal.Percent(c.TaxBps)
	st.Total = st.Subtotal + st.Tax
	return st, nil
}

// Issue drafts the statement, numbers it, and records it as a sent claim so
// its stops cannot be claimed twice.
func (b *Book) Issue(contractID, from, to string, now time.Time) (Claim, error) {
	st, err := b.Draft(contractID, from, to, now)
	if err != nil {
		return Claim{}, err
	}
	if len(st.Lines) == 0 {
		return Claim{}, errors.New("there is nothing unclaimed to claim in that period")
	}
	prefix := strings.TrimSpace(b.Business.Prefix)
	if prefix == "" {
		prefix = "DC"
	}
	st.Number = fmt.Sprintf("%s-%d-%04d", prefix, now.Year(), b.NextClaim)
	b.NextClaim++
	claim := Claim{ID: st.Number, Status: Sent, Statement: st}
	b.Claims = append(b.Claims, claim)
	return claim, nil
}

// Claim finds an issued claim.
func (b *Book) Claim(id string) (Claim, bool) {
	for _, c := range b.Claims {
		if c.ID == id {
			return c, true
		}
	}
	return Claim{}, false
}

// UpdateClaim moves a claim along: part-settled, settled, rejected, or void
// (which frees its stops to be claimed again).
func (b *Book) UpdateClaim(id string, status ClaimStatus, received Money, note string) (Claim, error) {
	if !status.Valid() {
		return Claim{}, fmt.Errorf("status %q is not one the tool knows", status)
	}
	if received < 0 {
		return Claim{}, errors.New("the amount received cannot be negative")
	}
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.ID != id {
			continue
		}
		if c.Status == Void {
			return *c, errors.New("a void claim cannot be reopened; issue a new one")
		}
		if received > c.Statement.Total {
			return *c, errors.New("more received than was claimed; check the figure")
		}
		if status == Settled && received == 0 {
			received = c.Statement.Total
		}
		c.Status, c.Received, c.Note = status, received, strings.TrimSpace(note)
		return *c, nil
	}
	return Claim{}, ErrNotFound
}

// Summary totals the claims book.
type Summary struct {
	Currency    Currency `json:"currency"`
	Unclaimed   Money    `json:"unclaimed"`
	Outstanding Money    `json:"outstanding"`
	Received    Money    `json:"received"`
	WrittenOff  Money    `json:"writtenOff"`
}

// Summarise totals, per currency, what is owed and not yet claimed, what is
// claimed and not yet paid, what came in, and what was rejected.
func (b *Book) Summarise(now time.Time) []Summary {
	by := map[Currency]*Summary{}
	get := func(c Currency) *Summary {
		if by[c] == nil {
			by[c] = &Summary{Currency: c}
		}
		return by[c]
	}
	for _, r := range b.Board(now) {
		if r.Status == Breach && r.ClaimedBy == "" {
			get(r.Currency).Unclaimed += r.Amount
		}
	}
	for _, c := range b.Claims {
		s := get(c.Statement.Contract.Currency)
		switch c.Status {
		case Sent, PartSettled:
			s.Received += c.Received
			s.Outstanding += c.Statement.Total - c.Received
		case Settled, Rejected:
			s.Received += c.Received
			s.WrittenOff += c.Statement.Total - c.Received
		}
	}
	out := []Summary{}
	for _, cur := range []Currency{INR, PHP} {
		if by[cur] != nil {
			out = append(out, *by[cur])
		}
	}
	return out
}

// WriteCSV writes the statement's lines as a spreadsheet the customer's
// accounts team can check line by line.
func (st Statement) WriteCSV(w io.Writer) error {
	out := csv.NewWriter(w)
	_ = out.Write([]string{"statement", "party", "vehicle", "document", "stop", "place",
		"gate_in", "gate_out", "clock_start", "dwell_min", "excluded_min", "free_min",
		"days", "free_days", "units", "amount", "capped", "proof", "proof_flags"})
	for _, l := range st.Lines {
		_ = out.Write([]string{
			st.Number, st.Contract.Party, l.Vehicle, l.Document, string(l.Kind), l.Place,
			stamp(l.GateIn), stamp(l.GateOut), stamp(l.ClockStart),
			strconv.Itoa(l.DwellMin), strconv.Itoa(l.ExcludedMin), strconv.Itoa(l.FreeMin),
			strconv.Itoa(l.Days), strconv.Itoa(l.FreeDays), strconv.Itoa(l.Units),
			l.Amount.Plain(), strconv.FormatBool(l.Capped), string(l.Proof.Grade),
			strings.Join(l.Proof.Flags, "; "),
		})
	}
	_ = out.Write([]string{st.Number, "", "", "", "", "subtotal", "", "", "", "", "", "", "", "", "", st.Subtotal.Plain()})
	_ = out.Write([]string{st.Number, "", "", "", "", taxName(st.Contract), "", "", "", "", "", "", "", "", "", st.Tax.Plain()})
	_ = out.Write([]string{st.Number, "", "", "", "", "total", "", "", "", "", "", "", "", "", "", st.Total.Plain()})
	out.Flush()
	return out.Error()
}

// Text is a short covering message to paste into an email or chat, with the
// printed statement attached.
func (st Statement) Text() string {
	var b strings.Builder
	cur := st.Contract.Currency
	fmt.Fprintf(&b, "Detention claim %s — %s\n", st.Number, st.Contract.Party)
	if st.Contract.Reference != "" {
		fmt.Fprintf(&b, "Under: %s\n", st.Contract.Reference)
	}
	fmt.Fprintf(&b, "Period: %s to %s\n\n", st.From, st.To)
	for _, l := range st.Lines {
		fmt.Fprintf(&b, "- %s %s, %s at %s: in %s, out %s, %s chargeable → %s\n",
			l.Vehicle, l.Document, l.Kind, l.Place, l.GateIn.Format("02 Jan 15:04"),
			l.GateOut.Format("02 Jan 15:04"), chargeable(l.Result), l.Amount.Format(cur))
	}
	fmt.Fprintf(&b, "\nSubtotal %s\n", st.Subtotal.Format(cur))
	if st.Tax != 0 {
		fmt.Fprintf(&b, "%s %s\n", taxName(st.Contract), st.Tax.Format(cur))
	}
	fmt.Fprintf(&b, "Total claimed %s\n", st.Total.Format(cur))
	fmt.Fprintf(&b, "\nGate times, positions and photos for each stop are on the attached statement.\n")
	if st.Claimant.Name != "" {
		fmt.Fprintf(&b, "— %s", st.Claimant.Name)
		if st.Claimant.Contact != "" {
			fmt.Fprintf(&b, ", %s", st.Claimant.Contact)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func chargeable(r Result) string {
	if r.Basis == CalendarDay {
		return fmt.Sprintf("%d day(s) over %d free", r.Units, r.FreeDays)
	}
	return fmt.Sprintf("%s over %s free", HoursMinutes(r.ChargeableMin), HoursMinutes(r.FreeMin))
}

// HoursMinutes prints minutes as "5h 20m".
func HoursMinutes(min int) string {
	if min < 60 {
		return fmt.Sprintf("%dm", min)
	}
	return fmt.Sprintf("%dh %02dm", min/60, min%60)
}

func taxName(c Contract) string {
	label := strings.TrimSpace(c.TaxLabel)
	if label == "" {
		label = "Tax"
	}
	return fmt.Sprintf("%s @ %d.%02d%%", label, c.TaxBps/100, c.TaxBps%100)
}

// TaxName is the tax line's label as printed.
func (st Statement) TaxName() string { return taxName(st.Contract) }

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
