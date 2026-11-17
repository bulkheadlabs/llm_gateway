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
	find func(string) []Span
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
	for _, d := range detectors {
		for _, sp := range d.find(s) {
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
func findEmails(s string) []Span {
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

// findNumeric runs a digit-oriented regex only over numeric segments of s
// (runs of digits and phone/card punctuation holding at least minDigits
// digits) and returns absolute [start, end) indices. Running such regexes over
// the whole text costs a regex attempt at every byte.
func findNumeric(re *regexp.Regexp, s string, minDigits int) [][2]int {
	var out [][2]int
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
		if digits >= minDigits {
			for _, m := range re.FindAllStringIndex(s[i:j], -1) {
				out = append(out, [2]int{i + m[0], i + m[1]})
			}
		}
		i = j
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

var cardRe = regexp.MustCompile(`\d(?:[ \-]?\d){12,18}`)

func findCards(s string) []Span {
	if digitCount(s) < 13 {
		return nil
	}
	var out []Span
	for _, m := range findNumeric(cardRe, s, 13) {
		if !bounded(s, m[0], m[1], isAlnum) {
			continue
		}
		if luhn(digitsOf(s[m[0]:m[1]])) {
			out = append(out, Span{m[0], m[1], Card})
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

func findSSNs(s string) []Span {
	if digitCount(s) < 9 {
		return nil
	}
	var out []Span
	for _, m := range findNumeric(ssnRe, s, 9) {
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

func findPhones(s string) []Span {
	if digitCount(s) < 10 {
		return nil
	}
	var out []Span
	for _, re := range phoneRes {
		for _, m := range findNumeric(re, s, 10) {
			if !bounded(s, m[0], m[1], isAlnum) {
				continue
			}
			if n := len(digitsOf(s[m[0]:m[1]])); n < 10 || n > 15 {
				continue
			}
			sp := Span{m[0], m[1], Phone}
			if !overlapsAny(out, sp) {
				out = append(out, sp)
			}
		}
	}
	return out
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

func findSecrets(s string) []Span {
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
