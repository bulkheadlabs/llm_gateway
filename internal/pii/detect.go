// Package pii detects and redacts sensitive values in chat messages and
// restores them in responses.
package pii

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

// Kind is a category of sensitive data. Its string form is used in placeholders.
type Kind string

// Supported kinds, in detection priority order (see detectors).
const (
	Secret Kind = "SECRET"
	Card   Kind = "CARD"
	SSN    Kind = "SSN"
	Email  Kind = "EMAIL"
	Phone  Kind = "PHONE"
)

// Kinds lists every supported kind in priority order.
var Kinds = []Kind{Secret, Card, SSN, Email, Phone}

// Span is a detected sensitive value at s[Start:End].
type Span struct {
	Start, End int
	Kind       Kind
}

type detector struct {
	kind Kind
	find func(*text) []Span
}

// text is the detectors' input: the string plus its numeric segments, found
// once and shared by the digit-oriented detectors.
type text struct {
	s      string
	segs   []segment
	digits int // digits in s
}

// segment is a run of digits and phone/card punctuation in text.s.
type segment struct{ start, end, digits int }

func newText(s string) *text {
	t := &text{s: s}
	for i := 0; i < len(s); {
		if !isDigit(s[i]) && s[i] != '+' && s[i] != '(' {
			i++
			continue
		}
		j, digits := i, 0
		for j < len(s) && isNumericByte(s[j]) {
			if isDigit(s[j]) {
				digits++
			}
			j++
		}
		if digits > 0 {
			t.segs = append(t.segs, segment{i, j, digits})
			t.digits += digits
		}
		i = j
	}
	return t
}

// Detectors run in priority order: a span claimed by an earlier detector is
// never re-matched by a later one (a card number is not also a phone number).
var detectors = []detector{
	{Secret, findSecrets},
	{Card, findCards},
	{SSN, findSSNs},
	{Email, findEmails},
	{Phone, findPhones},
}

// Detect returns the non-overlapping sensitive spans in s, sorted by position.
func Detect(s string) []Span {
	var out []Span
	t := newText(s)
	for _, d := range detectors {
		for _, sp := range d.find(t) {
			if !overlapsAny(out, sp) {
				out = append(out, sp)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func overlapsAny(spans []Span, sp Span) bool {
	for _, o := range spans {
		if sp.Start < o.End && o.Start < sp.End {
			return true
		}
	}
	return false
}

// --- helpers ---------------------------------------------------------------

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isUpper(b byte) bool { return b >= 'A' && b <= 'Z' }
func isLower(b byte) bool { return b >= 'a' && b <= 'z' }
func isAlnum(b byte) bool { return isDigit(b) || isUpper(b) || isLower(b) }

// isTokenByte reports bytes that can be part of an API-key-like token.
func isTokenByte(b byte) bool { return isAlnum(b) || b == '_' || b == '-' }

// bounded reports whether s[start:end] is not glued to neighbouring bytes
// for which inner returns true.
func bounded(s string, start, end int, inner func(byte) bool) bool {
	return (start == 0 || !inner(s[start-1])) && (end == len(s) || !inner(s[end]))
}

func digitsOf(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// --- email -----------------------------------------------------------------

var emailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9](?:[A-Za-z0-9\-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]*[A-Za-z0-9])?)*\.[A-Za-z]{2,}`)

func isEmailLocalByte(b byte) bool {
	return isAlnum(b) || b == '.' || b == '_' || b == '%' || b == '+' || b == '-'
}

func isDomainByte(b byte) bool { return isAlnum(b) || b == '.' || b == '-' }

// findEmails anchors on each '@' and validates the surrounding candidate with
// emailRe. Scanning the whole text with a class-led regex is far slower.
func findEmails(t *text) []Span {
	s := t.s
	var out []Span
	for i := 0; i < len(s); {
		at := strings.IndexByte(s[i:], '@')
		if at < 0 {
			break
		}
		at += i
		i = at + 1
		left := at
		for left > 0 && isEmailLocalByte(s[left-1]) {
			left--
		}
		right := at + 1
		for right < len(s) && isDomainByte(s[right]) {
			right++
		}
		m := emailRe.FindStringIndex(s[left:right])
		if m == nil {
			continue
		}
		start, end := left+m[0], left+m[1]
		// Local parts must not start with a dot.
		for start < at && s[start] == '.' {
			start++
		}
		out = append(out, Span{start, end, Email})
		i = end
	}
	return out
}

func isNumericByte(b byte) bool {
	return isDigit(b) || b == ' ' || b == '-' || b == '.' || b == '(' || b == ')' || b == '+'
}

// findNumeric runs a digit-oriented regex only over the numeric segments of t
// holding at least minDigits digits and returns absolute [start, end) indices.
// Running such regexes over the whole text costs a regex attempt at every byte.
func findNumeric(re *regexp.Regexp, t *text, minDigits int) [][2]int {
	var out [][2]int
	for _, seg := range t.segs {
		if seg.digits < minDigits {
			continue
		}
		for _, m := range re.FindAllStringIndex(t.s[seg.start:seg.end], -1) {
			out = append(out, [2]int{seg.start + m[0], seg.start + m[1]})
		}
	}
	return out
}

func digitCount(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			n++
		}
	}
	return n
}

// containsFold reports whether s contains the lower-case ASCII word sub,
// ignoring case, without allocating.
func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		j := 0
		for ; j < len(sub); j++ {
			c := s[i+j]
			if isUpper(c) {
				c += 'a' - 'A'
			}
			if c != sub[j] {
				break
			}
		}
		if j == len(sub) {
			return true
		}
	}
	return false
}

// --- payment cards ---------------------------------------------------------

// digitGroup is a maximal run of digits inside a numeric segment. joined is
// true when exactly one space or dash separates it from the previous group.
type digitGroup struct {
	start, end int
	joined     bool
}

func digitGroups(s string, seg segment) []digitGroup {
	var gs []digitGroup
	for i := seg.start; i < seg.end; {
		if !isDigit(s[i]) {
			i++
			continue
		}
		j := i
		for j < seg.end && isDigit(s[j]) {
			j++
		}
		joined := len(gs) > 0 && i-gs[len(gs)-1].end == 1 && (s[i-1] == ' ' || s[i-1] == '-')
		gs = append(gs, digitGroup{i, j, joined})
		i = j
	}
	return gs
}

// minCardGroup is the shortest digit group in a multi-group card number
// ("4111 1111 ...", Amex "3782 822463 10005"). Lists of short numbers
// ("10 20 30 ...") would otherwise pass Luhn one time in ten.
const minCardGroup = 3

// findCards finds 13-19 digit Luhn-valid numbers made of whole digit groups,
// taking the longest valid run from each starting group. Trying every group
// boundary finds a card that sits next to other numbers ("4111 1111 1111 1111
// 123", "order 12 4111111111111111"), which a single greedy match would swallow.
func findCards(t *text) []Span {
	if t.digits < 13 {
		return nil
	}
	var out []Span
	for _, seg := range t.segs {
		if seg.digits < 13 {
			continue
		}
		groups := digitGroups(t.s, seg)
		for i := 0; i < len(groups); {
			first := groups[i]
			last := -1
			var digits []byte
			for j := i; j < len(groups); j++ {
				g := groups[j]
				if j > i && (!g.joined || g.end-g.start < minCardGroup || first.end-first.start < minCardGroup) {
					break
				}
				digits = append(digits, t.s[g.start:g.end]...)
				if len(digits) > 19 {
					break
				}
				if luhn(string(digits)) && bounded(t.s, first.start, g.end, isAlnum) {
					last = j
				}
			}
			if last < 0 {
				i++
				continue
			}
			out = append(out, Span{first.start, groups[last].end, Card})
			i = last + 1
		}
	}
	return out
}

// luhn reports whether a digit string passes the Luhn checksum.
func luhn(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// --- US social security numbers -------------------------------------------

var ssnRe = regexp.MustCompile(`\d{3}-\d{2}-\d{4}|\d{3} \d{2} \d{4}`)

func findSSNs(t *text) []Span {
	if t.digits < 9 {
		return nil
	}
	s := t.s
	var out []Span
	for _, m := range findNumeric(ssnRe, t, 9) {
		if !bounded(s, m[0], m[1], isAlnum) {
			continue
		}
		d := digitsOf(s[m[0]:m[1]])
		area, group, serial := d[:3], d[3:5], d[5:]
		if area == "000" || area == "666" || area[0] == '9' || group == "00" || serial == "0000" {
			continue
		}
		out = append(out, Span{m[0], m[1], SSN})
	}
	return out
}

// --- phone numbers ---------------------------------------------------------

var phoneRes = []*regexp.Regexp{
	// International: +1 415-555-0132, +44 20 7946 0958, +14155550132
	regexp.MustCompile(`\+\d{1,3}[\s.\-]?(?:\(\d{1,4}\)[\s.\-]?)?\d{1,4}(?:[\s.\-]?\d{2,4}){1,4}`),
	// NANP with area code in parentheses: (415) 555-0132
	regexp.MustCompile(`\(\d{3}\)\s?\d{3}[\s.\-]\d{4}`),
	// NANP separated: 415-555-0132, 415.555.0132, 415 555 0132
	regexp.MustCompile(`\d{3}[.\-\s]\d{3}[.\-\s]\d{4}`),
	// National trunk-prefixed (common in Europe): 020 7946 0958, 0612-345-678
	regexp.MustCompile(`0\d{2,4}[\s\-]\d{3,4}[\s\-]?\d{3,4}`),
}

// phoneFull holds phoneRes anchored to a whole string, to re-check a match
// after trimming it.
var phoneFull = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(phoneRes))
	for i, re := range phoneRes {
		out[i] = regexp.MustCompile(`^(?:` + re.String() + `)$`)
	}
	return out
}()

func findPhones(t *text) []Span {
	if t.digits < 10 {
		return nil
	}
	var out []Span
	for i, re := range phoneRes {
		for _, m := range findNumeric(re, t, 10) {
			end, ok := fitPhone(t.s, m[0], m[1], phoneFull[i])
			if !ok {
				continue
			}
			sp := Span{m[0], end, Phone}
			if !overlapsAny(out, sp) {
				out = append(out, sp)
			}
		}
	}
	return out
}

// fitPhone validates a phone match and returns its end. When the greedy
// regex swallowed digits that follow the number ("+1 415 555 0132 2024"), it
// drops trailing groups until what is left is a valid number on its own.
func fitPhone(s string, start, end int, full *regexp.Regexp) (int, bool) {
	for end > start {
		if n := digitCount(s[start:end]); n >= 10 && n <= 15 &&
			bounded(s, start, end, isAlnum) && full.MatchString(s[start:end]) {
			return end, true
		}
		cut := strings.LastIndexAny(s[start:end], " .-")
		if cut <= 0 {
			break
		}
		end = start + cut
	}
	return 0, false
}

// --- secrets ---------------------------------------------------------------

// Well-known credential formats. Matches must not be glued to other token bytes.
var secretRes = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_\-]{16,}`),                               // OpenAI / Anthropic style
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),                           // GitHub tokens
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9\-]{10,}`),                        // Slack tokens
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),                                     // AWS access key ID
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`),                               // Google API key
	regexp.MustCompile(`eyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+`), // JWT
}

// bearerRe captures the token after a "Bearer" keyword; only the token is redacted.
var bearerRe = regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/\-]{16,}=*)`)

// minGenericTokenLen is the shortest unprefixed token checked for randomness.
const minGenericTokenLen = 24

var (
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexRe  = regexp.MustCompile(`^[0-9a-fA-F\-]+$`)
)

func findSecrets(t *text) []Span {
	s := t.s
	var out []Span
	add := func(start, end int) {
		sp := Span{start, end, Secret}
		if !overlapsAny(out, sp) {
			out = append(out, sp)
		}
	}
	for _, re := range secretRes {
		for _, m := range re.FindAllStringIndex(s, -1) {
			if bounded(s, m[0], m[1], isTokenByte) {
				add(m[0], m[1])
			}
		}
	}
	if containsFold(s, "bearer") {
		for _, m := range bearerRe.FindAllStringSubmatchIndex(s, -1) {
			add(m[2], m[3])
		}
	}
	// Maximal runs of token bytes (hand-scanned; a class-led regex is slow).
	for i := 0; i < len(s); {
		if !isTokenByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isTokenByte(s[j]) {
			j++
		}
		if j-i >= minGenericTokenLen && looksRandom(s[i:j]) {
			add(i, j)
		}
		i = j
	}
	return out
}

// looksRandom decides whether a long token is a machine-generated secret
// rather than an identifier, hash or UUID. It requires upper case, lower
// case and digits, high Shannon entropy, and frequent character-class
// switches (identifiers like getUserById2Factor switch rarely).
func looksRandom(tok string) bool {
	if uuidRe.MatchString(tok) || hexRe.MatchString(tok) {
		return false
	}
	var upper, lower, digit bool
	for i := 0; i < len(tok); i++ {
		switch b := tok[i]; {
		case isUpper(b):
			upper = true
		case isLower(b):
			lower = true
		case isDigit(b):
			digit = true
		}
	}
	if !upper || !lower || !digit {
		return false
	}
	return entropy(tok) >= 3.5 && classSwitchRatio(tok) >= 0.4
}

func entropy(s string) float64 {
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	h := 0.0
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			h -= p * math.Log2(p)
		}
	}
	return h
}

func classSwitchRatio(s string) float64 {
	class := func(b byte) int {
		switch {
		case isUpper(b):
			return 0
		case isLower(b):
			return 1
		case isDigit(b):
			return 2
		}
		return 3
	}
	switches := 0
	for i := 1; i < len(s); i++ {
		if class(s[i]) != class(s[i-1]) {
			switches++
		}
	}
	return float64(switches) / float64(len(s)-1)
}
