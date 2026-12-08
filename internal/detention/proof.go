package detention

import (
	"fmt"
	"math"
	"time"
)

// Grade is how well a stop's times would stand up if the customer disputed
// them.
type Grade string

const (
	Strong Grade = "strong" // both gates live-logged, photographed and positioned, inside the fence
	Fair   Grade = "fair"   // both gates carry at least a photo or a position
	Weak   Grade = "weak"   // a gate rests on a typed time alone
)

// Proof is the evidence check for one stop.
type Proof struct {
	Grade Grade    `json:"grade"`
	Flags []string `json:"flags"`
}

// typedLagLimit is how long after the event a typed-in time may be recorded
// before the tool says so. A time typed in at the end of the shift is normal;
// one typed in three days later is the kind a customer queries.
const typedLagLimit = 12 * time.Hour

// Check grades the evidence behind a stop's two gate times.
func Check(c Contract, s Stop) Proof {
	p := Proof{Grade: Strong, Flags: []string{}}
	fence := float64(c.GeofenceM)
	if fence <= 0 {
		fence = 500
	}
	gates := []struct {
		name string
		e    Evidence
	}{{"gate-in", s.GateIn}, {"gate-out", s.GateOut}}

	for _, g := range gates {
		if !g.e.Logged() {
			continue
		}
		hasPhoto, hasGeo := g.e.Photo != "", g.e.Geo != nil
		if !hasPhoto {
			p.Flags = append(p.Flags, g.name+": no photo")
		}
		if !hasGeo {
			p.Flags = append(p.Flags, g.name+": no position")
		}
		if !g.e.Live {
			msg := g.name + ": time typed in, not captured live"
			if !g.e.RecordedAt.IsZero() && g.e.RecordedAt.Sub(g.e.At) > typedLagLimit {
				msg += fmt.Sprintf(" (entered %s after the event)", roundDuration(g.e.RecordedAt.Sub(g.e.At)))
			}
			p.Flags = append(p.Flags, msg)
		}
		if hasGeo && g.e.Geo.AccuracyM > fence {
			p.Flags = append(p.Flags, fmt.Sprintf("%s: position only accurate to %.0f m", g.name, g.e.Geo.AccuracyM))
		}
		if hasGeo && s.Site != nil {
			if d := Distance(*s.Site, *g.e.Geo); d > fence {
				p.Flags = append(p.Flags, fmt.Sprintf("%s: %.0f m from the site, outside the %d m fence", g.name, d, int(fence)))
			}
		}
		switch {
		case !hasPhoto && !hasGeo:
			p.Grade = Weak
		case p.Grade == Strong && (!hasPhoto || !hasGeo || !g.e.Live):
			p.Grade = Fair
		}
	}
	if s.Site == nil && s.GateIn.Geo != nil && s.GateOut.Geo != nil {
		if d := Distance(*s.GateIn.Geo, *s.GateOut.Geo); d > fence {
			p.Flags = append(p.Flags, fmt.Sprintf("gate-in and gate-out positions are %.0f m apart", d))
		}
	}
	if p.Grade == Strong && len(p.Flags) > 0 {
		p.Grade = Fair // a strong stop has nothing to explain
	}
	if !s.GateIn.Logged() {
		p.Grade = Weak
	}
	return p
}

// Distance is the great-circle distance in metres between two points
// (haversine, mean Earth radius). Good to well under a metre at gate scale.
func Distance(a, b Point) float64 {
	const earth = 6371008.8
	rad := math.Pi / 180
	dLat := (b.Lat - a.Lat) * rad
	dLon := (b.Lon - a.Lon) * rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earth * math.Asin(math.Min(1, math.Sqrt(h)))
}

func roundDuration(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	}
	return fmt.Sprintf("%d h", int(d/time.Hour))
}
