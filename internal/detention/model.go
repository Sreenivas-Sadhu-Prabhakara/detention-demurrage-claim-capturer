package detention

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Basis is how a contract counts the time it bills.
type Basis string

const (
	// Elapsed counts minutes from the clock start to gate-out, takes off the
	// free minutes and any excluded time, and bills in units of UnitMinutes —
	// the usual truck detention clause ("free 4 hours, then ₹X per hour or
	// part").
	Elapsed Basis = "elapsed"
	// CalendarDay counts calendar dates touched, both ends included, takes off
	// the free days and bills per day — the shape of a port, ICD or CFS
	// demurrage tariff ("free 3 days, then per day or part").
	CalendarDay Basis = "calendar_day"
)

// ClockStart is the contract clause that says when free time begins.
type ClockStart string

const (
	// FromGateIn starts the clock at gate-in, whatever the appointment.
	FromGateIn ClockStart = "gate_in"
	// FromLaterOfAppointment starts the clock at gate-in or the appointment
	// time, whichever is later: a truck that turns up early does not start the
	// customer's clock early.
	FromLaterOfAppointment ClockStart = "later_of_appointment"
)

// StopKind is which end of the trip a stop is.
type StopKind string

const (
	Loading   StopKind = "loading"
	Unloading StopKind = "unloading"
)

// Slab is one step of a tiered rate. Units is how many billing units the slab
// covers before the next one takes over; 0 on the last slab means "and every
// unit after that".
type Slab struct {
	Units int   `json:"units"`
	Rate  Money `json:"rate"`
}

// Contract is the free-time and rate clause agreed with one party — the
// consignor or consignee who is billed for holding the truck or container.
type Contract struct {
	ID        string   `json:"id"`
	Party     string   `json:"party"`
	PartyTax  string   `json:"partyTax"`
	Address   string   `json:"address"`
	Reference string   `json:"reference"`
	Currency  Currency `json:"currency"`

	Basis            Basis      `json:"basis"`
	ClockStart       ClockStart `json:"clockStart"`
	FreeLoadingMin   int        `json:"freeLoadingMin"`
	FreeUnloadingMin int        `json:"freeUnloadingMin"`
	FreeDays         int        `json:"freeDays"`
	UnitMinutes      int        `json:"unitMinutes"`
	GraceMinutes     int        `json:"graceMinutes"`
	Slabs            []Slab     `json:"slabs"`
	CapPerStop       Money      `json:"capPerStop"`

	// LateForfeitMin: if the truck reports more than this many minutes after
	// its appointment, the contract gives no detention for that stop. 0 means
	// the contract has no such clause.
	LateForfeitMin int `json:"lateForfeitMin"`
	// ClaimWindowDays: the contract's time limit for raising a claim after
	// gate-out. 0 means none stated.
	ClaimWindowDays int `json:"claimWindowDays"`
	// GeofenceM is how far, in metres, a gate photo's position may be from the
	// site before the tool flags it.
	GeofenceM int `json:"geofenceM"`

	TaxLabel string `json:"taxLabel"`
	TaxBps   int    `json:"taxBps"`
}

// Point is a position as a phone reports it. Coordinates are not money, so a
// float is the right type; accuracy is the radius the device itself reports.
type Point struct {
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	AccuracyM float64 `json:"accuracyM,omitempty"`
}

// Valid reports whether the point is a place on Earth.
func (p Point) Valid() bool {
	return !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon) && p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180 && p.AccuracyM >= 0
}

// Evidence is one gate event: when, where, and the photo that proves it.
type Evidence struct {
	At time.Time `json:"at"`
	// Live is true when the time was taken from the clock at the moment of
	// logging, false when somebody typed it in afterwards. A typed time is
	// still a claim; it is just a weaker one, and the statement says so.
	Live       bool      `json:"live"`
	RecordedAt time.Time `json:"recordedAt"`
	Geo        *Point    `json:"geo,omitempty"`
	Photo      string    `json:"photo,omitempty"` // SHA-256 of the stored photo
	Note       string    `json:"note,omitempty"`
}

// Logged reports whether the event happened at all.
func (e Evidence) Logged() bool { return !e.At.IsZero() }

// Exclusion is time the contract does not count against the customer — the
// truck broke down in the bay, the driver went missing, the documents the
// carrier owed were not there.
type Exclusion struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"`
}

// Stop is one loading or unloading point on a trip.
type Stop struct {
	ID          string      `json:"id"`
	Kind        StopKind    `json:"kind"`
	Place       string      `json:"place"`
	Site        *Point      `json:"site,omitempty"`
	Appointment *time.Time  `json:"appointment,omitempty"`
	GateIn      Evidence    `json:"gateIn"`
	GateOut     Evidence    `json:"gateOut"`
	Exclusions  []Exclusion `json:"exclusions"`
}

// Trip is one vehicle movement under one contract.
type Trip struct {
	ID         string `json:"id"`
	ContractID string `json:"contractId"`
	Vehicle    string `json:"vehicle"`
	Driver     string `json:"driver"`
	// Document is the reference the customer will recognise: the LR or
	// consignment note, the e-way bill, the container and bill of lading.
	Document string `json:"document"`
	Stops    []Stop `json:"stops"`
}

// ClaimStatus is where a raised claim has got to.
type ClaimStatus string

const (
	Sent        ClaimStatus = "sent"
	PartSettled ClaimStatus = "part_settled"
	Settled     ClaimStatus = "settled"
	Rejected    ClaimStatus = "rejected"
	Void        ClaimStatus = "void"
)

// Valid reports whether the status is one the tool knows.
func (s ClaimStatus) Valid() bool {
	switch s {
	case Sent, PartSettled, Settled, Rejected, Void:
		return true
	}
	return false
}

// Claim is a statement that has been issued. Its statement is a frozen copy:
// editing a trip afterwards cannot change what was sent.
type Claim struct {
	ID        string      `json:"id"`
	Status    ClaimStatus `json:"status"`
	Received  Money       `json:"received"`
	Note      string      `json:"note"`
	Statement Statement   `json:"statement"`
}

// Business is the claimant: the fleet owner or 3PL raising the claim.
type Business struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	TaxID   string `json:"taxId"`
	Contact string `json:"contact"`
	Prefix  string `json:"prefix"`
}

// Book is everything the tool keeps.
type Book struct {
	Business  Business   `json:"business"`
	Contracts []Contract `json:"contracts"`
	Trips     []Trip     `json:"trips"`
	Claims    []Claim    `json:"claims"`
	NextClaim int        `json:"nextClaim"`
}

// New returns an empty book.
func New() *Book {
	return &Book{Contracts: []Contract{}, Trips: []Trip{}, Claims: []Claim{}, NextClaim: 1}
}

// Normalise fills the gaps a hand-edited or older data file may leave.
func (b *Book) Normalise() {
	if b.Contracts == nil {
		b.Contracts = []Contract{}
	}
	if b.Trips == nil {
		b.Trips = []Trip{}
	}
	if b.Claims == nil {
		b.Claims = []Claim{}
	}
	if b.NextClaim < 1 {
		b.NextClaim = len(b.Claims) + 1
	}
	for i := range b.Trips {
		for j := range b.Trips[i].Stops {
			if b.Trips[i].Stops[j].Exclusions == nil {
				b.Trips[i].Stops[j].Exclusions = []Exclusion{}
			}
		}
	}
}

// NewID returns a short random identifier.
func NewID() string {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err) // crypto/rand does not fail on any supported platform
	}
	return hex.EncodeToString(raw[:])
}

// ErrNotFound is returned when an id names nothing.
var ErrNotFound = errors.New("not found")

// Validate checks a contract before it is saved, filling the defaults a new
// contract leaves blank.
func (c *Contract) Validate() error {
	c.Party = strings.TrimSpace(c.Party)
	if c.Party == "" {
		return errors.New("the contract needs the name of the party who is billed")
	}
	if !c.Currency.Valid() {
		return fmt.Errorf("currency %q is not INR or PHP", c.Currency)
	}
	if c.Basis == "" {
		c.Basis = Elapsed
	}
	if c.ClockStart == "" {
		c.ClockStart = FromGateIn
	}
	if c.Basis != Elapsed && c.Basis != CalendarDay {
		return fmt.Errorf("basis %q is not elapsed or calendar_day", c.Basis)
	}
	if c.ClockStart != FromGateIn && c.ClockStart != FromLaterOfAppointment {
		return fmt.Errorf("clock start %q is not gate_in or later_of_appointment", c.ClockStart)
	}
	if c.Basis == CalendarDay {
		c.UnitMinutes = 1440
	}
	if c.UnitMinutes <= 0 {
		return errors.New("the billing unit must be at least one minute")
	}
	for name, v := range map[string]int{
		"free loading time": c.FreeLoadingMin, "free unloading time": c.FreeUnloadingMin,
		"free days": c.FreeDays, "grace": c.GraceMinutes, "late-arrival limit": c.LateForfeitMin,
		"claim window": c.ClaimWindowDays, "geofence": c.GeofenceM, "tax rate": c.TaxBps,
	} {
		if v < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
	}
	if c.GraceMinutes > c.UnitMinutes {
		return errors.New("the grace on a part unit cannot be longer than the unit itself")
	}
	if c.TaxBps > 10000 {
		return errors.New("a tax rate above 100% is a typing mistake")
	}
	if c.CapPerStop < 0 {
		return errors.New("the cap per stop cannot be negative")
	}
	if len(c.Slabs) == 0 {
		return errors.New("the contract needs at least one rate")
	}
	for i, s := range c.Slabs {
		if s.Rate < 0 {
			return fmt.Errorf("rate %d is negative", i+1)
		}
		last := i == len(c.Slabs)-1
		if last && s.Units != 0 {
			return errors.New("the last rate must run open-ended (leave its unit count at 0)")
		}
		if !last && s.Units <= 0 {
			return fmt.Errorf("rate %d needs the number of units it covers", i+1)
		}
	}
	if c.GeofenceM == 0 {
		c.GeofenceM = 500
	}
	return nil
}

// Validate checks a trip against the contracts it may reference.
func (t *Trip) Validate(b *Book) error {
	t.Vehicle = strings.ToUpper(strings.TrimSpace(t.Vehicle))
	if t.Vehicle == "" {
		return errors.New("the trip needs a vehicle number")
	}
	if _, ok := b.Contract(t.ContractID); !ok {
		return errors.New("the trip must be under one of your contracts")
	}
	if len(t.Stops) == 0 {
		return errors.New("the trip needs at least one stop")
	}
	seen := map[string]bool{}
	for i := range t.Stops {
		s := &t.Stops[i]
		if s.ID == "" {
			s.ID = NewID()
		}
		if seen[s.ID] {
			return fmt.Errorf("stop id %s appears twice", s.ID)
		}
		seen[s.ID] = true
		if s.Kind != Loading && s.Kind != Unloading {
			return fmt.Errorf("stop %d must be loading or unloading", i+1)
		}
		s.Place = strings.TrimSpace(s.Place)
		if s.Place == "" {
			return fmt.Errorf("stop %d needs a place", i+1)
		}
		if s.Site != nil && !s.Site.Valid() {
			return fmt.Errorf("stop %d has a site position that is not on Earth", i+1)
		}
		for _, e := range []Evidence{s.GateIn, s.GateOut} {
			if e.Geo != nil && !e.Geo.Valid() {
				return fmt.Errorf("stop %d has a gate position that is not on Earth", i+1)
			}
			if e.Photo != "" && !IsPhotoHash(e.Photo) {
				return fmt.Errorf("stop %d has a photo reference that is not a SHA-256", i+1)
			}
		}
		if !s.GateIn.Logged() && s.GateOut.Logged() {
			return fmt.Errorf("stop %d has a gate-out with no gate-in", i+1)
		}
		if s.GateIn.Logged() && s.GateOut.Logged() && s.GateOut.At.Before(s.GateIn.At) {
			return fmt.Errorf("stop %d: gate-out is before gate-in", i+1)
		}
		if s.Exclusions == nil {
			s.Exclusions = []Exclusion{}
		}
		for k, x := range s.Exclusions {
			if !x.To.After(x.From) {
				return fmt.Errorf("stop %d, excluded period %d ends before it starts", i+1, k+1)
			}
			if strings.TrimSpace(x.Reason) == "" {
				return fmt.Errorf("stop %d, excluded period %d needs a reason", i+1, k+1)
			}
		}
	}
	return nil
}

// IsPhotoHash reports whether s is a lowercase hex SHA-256.
func IsPhotoHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// Contract finds a contract by id.
func (b *Book) Contract(id string) (Contract, bool) {
	for _, c := range b.Contracts {
		if c.ID == id {
			return c, true
		}
	}
	return Contract{}, false
}

// Trip finds a trip by id.
func (b *Book) Trip(id string) (Trip, bool) {
	for _, t := range b.Trips {
		if t.ID == id {
			return t, true
		}
	}
	return Trip{}, false
}

// PutContract adds or replaces a contract.
func (b *Book) PutContract(c Contract) (Contract, error) {
	if err := c.Validate(); err != nil {
		return c, err
	}
	if c.ID == "" {
		c.ID = NewID()
		b.Contracts = append(b.Contracts, c)
		return c, nil
	}
	for i := range b.Contracts {
		if b.Contracts[i].ID == c.ID {
			b.Contracts[i] = c
			return c, nil
		}
	}
	return c, ErrNotFound
}

// DeleteContract removes a contract no trip uses.
func (b *Book) DeleteContract(id string) error {
	for _, t := range b.Trips {
		if t.ContractID == id {
			return errors.New("trips are still logged under this contract; delete or move them first")
		}
	}
	for i := range b.Contracts {
		if b.Contracts[i].ID == id {
			b.Contracts = append(b.Contracts[:i], b.Contracts[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

// ClaimedBy returns the live (not void) claim a stop is on, if any.
func (b *Book) ClaimedBy(tripID, stopID string) string {
	ref := tripID + "/" + stopID
	for _, c := range b.Claims {
		if c.Status == Void {
			continue
		}
		for _, l := range c.Statement.Lines {
			if l.Ref == ref {
				return c.ID
			}
		}
	}
	return ""
}

// PutTrip adds or replaces a trip. A stop already on a live claim is locked:
// the evidence behind a claim that has been sent must not move under it. Void
// the claim to edit the stop.
func (b *Book) PutTrip(t Trip) (Trip, error) {
	if err := t.Validate(b); err != nil {
		return t, err
	}
	if t.ID == "" {
		t.ID = NewID()
		b.Trips = append(b.Trips, t)
		return t, nil
	}
	for i := range b.Trips {
		if b.Trips[i].ID != t.ID {
			continue
		}
		if err := b.checkLocked(b.Trips[i], &t); err != nil {
			return t, err
		}
		b.Trips[i] = t
		return t, nil
	}
	return t, ErrNotFound
}

func (b *Book) checkLocked(old Trip, updated *Trip) error {
	for _, s := range old.Stops {
		claim := b.ClaimedBy(old.ID, s.ID)
		if claim == "" {
			continue
		}
		if updated == nil {
			return fmt.Errorf("stop at %s is on claim %s; void that claim first", s.Place, claim)
		}
		if updated.ContractID != old.ContractID {
			return fmt.Errorf("stop at %s is on claim %s; the contract cannot change", s.Place, claim)
		}
		found := false
		for _, n := range updated.Stops {
			if n.ID == s.ID {
				found = true
				if !sameStop(s, n) {
					return fmt.Errorf("stop at %s is on claim %s; void that claim before changing it", s.Place, claim)
				}
			}
		}
		if !found {
			return fmt.Errorf("stop at %s is on claim %s; void that claim before removing it", s.Place, claim)
		}
	}
	return nil
}

func sameStop(a, b Stop) bool {
	if a.Kind != b.Kind || a.Place != b.Place || !a.GateIn.At.Equal(b.GateIn.At) || !a.GateOut.At.Equal(b.GateOut.At) {
		return false
	}
	if (a.Appointment == nil) != (b.Appointment == nil) || a.Appointment != nil && !a.Appointment.Equal(*b.Appointment) {
		return false
	}
	if len(a.Exclusions) != len(b.Exclusions) {
		return false
	}
	for i := range a.Exclusions {
		if !a.Exclusions[i].From.Equal(b.Exclusions[i].From) || !a.Exclusions[i].To.Equal(b.Exclusions[i].To) {
			return false
		}
	}
	return a.GateIn.Photo == b.GateIn.Photo && a.GateOut.Photo == b.GateOut.Photo
}

// DeleteTrip removes a trip none of whose stops is on a live claim.
func (b *Book) DeleteTrip(id string) error {
	for i := range b.Trips {
		if b.Trips[i].ID == id {
			if err := b.checkLocked(b.Trips[i], nil); err != nil {
				return err
			}
			b.Trips = append(b.Trips[:i], b.Trips[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

// Gate records a gate-in or gate-out on a stop. For a live log the caller
// passes the clock reading at the moment of logging.
func (b *Book) Gate(tripID, stopID, which string, e Evidence, now time.Time) (Trip, error) {
	for i := range b.Trips {
		if b.Trips[i].ID != tripID {
			continue
		}
		t := b.Trips[i]
		t.Stops = append([]Stop(nil), t.Stops...)
		for j := range t.Stops {
			if t.Stops[j].ID != stopID {
				continue
			}
			e.RecordedAt = now
			if e.Live || e.At.IsZero() {
				e.At = now
				e.Live = true
			}
			if e.At.After(now.Add(5 * time.Minute)) {
				return t, errors.New("a gate time cannot be in the future")
			}
			switch which {
			case "in":
				t.Stops[j].GateIn = e
			case "out":
				if !t.Stops[j].GateIn.Logged() {
					return t, errors.New("log the gate-in first")
				}
				t.Stops[j].GateOut = e
			default:
				return t, fmt.Errorf("gate %q is not in or out", which)
			}
			return b.PutTrip(t)
		}
		return t, ErrNotFound
	}
	return Trip{}, ErrNotFound
}
