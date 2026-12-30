// Package expr implements the expression language of MCF 1.2-rc.1 (section 27):
// small formulas over numbers and booleans that are checked completely before
// they are evaluated, never fail at evaluation time, and do a bounded amount of
// work. It has no dependencies and knows nothing about figures.
//
//	names := expr.NewNames()
//	k, _ := names.Declare("k", expr.Number, false)
//	_ = names.Define("f", []string{"x"}, "k*x^2")
//	area, err := names.Compile("sum(i, 1, 10, f(i/10))/10", expr.Options{})
//	if err != nil {
//		return err // an *expr.Error with a position
//	}
//	e := names.Evaluator()
//	e.Set(k, 3)
//	fmt.Println(e.Number(area)) // NaN when the value is undefined
//
// Names holds what an expression may refer to; an Evaluator holds the current
// values. Names must not change while evaluators made from it are in use. One
// Evaluator serves one goroutine.
package expr

import (
	"fmt"
	"math"
	"slices"
)

// Limits of MCF 1.2-rc.1 section 35.
const (
	MaxCharacters  = 2000
	MaxNodes       = 500
	MaxParentheses = 64
	MaxTerms       = 10_000    // terms of one sum or product
	MaxOperations  = 1_000_000 // operations of one evaluation
	MaxNameLength  = 32
)

// Type is the type of a value.
type Type uint8

// The two types.
const (
	Number Type = iota
	Boolean
)

func (t Type) String() string {
	if t == Boolean {
		return "boolean"
	}
	return "number"
}

// Error says why source is not a valid expression.
type Error struct {
	Offset  int // byte offset in the source
	Message string

	// Limit marks an expression that is too large, rather than wrong.
	Limit bool

	// Dependent marks a use of a name whose own declaration is at fault, so that
	// a caller can avoid reporting one fault twice.
	Dependent bool
}

func (e *Error) Error() string { return e.Message }

// Variable identifies a declared variable. The zero value is the first one.
type Variable int

// Dataset is a table of numbers for count and cell. NaN is a missing value.
type Dataset struct {
	Columns []string
	Rows    [][]float64
}

type symbolKind uint8

const (
	symbolVariable symbolKind = iota
	symbolDefinition
	symbolDataset
	symbolBroken
)

type symbol struct {
	kind     symbolKind
	typ      Type
	volatile bool // depends on time
	slot     int
	def      *definition
	data     *Dataset
}

type definition struct {
	index     int
	arguments int
	body      *Expression
}

// Names is a set of declared names.
type Names struct {
	symbols     map[string]*symbol
	variables   int
	volatile    []bool // by variable
	definitions int
}

// NewNames returns an empty set.
func NewNames() *Names { return &Names{symbols: map[string]*symbol{}} }

var reserved = map[string]bool{
	"and": true, "or": true, "not": true, "if": true, "true": true, "false": true,
	"sum": true, "product": true, "count": true, "cell": true, "pi": true, "e": true,
}

// Reserved reports whether a word belongs to the language and cannot be declared.
func Reserved(word string) bool { return reserved[word] || functions[word] != nil }

// ValidName reports whether name can be declared.
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > MaxNameLength || !isLetter(name[0]) || Reserved(name) {
		return false
	}
	for i := range len(name) {
		if !isLetter(name[i]) && !isDigit(name[i]) && name[i] != '_' {
			return false
		}
	}
	return true
}

func (n *Names) add(name string, s *symbol) error {
	if !ValidName(name) {
		return fmt.Errorf("%q cannot be used as a name", name)
	}
	if n.symbols[name] != nil {
		return fmt.Errorf("the name %q is already used", name)
	}
	n.symbols[name] = s
	return nil
}

// Declare adds a variable. A volatile one, such as time or a state, changes
// while other variables stay the same; see [Options].Static.
func (n *Names) Declare(name string, t Type, volatile bool) (Variable, error) {
	if err := n.add(name, &symbol{kind: symbolVariable, typ: t, volatile: volatile, slot: n.variables}); err != nil {
		return 0, err
	}
	n.variables++
	n.volatile = append(n.volatile, volatile)
	return Variable(n.variables - 1), nil
}

// DeclareDataset adds a table. Its rows may be filled in until the first
// evaluation.
func (n *Names) DeclareDataset(name string, d *Dataset) error {
	return n.add(name, &symbol{kind: symbolDataset, data: d})
}

// DeclareBroken adds a name whose declaration is at fault. Expressions that use
// it fail with [Error].Dependent set.
func (n *Names) DeclareBroken(name string) error {
	return n.add(name, &symbol{kind: symbolBroken})
}

// Define adds a value, or with arguments a function of numbers. Its expression
// may use only names that exist already, so definitions cannot be recursive.
// The source has the form that [Names.Compile] takes. When the expression is at
// fault the name is not added.
func (n *Names) Define(name string, arguments []string, source any) error {
	body, err := n.Compile(source, Options{Locals: arguments})
	if err != nil {
		return err
	}
	s := &symbol{kind: symbolDefinition, typ: body.typ, volatile: body.volatile, def: &definition{index: n.definitions, arguments: len(arguments), body: body}}
	if err := n.add(name, s); err != nil {
		return err
	}
	n.definitions++
	return nil
}

// Options changes how an expression is read.
type Options struct {
	// Locals are numbers that only this expression sees. They hide other names,
	// and later ones hide earlier ones. Their values are passed on evaluation.
	Locals []string

	// Learner reads what learners type (section 27.8): juxtaposition multiplies,
	// some Unicode signs are understood, and the result must be a number.
	Learner bool

	// Static hides volatile variables and everything that depends on them.
	Static bool
}

// Expression is a checked expression. It is immutable.
type Expression struct {
	root     *node
	typ      Type
	volatile bool
	locals   int
	frame    int // stack slots needed for locals, indexes and arguments
}

// Type returns the type of the result.
func (x *Expression) Type() Type { return x.typ }

// Volatile reports whether the result depends on a volatile variable.
func (x *Expression) Volatile() bool { return x.volatile }

// Constant returns an expression that is always this number.
func Constant(value float64) *Expression {
	return &Expression{root: &node{op: opNumber, value: finite(value)}}
}

// Evaluator holds the values of the variables of a set of names.
type Evaluator struct {
	// Operations counts the work done so far, one for each node evaluated.
	Operations int

	// LimitReached is set when an evaluation was undefined because it exceeded
	// MaxOperations or MaxTerms. It stays set until the caller resets it.
	LimitReached bool

	values   []float64
	volatile []bool
	cache    []cached
	epoch    [2]int // generation of static and of volatile values
	stack    []float64
	left     int
}

type cached struct {
	epoch int
	value float64
}

// Evaluator returns an evaluator whose variables are all undefined.
func (n *Names) Evaluator() *Evaluator {
	e := &Evaluator{values: make([]float64, n.variables), volatile: slices.Clone(n.volatile), cache: make([]cached, n.definitions), epoch: [2]int{1, 1}}
	for i := range e.values {
		e.values[i] = math.NaN()
	}
	return e
}

// Set gives a variable a value. NaN and infinities make a number undefined. For
// a boolean variable, 0 is false and everything else true.
func (e *Evaluator) Set(v Variable, value float64) {
	e.values[v] = finite(value)
	if !e.volatile[v] {
		e.epoch[0]++
	}
	e.epoch[1]++
}

// SetBoolean gives a boolean variable a value.
func (e *Evaluator) SetBoolean(v Variable, value bool) { e.Set(v, truth(value)) }

// Get returns the value of a variable.
func (e *Evaluator) Get(v Variable) float64 { return e.values[v] }

// Number evaluates an expression with the given values of its locals. The
// result is finite, or NaN when it is undefined. A boolean gives 0 or 1.
func (e *Evaluator) Number(x *Expression, locals ...float64) float64 {
	if len(locals) != x.locals {
		panic(fmt.Sprintf("expr: %d locals were given, the expression has %d", len(locals), x.locals))
	}
	e.reserve(x.frame)
	copy(e.stack, locals)
	return e.evaluate(x, 0)
}

// Boolean evaluates a boolean expression. One that exceeds a limit is false.
func (e *Evaluator) Boolean(x *Expression, locals ...float64) bool {
	return e.Number(x, locals...) == 1
}

// evaluate runs one expression with a budget of its own.
func (e *Evaluator) evaluate(x *Expression, base int) float64 {
	outer := e.left
	e.left = MaxOperations
	value := e.eval(x.root, base)
	if e.left < 0 {
		e.LimitReached = true
		value = math.NaN()
		if x.typ == Boolean {
			value = 0
		}
	}
	e.Operations += MaxOperations - max(e.left, 0)
	e.left = outer
	return value
}

func (e *Evaluator) reserve(size int) {
	if len(e.stack) < size {
		e.stack = append(e.stack, make([]float64, size-len(e.stack)+16)...)
	}
}

func truth(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// finite maps infinities to NaN, the representation of undefined.
func finite(v float64) float64 {
	// A subtraction such as v-v can fuse with the multiplication that
	// produced v on ARM64 and leave a nonzero rounding residual.
	if !math.IsInf(v, 0) {
		return v
	}
	return math.NaN()
}

// eval evaluates a node whose locals start at stack[base]. Booleans are 0 and
// 1. Once the budget is used up every node is undefined at once, so the walk
// ends quickly; evaluate then discards the value.
func (e *Evaluator) eval(n *node, base int) float64 {
	if e.left--; e.left < 0 {
		return math.NaN()
	}
	switch n.op {
	case opNumber:
		return n.value
	case opVariable:
		return e.values[n.slot]
	case opLocal:
		return e.stack[base+n.slot]
	case opAdd:
		return finite(e.eval(n.a, base) + e.eval(n.b, base))
	case opSubtract:
		return finite(e.eval(n.a, base) - e.eval(n.b, base))
	case opMultiply:
		return finite(e.eval(n.a, base) * e.eval(n.b, base))
	case opDivide:
		return finite(e.eval(n.a, base) / e.eval(n.b, base))
	case opNegate:
		return -e.eval(n.a, base)
	case opPlus:
		return e.eval(n.a, base)
	case opPower:
		return apply2(math.Pow, e.eval(n.a, base), e.eval(n.b, base))
	case opLess:
		return truth(e.eval(n.a, base) < e.eval(n.b, base))
	case opLessEqual:
		return truth(e.eval(n.a, base) <= e.eval(n.b, base))
	case opGreater:
		return truth(e.eval(n.a, base) > e.eval(n.b, base))
	case opGreaterEqual:
		return truth(e.eval(n.a, base) >= e.eval(n.b, base))
	case opEqual:
		return truth(e.eval(n.a, base) == e.eval(n.b, base))
	case opNotEqual:
		a, b := e.eval(n.a, base), e.eval(n.b, base)
		return truth(a < b || a > b) // false when one is undefined
	case opNot:
		return 1 - e.eval(n.a, base)
	case opAnd:
		if e.eval(n.a, base) == 0 {
			return 0
		}
		return e.eval(n.b, base)
	case opOr:
		if e.eval(n.a, base) == 1 {
			return 1
		}
		return e.eval(n.b, base)
	case opIf:
		if e.eval(n.a, base) == 1 {
			return e.eval(n.b, base)
		}
		return e.eval(n.c, base)
	case opCall1:
		if x := e.eval(n.a, base); x == x {
			return finite(n.fn.one(x))
		}
		return math.NaN()
	case opCall2:
		return apply2(n.fn.two, e.eval(n.a, base), e.eval(n.b, base))
	case opClamp:
		x, low, high := e.eval(n.a, base), e.eval(n.b, base), e.eval(n.c, base)
		return apply2(math.Min, apply2(math.Max, x, low), high)
	case opFold:
		value := e.eval(n.args[0], base)
		for _, arg := range n.args[1:] {
			value = apply2(n.fn.two, value, e.eval(arg, base))
		}
		return value
	case opSum, opProduct:
		return e.loop(n, base)
	case opDefinition:
		c := &e.cache[n.def.index]
		epoch := e.epoch[0]
		if n.def.body.volatile {
			epoch = e.epoch[1]
		}
		if c.epoch != epoch {
			e.reserve(base + n.slot + n.def.body.frame)
			c.value = e.evaluate(n.def.body, base+n.slot)
			c.epoch = epoch
		}
		return c.value
	case opFunction:
		// Each argument is stored where the callee expects it. Later arguments
		// keep their own locals above the ones that are ready.
		e.reserve(base + n.slot + max(n.def.body.frame, len(n.args)))
		for i, arg := range n.args {
			value := e.eval(arg, base) // may move the stack
			e.stack[base+n.slot+i] = value
		}
		return e.eval(n.def.body.root, base+n.slot)
	case opCount:
		return float64(len(n.data.Rows))
	case opCell:
		i := e.eval(n.a, base)
		if i != math.Trunc(i) || i < 1 || i > float64(len(n.data.Rows)) { // also when undefined
			return math.NaN()
		}
		return finite(n.data.Rows[int(i)-1][n.slot])
	}
	panic("expr: unknown operation")
}

const maxIndex = 1 << 53

func (e *Evaluator) loop(n *node, base int) float64 {
	from, to := e.eval(n.a, base), e.eval(n.b, base)
	if from != math.Trunc(from) || to != math.Trunc(to) || math.Abs(from) > maxIndex || math.Abs(to) > maxIndex {
		return math.NaN()
	}
	total := 0.0
	if n.op == opProduct {
		total = 1
	}
	if to < from {
		return total
	}
	if to-from >= MaxTerms {
		e.LimitReached = true
		return math.NaN()
	}
	for i := range int(to-from) + 1 { // at 2^53 a number plus 1 may be itself
		e.stack[base+n.slot] = from + float64(i)
		term := e.eval(n.c, base)
		if n.op == opSum {
			total += term
		} else {
			total *= term
		}
		if total = finite(total); total != total {
			return total
		}
	}
	return total
}

func apply2(f func(a, b float64) float64, a, b float64) float64 {
	if a != a || b != b {
		return math.NaN()
	}
	return finite(f(a, b))
}

// function is one row of the table in section 27.5.
type function struct {
	arguments int // -1: two or more
	one       func(float64) float64
	two       func(a, b float64) float64
}

var functions = map[string]*function{
	"sin": {1, math.Sin, nil}, "cos": {1, math.Cos, nil}, "tan": {1, math.Tan, nil},
	"asin": {1, math.Asin, nil}, "acos": {1, math.Acos, nil}, "atan": {1, math.Atan, nil},
	"sinh": {1, math.Sinh, nil}, "cosh": {1, math.Cosh, nil}, "tanh": {1, math.Tanh, nil},
	"sec": {1, func(x float64) float64 { return 1 / math.Cos(x) }, nil},
	"csc": {1, func(x float64) float64 { return 1 / math.Sin(x) }, nil},
	"cot": {1, func(x float64) float64 { return math.Cos(x) / math.Sin(x) }, nil},
	"exp": {1, math.Exp, nil}, "ln": {1, math.Log, nil}, "log10": {1, math.Log10, nil}, "log2": {1, math.Log2, nil},
	"sqrt": {1, math.Sqrt, nil}, "cbrt": {1, math.Cbrt, nil},
	"abs": {1, math.Abs, nil}, "sign": {1, sign, nil},
	"floor": {1, math.Floor, nil}, "ceil": {1, math.Ceil, nil}, "trunc": {1, math.Trunc, nil}, "round": {1, round, nil},
	"atan2": {2, nil, math.Atan2}, "mod": {2, nil, mod}, "hypot": {2, nil, math.Hypot},
	"min": {-1, nil, math.Min}, "max": {-1, nil, math.Max},
	"clamp": {3, nil, nil},
}

func sign(x float64) float64 {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return 0
}

func round(x float64) float64 {
	r := math.Trunc(x)
	if math.Abs(x-r) >= 0.5 {
		return r + sign(x)
	}
	return r
}

func mod(a, b float64) float64 {
	r := math.Mod(a, b)
	if r != 0 && (r < 0) != (b < 0) {
		return r + b
	}
	return r
}
