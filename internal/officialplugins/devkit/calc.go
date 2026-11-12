package devkit

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

const maxCalcBits = 200_000

var decimalLiteral = regexp.MustCompile(`^(?:[0-9](?:_?[0-9])*(?:\.(?:[0-9](?:_?[0-9])*)?)?|\.[0-9](?:_?[0-9])*)(?:[eE][+-]?[0-9](?:_?[0-9])*)?$`)
var hexLiteral = regexp.MustCompile(`^0[xX][0-9a-fA-F](?:_?[0-9a-fA-F])*$`)
var binaryLiteral = regexp.MustCompile(`^0[bB][01](?:_?[01])*$`)

type calcResult struct {
	Result   string `json:"result"`
	Exact    bool   `json:"exact"`
	Fraction string `json:"fraction,omitempty"`
}

type calculator struct {
	s                           string
	pos, depth, precision, cost int
	approximated                bool
}

func calcTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Expression string `json:"expression"`
		Precision  *int   `json:"precision"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if len(a.Expression) == 0 || utf8.RuneCountInString(a.Expression) > 2000 || len(a.Expression) > 8000 {
		return nil, fmt.Errorf("expression must contain 1–2000 characters")
	}
	precision, err := intArg("precision", a.Precision, 20, 0, 100)
	if err != nil {
		return nil, err
	}
	p := calculator{s: a.Expression, precision: precision}
	r, err := p.expr(0)
	if err != nil {
		return nil, err
	}
	p.space()
	if p.pos != len(p.s) {
		return nil, p.fail("unexpected character")
	}
	places, terminates := terminatingPlaces(r.Denom())
	if !terminates {
		places = precision
	}
	result := calcResult{Result: r.FloatString(places), Exact: terminates && !p.approximated}
	if !r.IsInt() && !p.approximated {
		result.Fraction = r.RatString()
	}
	return result, nil
}

func (p *calculator) fail(message string) error {
	return fmt.Errorf("%s at position %d", message, utf8.RuneCountInString(p.s[:p.pos])+1)
}
func (p *calculator) space() {
	for p.pos < len(p.s) && strings.ContainsRune(" \t\r\n", rune(p.s[p.pos])) {
		p.pos++
	}
}
func (p *calculator) take(c byte) bool {
	p.space()
	if p.pos < len(p.s) && p.s[p.pos] == c {
		p.pos++
		return true
	}
	return false
}
func (p *calculator) guard(r *big.Rat) (*big.Rat, error) {
	if r.Num().BitLen() > maxCalcBits || r.Denom().BitLen() > maxCalcBits {
		return nil, p.fail("result too large")
	}
	p.cost += r.Num().BitLen() + r.Denom().BitLen()
	if p.cost > 20_000_000 {
		return nil, p.fail("calculation too complex; simplify expression")
	}
	return r, nil
}

// Pratt grammar: +,- < *,/,% < unary +,- < ^ (right associative).
func (p *calculator) expr(min int) (*big.Rat, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 128 {
		return nil, p.fail("expression nesting exceeds 128")
	}
	p.space()
	var left *big.Rat
	var err error
	if p.take('+') {
		left, err = p.expr(30)
	} else if p.take('-') {
		left, err = p.expr(30)
		if err == nil {
			left.Neg(left)
		}
	} else {
		left, err = p.primary()
	}
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.pos == len(p.s) {
			break
		}
		op := p.s[p.pos]
		prec := 0
		switch op {
		case '+', '-':
			prec = 10
		case '*', '/', '%':
			prec = 20
		case '^':
			prec = 30
		}
		if prec == 0 || prec < min {
			break
		}
		p.pos++
		next := prec + 1
		if op == '^' {
			next = prec
		}
		right, err := p.expr(next)
		if err != nil {
			return nil, err
		}
		switch op {
		case '+':
			left.Add(left, right)
		case '-':
			left.Sub(left, right)
		case '*':
			left.Mul(left, right)
		case '/':
			if right.Sign() == 0 {
				return nil, p.fail("division by zero")
			}
			left.Quo(left, right)
		case '%':
			if !left.IsInt() || !right.IsInt() {
				return nil, p.fail("remainder requires integers")
			}
			if right.Sign() == 0 {
				return nil, p.fail("division by zero")
			}
			left.SetInt(new(big.Int).Rem(left.Num(), right.Num()))
		case '^':
			left, err = p.power(left, right)
			if err != nil {
				return nil, err
			}
		}
		left, err = p.guard(left)
		if err != nil {
			return nil, err
		}
	}
	return left, nil
}

func (p *calculator) primary() (*big.Rat, error) {
	p.space()
	if p.pos == len(p.s) {
		return nil, p.fail("expected a number or '('")
	}
	if p.take('(') {
		r, err := p.expr(0)
		if err != nil {
			return nil, err
		}
		if !p.take(')') {
			return nil, p.fail("expected ')'")
		}
		return r, nil
	}
	start := p.pos
	if p.s[start] >= 'a' && p.s[start] <= 'z' {
		for p.pos < len(p.s) && p.s[p.pos] >= 'a' && p.s[p.pos] <= 'z' {
			p.pos++
		}
		name := p.s[start:p.pos]
		if !p.take('(') {
			return nil, p.fail("expected '(' after function")
		}
		var args []*big.Rat
		if !p.take(')') {
			for {
				if len(args) >= 128 {
					return nil, p.fail("function accepts at most 128 arguments")
				}
				a, err := p.expr(0)
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if p.take(')') {
					break
				}
				if !p.take(',') {
					return nil, p.fail("expected ',' or ')'")
				}
			}
		}
		return p.function(name, args)
	}
	if !(p.s[start] >= '0' && p.s[start] <= '9') && p.s[start] != '.' {
		return nil, p.fail("unexpected character; expected a number")
	}
	hexOrBinary := strings.HasPrefix(strings.ToLower(p.s[start:]), "0x") || strings.HasPrefix(strings.ToLower(p.s[start:]), "0b")
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '.' {
			p.pos++
			continue
		}
		if !hexOrBinary && (c == '+' || c == '-') && p.pos > start && (p.s[p.pos-1] == 'e' || p.s[p.pos-1] == 'E') {
			p.pos++
			continue
		}
		break
	}
	literal := p.s[start:p.pos]
	clean := strings.ReplaceAll(literal, "_", "")
	if hexLiteral.MatchString(literal) || binaryLiteral.MatchString(literal) {
		base := 16
		if clean[1] == 'b' || clean[1] == 'B' {
			base = 2
		}
		n, ok := new(big.Int).SetString(clean[2:], base)
		if !ok {
			return nil, p.fail("invalid integer")
		}
		return p.guard(new(big.Rat).SetInt(n))
	}
	if !decimalLiteral.MatchString(literal) {
		return nil, p.fail("invalid numeric literal")
	}
	exponent := 0
	if i := strings.IndexAny(clean, "eE"); i >= 0 {
		v, err := strconv.Atoi(clean[i+1:])
		if err != nil || v < -60000 || v > 60000 {
			return nil, p.fail("result too large")
		}
		exponent = v
		clean = clean[:i]
	}
	if i := strings.IndexByte(clean, '.'); i >= 0 {
		exponent -= len(clean) - i - 1
		clean = clean[:i] + clean[i+1:]
	}
	n, ok := new(big.Int).SetString(clean, 10)
	if !ok {
		return nil, p.fail("invalid decimal")
	}
	r := new(big.Rat).SetInt(n)
	if exponent != 0 {
		if exponent < -60000 || exponent > 60000 {
			return nil, p.fail("result too large")
		}
		scale := pow10(absInt(exponent))
		if exponent > 0 {
			r.Mul(r, new(big.Rat).SetInt(scale))
		} else {
			r.SetFrac(n, scale)
		}
	}
	return p.guard(r)
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

func (p *calculator) power(a, b *big.Rat) (*big.Rat, error) {
	if !b.IsInt() || !b.Num().IsInt64() || b.Num().Int64() < -10000 || b.Num().Int64() > 10000 {
		return nil, p.fail("exponent must be an integer between -10000 and 10000")
	}
	e := int(b.Num().Int64())
	if e < 0 && a.Sign() == 0 {
		return nil, p.fail("division by zero")
	}
	n := absInt(e)
	if (a.Num().BitLen()-1)*n >= maxCalcBits || (a.Denom().BitLen()-1)*n >= maxCalcBits {
		return nil, p.fail("result too large")
	}
	x := new(big.Int).Exp(a.Num(), big.NewInt(int64(n)), nil)
	y := new(big.Int).Exp(a.Denom(), big.NewInt(int64(n)), nil)
	if e < 0 {
		x, y = y, x
	}
	return p.guard(new(big.Rat).SetFrac(x, y))
}

func (p *calculator) function(name string, args []*big.Rat) (*big.Rat, error) {
	n := len(args)
	if (name == "min" || name == "max") && n > 0 {
		r := args[0]
		for _, a := range args[1:] {
			if name == "min" && a.Cmp(r) < 0 || name == "max" && a.Cmp(r) > 0 {
				r = a
			}
		}
		return new(big.Rat).Set(r), nil
	}
	if name == "round" && (n == 1 || n == 2) {
		places := 0
		if n == 2 {
			if !args[1].IsInt() || !args[1].Num().IsInt64() || args[1].Num().Int64() < -100 || args[1].Num().Int64() > 100 {
				return nil, p.fail("round places must be an integer between -100 and 100")
			}
			places = int(args[1].Num().Int64())
		}
		scale := new(big.Rat).SetInt(pow10(absInt(places)))
		r := new(big.Rat).Set(args[0])
		if places >= 0 {
			r.Mul(r, scale)
		} else {
			r.Quo(r, scale)
		}
		q, rem := new(big.Int), new(big.Int)
		q.QuoRem(r.Num(), r.Denom(), rem)
		if new(big.Int).Lsh(new(big.Int).Abs(rem), 1).Cmp(r.Denom()) >= 0 {
			q.Add(q, big.NewInt(int64(r.Sign())))
		}
		r.SetInt(q)
		if places >= 0 {
			r.Quo(r, scale)
		} else {
			r.Mul(r, scale)
		}
		return p.guard(r)
	}
	if n != 1 {
		return nil, p.fail("invalid function or argument count")
	}
	a := args[0]
	switch name {
	case "abs":
		return new(big.Rat).Abs(a), nil
	case "floor", "ceil":
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(a.Num(), a.Denom(), r)
		if r.Sign() != 0 {
			if name == "floor" && a.Sign() < 0 {
				q.Sub(q, big.NewInt(1))
			}
			if name == "ceil" && a.Sign() > 0 {
				q.Add(q, big.NewInt(1))
			}
		}
		return new(big.Rat).SetInt(q), nil
	case "sqrt":
		if a.Sign() < 0 {
			return nil, p.fail("sqrt requires a nonnegative number")
		}
		n, d := new(big.Int).Sqrt(a.Num()), new(big.Int).Sqrt(a.Denom())
		if new(big.Int).Mul(n, n).Cmp(a.Num()) == 0 && new(big.Int).Mul(d, d).Cmp(a.Denom()) == 0 {
			return new(big.Rat).SetFrac(n, d), nil
		}
		// Round sqrt(a)*10^precision directly with integer comparisons, not floats.
		scale := pow10(p.precision)
		scaled := new(big.Int).Mul(a.Num(), new(big.Int).Mul(scale, scale))
		q := new(big.Int).Sqrt(new(big.Int).Quo(scaled, a.Denom()))
		mid := new(big.Int).Add(new(big.Int).Lsh(new(big.Int).Set(q), 1), big.NewInt(1))
		if new(big.Int).Lsh(scaled, 2).Cmp(new(big.Int).Mul(a.Denom(), new(big.Int).Mul(mid, mid))) >= 0 {
			q.Add(q, big.NewInt(1))
		}
		p.approximated = true
		return p.guard(new(big.Rat).SetFrac(q, scale))
	default:
		return nil, p.fail("unknown function; use abs, min, max, floor, ceil, round or sqrt")
	}
}

// A reduced rational terminates iff its denominator is 2^a*5^b. Binary search
// bounds factorization to O(log bits) divisions, including a huge 5^n input.
func terminatingPlaces(den *big.Int) (int, bool) {
	a := int(den.TrailingZeroBits())
	d := new(big.Int).Rsh(new(big.Int).Set(den), uint(a))
	lo, hi := 0, d.BitLen()/2+1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		power := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(mid)), nil)
		if new(big.Int).Mod(d, power).Sign() == 0 {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	power := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(lo)), nil)
	if d.Cmp(power) != 0 {
		return 0, false
	}
	if lo > a {
		a = lo
	}
	return a, true
}
