package detention

import (
	"fmt"
	"strconv"
	"strings"
)

// Money is an amount in minor units — paise for rupees, centavos for pesos.
// Detention charges are rate × units summed over many stops, and a binary float
// drifts by a paisa somewhere in that sum; an integer never does.
type Money int64

// Currency is the three-letter code a contract is billed in.
type Currency string

const (
	INR Currency = "INR"
	PHP Currency = "PHP"
)

// Valid reports whether the currency is one the tool knows how to print.
func (c Currency) Valid() bool { return c == INR || c == PHP }

// Symbol is what goes in front of an amount on a statement.
func (c Currency) Symbol() string {
	switch c {
	case INR:
		return "₹"
	case PHP:
		return "₱"
	}
	return ""
}

// ParseMoney reads a decimal amount typed by a person — "1250", "1,250.5",
// "₹ 1,250.50" — into minor units without ever going through a float. More
// than two decimal places is refused rather than rounded, because a rate with
// a third decimal is a typing mistake, not a rate.
func ParseMoney(raw string) (Money, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "₹")
	s = strings.TrimPrefix(s, "₱")
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if s == "" {
		return 0, nil
	}
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, hasFrac := strings.Cut(s, ".")
	if whole == "" && (!hasFrac || frac == "") {
		return 0, fmt.Errorf("%q is not an amount", raw)
	}
	if len(frac) > 2 {
		return 0, fmt.Errorf("%q has more than two decimal places", raw)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if whole == "" {
		whole = "0"
	}
	if len(whole) > 15 {
		return 0, fmt.Errorf("%q is too large", raw)
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("%q is not an amount", raw)
			}
		}
	}
	w, _ := strconv.ParseInt(whole, 10, 64)
	f, _ := strconv.ParseInt(frac, 10, 64)
	m := Money(w*100 + f)
	if negative {
		m = -m
	}
	return m, nil
}

// Format prints the amount with the grouping the currency's readers expect:
// lakh and crore grouping for rupees (12,34,567.00), thousands for pesos
// (1,234,567.00).
func (m Money) Format(c Currency) string {
	sign := ""
	v := int64(m)
	if v < 0 {
		sign = "-"
		v = -v
	}
	whole := strconv.FormatInt(v/100, 10)
	frac := fmt.Sprintf("%02d", v%100)
	return sign + c.Symbol() + group(whole, c == INR) + "." + frac
}

// Plain prints the amount with no symbol and no grouping, for a CSV a
// spreadsheet will read as a number.
func (m Money) Plain() string {
	sign := ""
	v := int64(m)
	if v < 0 {
		sign = "-"
		v = -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

func group(digits string, indian bool) string {
	if len(digits) <= 3 {
		return digits
	}
	head, tail := digits[:len(digits)-3], digits[len(digits)-3:]
	size := 3
	if indian {
		size = 2
	}
	var parts []string
	for len(head) > size {
		parts = append([]string{head[len(head)-size:]}, parts...)
		head = head[:len(head)-size]
	}
	parts = append([]string{head}, parts...)
	return strings.Join(parts, ",") + "," + tail
}

// Percent applies a rate in basis points (1800 = 18.00%) to an amount,
// rounding half away from zero to the nearest minor unit, which is how a tax
// line on an invoice is rounded.
func (m Money) Percent(bps int) Money {
	product := int64(m) * int64(bps)
	q, r := product/10000, product%10000
	if r < 0 {
		r = -r
	}
	if r*2 >= 10000 {
		if product < 0 {
			q--
		} else {
			q++
		}
	}
	return Money(q)
}
